package history

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// ErrEmptyQuery is returned when a query has no searchable characters.
var ErrEmptyQuery = errors.New("history: empty query")

// Query bounds a search. Zero values mean "unbounded": all chats, all times.
// Terms is plain text, not FTS5 syntax; every whitespace-separated term must
// match, and terms are tokenized to make Chinese words work mid-sentence.
type Query struct {
	Terms  string
	From   time.Time // inclusive lower bound on the entry time
	To     time.Time // inclusive upper bound on the entry time
	ChatID string    // empty means every chat in this project
	Limit  int       // 0 uses DefaultLimit, values above MaxLimit are capped
}

// DefaultLimit and MaxLimit bound how many hits a search returns. The index
// gives snippets, not full text; the agent drills into a hit's chat next.
const (
	DefaultLimit = 20
	MaxLimit     = 200
)

// Citation says where a hit came from so a caller can jump back to the
// original message or turn. Target renders it as a link-shaped string; the
// fields are the machine-usable form.
type Citation struct {
	ChatID  string    `json:"chat_id"`
	EntryID string    `json:"entry_id"`
	Time    time.Time `json:"time"`
}

// Target is the jump-back target of a citation, for example
// jijm://chat/jc_8f21/message/5f0c-….
func (c Citation) Target() string {
	return "jijm://chat/" + url.PathEscape(c.ChatID) + "/message/" + url.PathEscape(c.EntryID)
}

// Hit is one search result: the identity and time of the matching message or
// turn, a readable snippet with surrounding context, and the citation needed
// to read the full turn.
type Hit struct {
	Citation
	Role    string  `json:"role"`
	Seq     int     `json:"seq"`
	Score   float64 `json:"score"`
	Snippet string  `json:"snippet"`
}

// Search returns indexed entries matching q, best match first. It only reads;
// it never changes the index or the transcripts.
func (ix *Index) Search(ctx context.Context, q Query) ([]Hit, error) {
	if err := ix.checkClosed(); err != nil {
		return nil, err
	}
	tokens := queryTokens(q.Terms)
	if len(tokens) == 0 {
		return nil, ErrEmptyQuery
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}

	where := []string{"entries_fts MATCH ?"}
	args := []any{matchExpression(tokens)}
	if !q.From.IsZero() {
		where = append(where, "e.ts >= ?")
		args = append(args, q.From.UnixMilli())
	}
	if !q.To.IsZero() {
		where = append(where, "e.ts <= ?")
		args = append(args, q.To.UnixMilli())
	}
	if q.ChatID != "" {
		where = append(where, "e.chat_id = ?")
		args = append(args, q.ChatID)
	}

	statement := `SELECT e.chat_id, e.entry_id, e.role, e.ts, e.body, e.seq, bm25(entries_fts) AS score
FROM entries_fts
JOIN entries e ON e.id = entries_fts.rowid
WHERE ` + strings.Join(where, " AND ") + `
ORDER BY score, e.ts DESC, e.id
LIMIT ?`
	args = append(args, limit)

	rows, err := ix.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, fmt.Errorf("history: search: %w", err)
	}
	defer rows.Close()

	hits := make([]Hit, 0, limit)
	for rows.Next() {
		var (
			hit     Hit
			ts      int64
			body    string
			seq     int64
			score   float64
			chatID  string
			entryID string
			role    string
		)
		if err := rows.Scan(&chatID, &entryID, &role, &ts, &body, &seq, &score); err != nil {
			return nil, fmt.Errorf("history: read search hit: %w", err)
		}
		hit.Citation = Citation{ChatID: chatID, EntryID: entryID, Time: timeFromMillis(ts)}
		hit.Role = role
		hit.Seq = int(seq)
		hit.Score = score
		hit.Snippet = makeSnippet(body, q.Terms)
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history: search: %w", err)
	}
	return hits, nil
}

// Snippet window sizes, in runes. A hit keeps enough of one side to show what
// the match was about without shipping the whole message.
const (
	snippetBefore = 60
	snippetAfter  = 120
)

// makeSnippet cuts a one-paragraph window around the first query term found
// in body. Whitespace is collapsed so a multi-line tool output stays readable,
// and ellipses mark a window that does not start or end at the body's edge.
// When no term is found literally (a prefix or folded match), the head of the
// body is returned instead.
func makeSnippet(body, query string) string {
	text := strings.Join(strings.Fields(body), " ")
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	folded := make([]rune, len(runes))
	for i, r := range runes {
		folded[i] = unicode.ToLower(r)
	}

	at, matchLen := -1, 0
	for _, term := range strings.Fields(query) {
		needle := []rune(strings.ToLower(term))
		if len(needle) == 0 {
			continue
		}
		if idx := indexRunes(folded, needle); idx >= 0 && (at < 0 || idx < at) {
			at, matchLen = idx, len(needle)
		}
	}
	if at < 0 {
		return clipHead(runes)
	}

	start := at - snippetBefore
	if start < 0 {
		start = 0
	}
	end := at + matchLen + snippetAfter
	if end > len(runes) {
		end = len(runes)
	}
	snippet := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}

// clipHead returns the head of runes with a trailing ellipsis when there is
// more text.
func clipHead(runes []rune) string {
	limit := snippetBefore + snippetAfter
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

// indexRunes reports the first position of needle in hay, or -1.
func indexRunes(hay, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(hay) {
		return -1
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
