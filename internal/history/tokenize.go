package history

import (
	"strings"
	"unicode"
)

// The index cannot use FTS5's default tokenizer for Chinese: unicode61 treats
// a whole run of Han characters as a single token, so 记忆 would not match
// 项目记忆的存储方案 at all. It cannot use the trigram tokenizer either,
// because trigram queries need at least three characters and most Chinese
// words are two. Instead the projection is re-tokenized here, before it
// reaches FTS5, into tokens that unicode61 keeps whole:
//
//   - a Han/Kana/Hangul run contributes every single character and every
//     adjacent pair of characters;
//   - a Latin letter or digit run contributes itself, lowercased, as one
//     token.
//
// Queries are re-tokenized the same way, and every resulting token must
// match, so a two-character Chinese word behaves like a word and a longer
// Chinese phrase requires its character pairs to appear in order.
//
// The scheme is proven by TestChineseMidSentence, which searches a word from
// the middle of a Chinese sentence.

// analyze turns text into the space-separated token stream stored in the
// full-text index. Order is preserved so FTS5 positions stay meaningful.
func analyze(text string) string {
	runes := []rune(text)
	var b strings.Builder
	for i := 0; i < len(runes); {
		switch r := runes[i]; {
		case isCJK(r):
			j := i
			for j < len(runes) && isCJK(runes[j]) {
				j++
			}
			for k := i; k < j; k++ {
				writeToken(&b, string(runes[k]))
				if k > i {
					writeToken(&b, string(runes[k-1])+string(runes[k]))
				}
			}
			i = j
		case isWordRune(r):
			j := i
			for j < len(runes) && isWordRune(runes[j]) && !isCJK(runes[j]) {
				j++
			}
			writeToken(&b, strings.ToLower(string(runes[i:j])))
			i = j
		default:
			i++
		}
	}
	return b.String()
}

// queryToken is one term of a query after tokenization. prefix marks a Latin
// word, which also matches indexed words that start with it.
type queryToken struct {
	text   string
	prefix bool
}

// maxQueryTokens bounds the size of the generated FTS5 expression. Longer
// queries use their leading tokens, which keeps a pasted paragraph from
// producing an expression SQLite refuses to compile.
const maxQueryTokens = 64

// queryTokens tokenizes a user query. Terms are separated by whitespace and
// each term is split into CJK runs and Latin runs. A CJK run yields its
// character pairs (or the single character when it has only one); a Latin run
// yields one lowercased word. Terms with no searchable characters contribute
// nothing.
func queryTokens(query string) []queryToken {
	var tokens []queryToken
	add := func(t queryToken) bool {
		if len(tokens) >= maxQueryTokens {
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
			case isCJK(r):
				j := i
				for j < len(runes) && isCJK(runes[j]) {
					j++
				}
				if j-i == 1 && !add(queryToken{text: string(runes[i])}) {
					break terms
				}
				for k := i + 1; k < j; k++ {
					if !add(queryToken{text: string(runes[k-1]) + string(runes[k])}) {
						break terms
					}
				}
				i = j
			case isWordRune(r):
				j := i
				for j < len(runes) && isWordRune(runes[j]) && !isCJK(runes[j]) {
					j++
				}
				if !add(queryToken{text: strings.ToLower(string(runes[i:j])), prefix: true}) {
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

// matchExpression renders tokens as an FTS5 expression. Every token must
// match. Tokens come only from analyze/queryTokens, whose output is limited
// to letters, digits, underscores and CJK, so quoting cannot be escaped.
func matchExpression(tokens []queryToken) string {
	parts := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if t.text == "" {
			continue
		}
		if t.prefix {
			parts = append(parts, `"`+t.text+`"*`)
		} else {
			parts = append(parts, `"`+t.text+`"`)
		}
	}
	return strings.Join(parts, " AND ")
}

// writeToken appends one token with a single separating space.
func writeToken(b *strings.Builder, token string) {
	if token == "" {
		return
	}
	if b.Len() > 0 {
		b.WriteByte(' ')
	}
	b.WriteString(token)
}

// isCJK reports whether r belongs to a script written without spaces. Runs of
// these characters are split into character pairs for indexing.
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
}

// isWordRune reports whether r can be part of a Latin-style word token.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
