package core

import (
	"errors"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jijm/internal/memory"
)

// The bot's history_search reads the project's chat documents directly. The
// conversation is already persisted there, so the derived SQLite index that
// used to carry a second copy (internal/history) is gone: only the projection
// and the ranking moved. The tool's arguments and its result shape are
// unchanged, and the scope is the chats this bot owns (its own chat and the
// work chats it opened).
//
// The projection keeps what the index used to keep (docs/project-bot.md 5.1):
// the text of a user or assistant row, a tool call's name and its input, and a
// truncated tool result. Worker terminal output is not part of a chat
// document, so it stays out, exactly as before.
//
// Three boundaries are deliberate, and they are documented as such in
// docs/project-bot.md 5.1 rather than repaired here:
//
//   - a run's event batch is turn text sent straight to the sidecar
//     (bot_chat.go's event turn), never a chat row, so it has nothing to read;
//   - a transcript "system" line becomes a chat row only for
//     local_command_output, so other meta lines are absent;
//   - a tool result is searched after stripANSI, which is the text a person
//     reads, not the escape-laden bytes the old index held.
//
// Each boundary only ever narrows what a search can find. No hit it returns is
// unreadable: every row here is a row chat_read can open.

const (
	// BotHistoryDefaultLimit and BotHistoryMaxLimit bound one search result.
	BotHistoryDefaultLimit = 20
	BotHistoryMaxLimit     = 200
	// BotHistoryMaxOutputBytes bounds how much of one tool result enters the
	// projection. The full text stays in the document; a hit is meant to be
	// drilled into with chat_read, not read from the snippet.
	BotHistoryMaxOutputBytes = 2 << 10
	// The snippet window, in runes: enough of one side to show what the match
	// was about without shipping a whole message.
	BotHistorySnippetBefore = 60
	BotHistorySnippetAfter  = 120
	// BotHistoryMaxQueryTokens bounds one tokenized query, so a pasted
	// paragraph cannot make the scan quadratic.
	BotHistoryMaxQueryTokens = 64
	// BotHistoryToolsFieldMaxRunes bounds the tool input copied into the
	// projection. A tool input is one JSON object; the cap keeps a pasted
	// file from dwarfing the text around it.
	BotHistoryToolsFieldMaxRunes = 2000
)

// ErrBotHistoryEmptyQuery reports terms that carry no searchable characters.
// The tool turns it into the same policy error it always returned.
var ErrBotHistoryEmptyQuery = errors.New("app: history terms have no searchable characters")

// BotHistoryQuery is one history_search request after validation. Zero time
// bounds and an empty ChatID mean "unbounded".
type BotHistoryQuery struct {
	Terms  string
	From   time.Time
	To     time.Time
	ChatID string
	Limit  int
}

// BotHistoryRow is one searchable conversation row. Text, Tools and Output are
// the three parts of the projection the index used to store; ItemID is the chat
// document's item id, which is also what chat_read reports for the row, so a
// citation points at something the bot can actually open.
type BotHistoryRow struct {
	ChatID string
	ItemID string
	Role   string
	Time   time.Time
	Seq    int
	Text   string
	Tools  string
	Output string
}

// projection is the searchable text of one row. One label per part keeps a
// snippet legible when the match is in a tool call or its result.
func (r BotHistoryRow) projection() string {
	parts := make([]string, 0, 3)
	if r.Text != "" {
		parts = append(parts, r.Text)
	}
	if r.Tools != "" {
		parts = append(parts, "tool "+r.Tools)
	}
	if r.Output != "" {
		parts = append(parts, "tool result: "+r.Output)
	}
	return strings.Join(parts, "\n")
}

// BotHistoryHit is one search result: the row's identity and time, the role, a
// snippet and the citation the tool renders.
type BotHistoryHit struct {
	ChatID  string
	ItemID  string
	Role    string
	Time    time.Time
	Seq     int
	Score   float64
	Snippet string
}

// BotHistoryQueryToken is one term of a query after tokenization. prefix marks
// a Latin word, which also matches indexed words that start with it.
type BotHistoryQueryToken struct {
	text   string
	prefix bool
}

