package review

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type relationToken struct {
	text       string
	kind       byte // i identifier, s string, p punctuation, n newline
	start, end int
}

// This lexer deliberately rejects ambiguous JavaScript syntax rather than
// treating a regex, JSX text, or template interpolation as executable source.
// Python raw/triple strings are opaque; interpolated strings are rejected.
func relationLex(text string, python bool) ([]relationToken, error) {
	tokens := make([]relationToken, 0)
	line := 1
	i := 0
	// Node and Python both accept a UTF-8 BOM at the start of a file.
	if strings.HasPrefix(text, "\xef\xbb\xbf") {
		i = 3
	}
	for i < len(text) {
		if len(tokens) >= MaxRelationTokens {
			return nil, fmt.Errorf("token limit %d exceeded", MaxRelationTokens)
		}
		c := text[i]
		if c == '\n' {
			tokens = append(tokens, relationToken{text: "\n", kind: 'n', start: line, end: line})
			line++
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\f' {
			i++
			continue
		}
		if (python && c == '#') || (!python && ((i == 0 && strings.HasPrefix(text, "#!")) || strings.HasPrefix(text[i:], "//"))) {
			for i < len(text) && text[i] != '\n' {
				i++
			}
			continue
		}
		if !python && strings.HasPrefix(text[i:], "/*") {
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("unterminated block comment")
			}
			end += i + 4
			line += strings.Count(text[i:end], "\n")
			i = end
			continue
		}
		if !python && (c == '/' || c == '<') {
			return nil, fmt.Errorf("slash expressions or JSX/angle-bracket syntax require a full JavaScript parser")
		}
		if python && c == '\\' && i+1 < len(text) && (text[i+1] == '\n' || strings.HasPrefix(text[i+1:], "\r\n")) {
			i++
			if text[i] == '\r' {
				i++
			}
			i++
			line++
			continue
		}
		if c == '\'' || c == '"' || (!python && c == '`') {
			start, startLine := i, line
			width := 1
			if python && strings.HasPrefix(text[i:], strings.Repeat(string(c), 3)) {
				width = 3
			}
			i += width
			closed := false
			for i < len(text) {
				if strings.HasPrefix(text[i:], strings.Repeat(string(c), width)) {
					i += width
					closed = true
					break
				}
				if !python && c == '`' && strings.HasPrefix(text[i:], "${") {
					return nil, fmt.Errorf("template interpolation requires a full JavaScript parser")
				}
				if text[i] == '\\' {
					i++
					if i >= len(text) {
						break
					}
					// A backslash continues the line over LF or CRLF; both
					// bytes of CRLF belong to the escape, not to the string.
					if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
						i += 2
						line++
						continue
					}
					if text[i] == '\n' {
						i++
						line++
						continue
					}
					i++
					continue
				}
				if text[i] == '\n' {
					if width == 1 && c != '`' {
						return nil, fmt.Errorf("unterminated quoted string")
					}
					line++
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string")
			}
			tokens = append(tokens, relationToken{text: text[start:i], kind: 's', start: startLine, end: line})
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsLetter(r) || r == '_' || (!python && r == '$') {
			start := i
			i += size
			for i < len(text) {
				r, size = utf8.DecodeRuneInString(text[i:])
				if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && (python || r != '$') {
					break
				}
				i += size
			}
			if python && i < len(text) && (text[i] == '\'' || text[i] == '"') {
				switch strings.ToLower(text[start:i]) {
				case "f", "fr", "rf", "t", "tr", "rt":
					return nil, fmt.Errorf("Python interpolated strings require a full Python parser")
				}
			}
			tokens = append(tokens, relationToken{text: text[start:i], kind: 'i', start: line, end: line})
			continue
		}
		tokens = append(tokens, relationToken{text: text[i : i+size], kind: 'p', start: line, end: line})
		i += size
	}
	return tokens, nil
}

func relationWithoutNewlines(tokens []relationToken) []relationToken {
	out := make([]relationToken, 0, len(tokens))
	for _, tok := range tokens {
		if tok.kind != 'n' {
			out = append(out, tok)
		}
	}
	return out
}

func relationDottedName(tokens []relationToken, at int) (string, int) {
	if at >= len(tokens) || !relationPythonName(tokens[at]) {
		return "", at
	}
	start := at
	at++
	for at+1 < len(tokens) && tokens[at].text == "." && relationPythonName(tokens[at+1]) {
		at += 2
	}
	var name strings.Builder
	for _, tok := range tokens[start:at] {
		name.WriteString(tok.text)
	}
	return name.String(), at
}

// relationPythonName rejects Python keywords. JavaScript-only words such as
// "default" and "export" remain valid Python module names.
func relationPythonName(tok relationToken) bool {
	if tok.kind != 'i' {
		return false
	}
	switch tok.text {
	case "False", "None", "True", "and", "as", "assert", "async", "await",
		"break", "class", "continue", "def", "del", "elif", "else", "except",
		"finally", "for", "from", "global", "if", "import", "in", "is",
		"lambda", "nonlocal", "not", "or", "pass", "raise", "return", "try",
		"while", "with", "yield":
		return false
	}
	return true
}

// relationJSBindingName rejects ECMAScript reserved words and strict-mode
// binding names. Contextual words such as assert, async, as, from, and, or,
// not, None, True and False remain ordinary binding identifiers.
func relationJSBindingName(tok relationToken) bool {
	if tok.kind != 'i' {
		return false
	}
	switch tok.text {
	case "arguments", "await", "break", "case", "catch", "class", "const",
		"continue", "debugger", "default", "delete", "do", "else", "enum",
		"eval", "export", "extends", "false", "finally", "for", "function",
		"if", "implements", "import", "in", "instanceof", "interface", "let",
		"new", "null", "package", "private", "protected", "public", "return",
		"static", "super", "switch", "this", "throw", "true", "try", "typeof",
		"var", "void", "while", "with", "yield":
		return false
	}
	return true
}

// relationJSName applies binding-identifier rules to import targets and
// IdentifierName rules to export names, where reserved words such as default
// are legal.
func relationJSName(tok relationToken, export bool) bool {
	if export {
		return tok.kind == 'i'
	}
	return relationJSBindingName(tok)
}
