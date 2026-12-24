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

const (
	BotHistoryDefaultLimit = 20
	BotHistoryMaxLimit     = 200

	BotHistoryMaxOutputBytes = 2 << 10

	BotHistorySnippetBefore = 60
	BotHistorySnippetAfter  = 120

	BotHistoryMaxQueryTokens = 64

	BotHistoryToolsFieldMaxRunes = 2000
)

var ErrBotHistoryEmptyQuery = errors.New("app: history terms have no searchable characters")

type BotHistoryQuery struct {
	Terms  string
	From   time.Time
	To     time.Time
	ChatID string
	Limit  int
}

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

type BotHistoryHit struct {
	ChatID  string
	ItemID  string
	Role    string
	Time    time.Time
	Seq     int
	Score   float64
	Snippet string
}

type BotHistoryQueryToken struct {
	text   string
	prefix bool
}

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

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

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

func botHistoryClipHead(runes []rune) string {
	limit := BotHistorySnippetBefore + BotHistorySnippetAfter
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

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