// BotHistoryTokenize splits one query into tokens. It mirrors memory.Tokenize's
// rules for the indexed side: a CJK run contributes its character pairs (or its
// single character), a Latin run contributes one lowercased word, and every
// token must match. The tokenizer itself is shared, so the two sides can never
// disagree about what a Chinese word is.
func BotHistoryTokenize(query string) []BotHistoryQueryToken {
	var tokens []BotHistoryQueryToken
	add := func(t BotHistoryQueryToken) bool {
		if len(tokens) >= BotHistoryMaxQueryTokens {
			return false
		}
		tokens = append(tokens, t)
		return true
	}
terms:
	for _, term := range strings.Fields(query) {
		runes := []rune(term)
		for i := 0; i < len(runes); {
			switch r := runes[i]; {
			case memory.IsCJK(r):
				j := i
				for j < len(runes) && memory.IsCJK(runes[j]) {
					j++
				}
				if j-i == 1 && !add(BotHistoryQueryToken{text: string(runes[i])}) {
					break terms
				}
				for k := i + 1; k < j; k++ {
					if !add(BotHistoryQueryToken{text: string(runes[k-1]) + string(runes[k])}) {
						break terms
					}
				}
				i = j
			case isWordRune(r):
				j := i
				for j < len(runes) && isWordRune(runes[j]) && !memory.IsCJK(runes[j]) {
					j++
				}
				if !add(BotHistoryQueryToken{text: strings.ToLower(string(runes[i:j])), prefix: true}) {
					break terms
				}
				i = j
			default:
				i++
			}
		}
	}
	return tokens
}

// isWordRune reports whether r can be part of a Latin-style word token.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// SearchBotHistory returns the rows matching q, best match first. A row matches
// when every query token matches it: CJK pairs must appear, and a Latin term
// may be a prefix of an indexed word. Ranking is a BM25-shaped score (higher is
// better) with the newest row first on a tie, which is the order the index's
// bm25-plus-recency query produced.
func SearchBotHistory(rows []BotHistoryRow, q BotHistoryQuery) ([]BotHistoryHit, error) {
	tokens := BotHistoryTokenize(q.Terms)
	if len(tokens) == 0 {
		return nil, ErrBotHistoryEmptyQuery
	}
	limit := q.Limit
	if limit <= 0 {
		limit = BotHistoryDefaultLimit
	}
	if limit > BotHistoryMaxLimit {
		limit = BotHistoryMaxLimit
	}

	// Only rows inside the time and chat bounds are candidates; everything else
	// is filtered before tokenizing, so a narrow query scans a narrow set.
	//
	// The per-row check is a plain substring test first: every token the exact
	// match could accept also appears literally in the projection (a Latin
	// prefix is a substring of the words it prefixes), so a row that fails the
	// substring test cannot match and is dropped without building a token set.
	// That keeps a project-sized scan cheap: only the rows that can match pay
	// for tokenizing.
	type candidate struct {
		row  BotHistoryRow
		set  map[string]bool
		size int
	}
	candidates := make([]candidate, 0, len(rows))
	for _, row := range rows {
		if q.ChatID != "" && row.ChatID != q.ChatID {
			continue
		}
		if !q.From.IsZero() && row.Time.Before(q.From) {
			continue
		}
		if !q.To.IsZero() && row.Time.After(q.To) {
			continue
		}
		text := row.projection()
		if text == "" || !botHistoryCouldMatch(text, tokens) {
			continue
		}
		set := memory.Tokenize(text)
		if len(set) == 0 {
			continue
		}
		candidates = append(candidates, candidate{row: row, set: set, size: len(set)})
	}
	if len(candidates) == 0 {
		return []BotHistoryHit{}, nil
	}

	// termFreq is one row's match count per query token; a zero anywhere drops
	// the row. docFreq feeds the idf below.
	total := len(candidates)
	docFreq := make([]int, len(tokens))
	var termFreq [][]int
	for _, cand := range candidates {
		freq := make([]int, len(tokens))
		matched := true
		for i, token := range tokens {
			freq[i] = botHistoryTokenFreq(cand.set, token)
			if freq[i] == 0 {
				matched = false
				break
			}
		}
		termFreq = append(termFreq, freq)
		if !matched {
			continue
		}
		for i, n := range freq {
			if n > 0 {
				docFreq[i]++
			}
		}
	}

	hits := make([]BotHistoryHit, 0, limit)
	for i, cand := range candidates {
		score := 0.0
		matched := true
		for t := range tokens {
			freq := termFreq[i][t]
			if freq == 0 {
				matched = false
				break
			}
			idf := math.Log(1 + (float64(total)-float64(docFreq[t])+0.5)/(float64(docFreq[t])+0.5))
			tf := float64(freq)
			score += idf * (tf * 2.2) / (tf + 1.2)
		}
		if !matched {
			continue
		}
		hits = append(hits, BotHistoryHit{
			ChatID:  cand.row.ChatID,
			ItemID:  cand.row.ItemID,
			Role:    cand.row.Role,
			Time:    cand.row.Time,
			Seq:     cand.row.Seq,
			Score:   score,
			Snippet: BotHistorySnippet(cand.row.projection(), q.Terms),
		})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if !hits[i].Time.Equal(hits[j].Time) {
			return hits[i].Time.After(hits[j].Time)
		}
		if hits[i].ChatID != hits[j].ChatID {
			return hits[i].ChatID < hits[j].ChatID
		}
		return hits[i].Seq < hits[j].Seq
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// botHistoryCouldMatch is the cheap reject before tokenizing: it reports
// whether every query token appears literally in the projection (a Latin term
// may appear inside a longer word). It never rejects a row the exact match
// would accept, because a prefix is a substring and a CJK pair is its two
// characters in order.
func botHistoryCouldMatch(text string, tokens []BotHistoryQueryToken) bool {
	lower := strings.ToLower(text)
	for _, token := range tokens {
		if token.text == "" {
			continue
		}
		if !strings.Contains(lower, token.text) {
			return false
		}
	}
	return true
}

// botHistoryTokenFreq counts how many indexed tokens one query token matches.
// A Latin term is a prefix match against the indexed words; a CJK token is an
// exact match against an indexed character or character pair.
func botHistoryTokenFreq(set map[string]bool, token BotHistoryQueryToken) int {
	if token.text == "" {
		return 0
	}
	if !token.prefix {
		if set[token.text] {
			return 1
		}
		return 0
	}
	n := 0
	for indexed := range set {
		if strings.HasPrefix(indexed, token.text) {
			n++
		}
	}
	return n
}

// BotHistorySnippet cuts a one-paragraph window around the first query term
// found in body. Whitespace is collapsed so a multi-line tool output stays
// readable, and ellipses mark a window that does not start or end at the body's
// edge. When no term is found literally (a prefix or folded match), the head of
// the body is returned instead. This is the window the index's snippets used.
func BotHistorySnippet(body, query string) string {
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
		if idx := botHistoryIndexRunes(folded, needle); idx >= 0 && (at < 0 || idx < at) {
			at, matchLen = idx, len(needle)
		}
	}
	if at < 0 {
		return botHistoryClipHead(runes)
	}

	start := at - BotHistorySnippetBefore
	if start < 0 {
		start = 0
	}
	end := at + matchLen + BotHistorySnippetAfter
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

// botHistoryClipHead returns the head of runes with a trailing ellipsis when
// there is more text.
func botHistoryClipHead(runes []rune) string {
	limit := BotHistorySnippetBefore + BotHistorySnippetAfter
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

// botHistoryIndexRunes reports the first position of needle in hay, or -1.
func botHistoryIndexRunes(hay, needle []rune) int {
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

// BotHistoryTruncateOutput bounds one tool result the way the index did: a byte
// cut on a rune boundary plus an ellipsis, so a reader can tell the projection
// holds only a prefix.
func BotHistoryTruncateOutput(s string) string {
	if len(s) <= BotHistoryMaxOutputBytes {
		return s
	}
	cut := BotHistoryMaxOutputBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		return ""
	}
	return s[:cut] + "…"
}
