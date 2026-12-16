package core

import (
	"html"
	"strings"
	"unicode"
	"unicode/utf8"
)

const chatPreviewMaxRunes = 120

// chatPreviewText turns one message into the plain-text row preview: the first
// visible line, with Markdown block and inline markers removed. It never
// touches the stored message itself.
func chatPreviewText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	inFence := false
	var fenceChar byte
	fenceLen := 0
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !inFence {
			if ch, n, _, ok := markdownFence(line); ok {
				inFence = true
				fenceChar, fenceLen = ch, n
				continue
			}
		} else {
			if ch, n, rest, ok := markdownFence(line); ok &&
				ch == fenceChar && n >= fenceLen && strings.TrimSpace(rest) == "" {
				inFence = false
				continue
			}
			if flat := collapsePreviewSpaces(line); flat != "" {
				return truncatePreview(flat)
			}
			continue
		}
		if isMarkdownRule(line) || isTableSeparator(line) || isLinkDefinition(line) {
			continue
		}
		normalized := stripMarkdownBlockPrefix(line)
		if normalized == "" || isMarkdownRule(normalized) || isTableSeparator(normalized) || isLinkDefinition(normalized) {
			continue
		}
		if strings.HasPrefix(normalized, "|") && strings.HasSuffix(normalized, "|") && len(normalized) >= 2 {
			normalized = strings.ReplaceAll(normalized[1:len(normalized)-1], "|", " ")
		}
		normalized = normalizeInlineMarkdown(normalized)
		normalized = collapsePreviewSpaces(html.UnescapeString(normalized))
		if normalized == "" {
			continue
		}
		return truncatePreview(normalized)
	}
	return ""
}

func truncatePreview(text string) string {
	runes := []rune(text)
	if len(runes) <= chatPreviewMaxRunes {
		return text
	}
	return string(runes[:chatPreviewMaxRunes])
}

func collapsePreviewSpaces(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func markdownFence(line string) (byte, int, string, bool) {
	if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return 0, 0, "", false
	}
	ch := line[0]
	n := 0
	for n < len(line) && line[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, line[n:], true
}

func isMarkdownRule(line string) bool {
	var marker byte
	count := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if marker == 0 {
			marker = c
		} else if c != marker {
			return false
		}
		count++
	}
	return count >= 3
}

func isTableSeparator(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	body := strings.TrimSpace(line)
	body = strings.TrimPrefix(body, "|")
	body = strings.TrimSuffix(body, "|")
	cells := strings.Split(body, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		if cell == "" || !strings.Contains(cell, "-") {
			return false
		}
		for _, r := range cell {
			if r != '-' && r != ':' {
				return false
			}
		}
	}
	return true
}

func isLinkDefinition(line string) bool {
	if !strings.HasPrefix(line, "[") {
		return false
	}
	idx := strings.Index(line, "]:")
	if idx <= 1 {
		return false
	}
	return strings.TrimSpace(line[idx+2:]) != ""
}

func stripMarkdownBlockPrefix(line string) string {
	for {
		line = strings.TrimSpace(line)
		if line == "" {
			return ""
		}
		if line[0] == '>' {
			line = line[1:]
			continue
		}
		if line[0] == '#' {
			n := 0
			for n < len(line) && line[n] == '#' {
				n++
			}
			if n <= 6 && (n == len(line) || isMarkdownSpace(line[n])) {
				line = trimHeadingClosers(strings.TrimSpace(line[n:]))
				continue
			}
		}
		if rest, ok := cutListMarker(line); ok {
			line = rest
			line = strings.TrimSpace(line)
			if len(line) >= 3 && line[0] == '[' &&
				(line[1] == ' ' || line[1] == 'x' || line[1] == 'X') &&
				line[2] == ']' && (len(line) == 3 || isMarkdownSpace(line[3])) {
				if len(line) == 3 {
					line = ""
				} else {
					line = line[4:]
				}
			}
			continue
		}
		return line
	}
}

func trimHeadingClosers(line string) string {
	if line == "" {
		return ""
	}
	end := len(line)
	for end > 0 && line[end-1] == '#' {
		end--
	}
	if end == len(line) {
		return line
	}
	if end == 0 {
		return ""
	}
	if isMarkdownSpace(line[end-1]) {
		return strings.TrimSpace(line[:end-1])
	}
	return line
}

func cutListMarker(line string) (string, bool) {
	if line == "" {
		return line, false
	}
	c := line[0]
	if c == '-' || c == '*' || c == '+' {
		if len(line) == 1 {
			return "", true
		}
		if isMarkdownSpace(line[1]) {
			return line[2:], true
		}
		return line, false
	}
	if c >= '1' && c <= '9' {
		n := 1
		for n < len(line) && n < 9 && line[n] >= '0' && line[n] <= '9' {
			n++
		}
		if n < len(line) && (line[n] == '.' || line[n] == ')') &&
			(n+1 == len(line) || isMarkdownSpace(line[n+1])) {
			if n+1 == len(line) {
				return "", true
			}
			return line[n+2:], true
		}
	}
	return line, false
}

func isMarkdownSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func normalizeInlineMarkdown(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case '\\':
			if i+1 < len(s) && isMarkdownASCIIPunct(s[i+1]) {
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			b.WriteByte(c)
			i++
		case '`':
			n := delimiterRun(s, i, '`')
			if content, end, ok := findCodeSpan(s, i+n, n); ok {
				b.WriteString(content)
				i = end
				continue
			}
			b.WriteString(s[i : i+n])
			i += n
		case '<':
			if value, end, ok := normalizeAngleMarkdown(s, i); ok {
				b.WriteString(value)
				i = end
				continue
			}
			b.WriteByte(c)
			i++
		case '!':
			if i+1 < len(s) && s[i+1] == '[' {
				if label, end, ok := parseMarkdownLink(s, i+1); ok {
					b.WriteString(label)
					i = end
					continue
				}
			}
			b.WriteByte(c)
			i++
		case '[':
			if label, end, ok := parseMarkdownLink(s, i); ok {
				b.WriteString(label)
				i = end
				continue
			}
			b.WriteByte(c)
			i++
		case '*', '_', '~':
			n := delimiterRun(s, i, c)
			if n <= 3 && (c != '~' || n == 2) && canOpenDelimiter(s, i, c) {
				if closeAt, ok := findClosingDelimiter(s, i+n, c, n); ok {
					b.WriteString(normalizeInlineMarkdown(s[i+n : closeAt]))
					i = closeAt + n
					continue
				}
			}
			b.WriteString(s[i : i+n])
			i += n
		default:
			r, width := utf8.DecodeRuneInString(s[i:])
			b.WriteRune(r)
			i += width
		}
	}
	return b.String()
}

func isMarkdownASCIIPunct(c byte) bool {
	return strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c) >= 0
}

func delimiterRun(s string, i int, marker byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == marker {
		n++
	}
	return n
}

func needsUnderscoreBoundary(marker byte) bool {
	return marker == '_'
}

func delimiterBeforeRune(s string, i int) rune {
	if i == 0 {
		return 0
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return r
}

func delimiterAfterRune(s string, i int) rune {
	if i >= len(s) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return r
}

func canOpenDelimiter(s string, i int, marker byte) bool {
	next := delimiterAfterRune(s, i+delimiterRun(s, i, marker))
	if next == 0 || unicode.IsSpace(next) {
		return false
	}
	if needsUnderscoreBoundary(marker) {
		prev := delimiterBeforeRune(s, i)
		if prev != 0 && (unicode.IsLetter(prev) || unicode.IsDigit(prev)) {
			return false
		}
	}
	return true
}

func canCloseDelimiter(s string, i, n int, marker byte) bool {
	prev := delimiterBeforeRune(s, i)
	if prev == 0 || unicode.IsSpace(prev) {
		return false
	}
	if needsUnderscoreBoundary(marker) {
		next := delimiterAfterRune(s, i+n)
		if next != 0 && (unicode.IsLetter(next) || unicode.IsDigit(next)) {
			return false
		}
	}
	return true
}

func findCodeSpan(s string, from, markerLen int) (string, int, bool) {
	for i := from; i < len(s); {
		if s[i] == '`' {
			n := delimiterRun(s, i, '`')
			if n == markerLen {
				content := s[from:i]
				if len(content) >= 2 && content[0] == ' ' && content[len(content)-1] == ' ' &&
					strings.Trim(content, " ") != "" {
					content = content[1 : len(content)-1]
				}
				return content, i + n, true
			}
			i += n
			continue
		}
		i++
	}
	return "", 0, false
}

func normalizeAngleMarkdown(s string, i int) (string, int, bool) {
	j := i + 1
	for j < len(s) && s[j] != '>' && s[j] != '\n' {
		j++
	}
	if j >= len(s) || s[j] != '>' {
		return "", 0, false
	}
	content := s[i+1 : j]
	if strings.HasPrefix(content, "http://") || strings.HasPrefix(content, "https://") || strings.HasPrefix(content, "ftp://") {
		return content, j + 1, true
	}
	if strings.HasPrefix(content, "mailto:") {
		return content[len("mailto:"):], j + 1, true
	}
	if strings.Contains(content, "@") && !strings.ContainsAny(content, " \t<>") {
		return content, j + 1, true
	}
	if strings.HasPrefix(content, "!--") || strings.HasPrefix(content, "!") || strings.HasPrefix(content, "?") {
		return "", j + 1, true
	}
	body := content
	if strings.HasPrefix(body, "/") {
		body = body[1:]
	}
	if body != "" {
		r, _ := utf8.DecodeRuneInString(body)
		if unicode.IsLetter(r) {
			return "", j + 1, true
		}
	}
	return "", 0, false
}

func parseMarkdownLink(s string, i int) (string, int, bool) {
	if i >= len(s) || s[i] != '[' {
		return "", 0, false
	}
	depth := 0
	closeAt := -1
	for j := i; j < len(s); {
		c := s[j]
		if c == '\\' && j+1 < len(s) {
			j += 2
			continue
		}
		if c == '`' {
			n := delimiterRun(s, j, '`')
			if _, end, ok := findCodeSpan(s, j+n, n); ok {
				j = end
				continue
			}
			j += n
			continue
		}
		if c == '[' {
			depth++
		} else if c == ']' {
			depth--
			if depth == 0 {
				closeAt = j
				break
			}
		}
		j++
	}
	if closeAt < 0 {
		return "", 0, false
	}
	end := -1
	if closeAt+1 < len(s) && s[closeAt+1] == '(' {
		pDepth := 1
		for k := closeAt + 2; k < len(s); {
			c := s[k]
			if c == '\\' && k+1 < len(s) {
				k += 2
				continue
			}
			if c == '(' {
				pDepth++
			} else if c == ')' {
				pDepth--
				if pDepth == 0 {
					end = k + 1
					break
				}
			}
			k++
		}
	} else if closeAt+1 < len(s) && s[closeAt+1] == '[' {
		for k := closeAt + 2; k < len(s); k++ {
			if s[k] == '\\' && k+1 < len(s) {
				k++
				continue
			}
			if s[k] == ']' {
				end = k + 1
				break
			}
		}
	}
	if end < 0 {
		return "", 0, false
	}
	label := normalizeInlineMarkdown(s[i+1 : closeAt])
	return label, end, true
}

func findClosingDelimiter(s string, from int, marker byte, markerLen int) (int, bool) {
	for i := from; i < len(s); {
		c := s[i]
		if c == '\\' && i+1 < len(s) && isMarkdownASCIIPunct(s[i+1]) {
			i += 2
			continue
		}
		if c == '`' {
			n := delimiterRun(s, i, '`')
			if _, end, ok := findCodeSpan(s, i+n, n); ok {
				i = end
				continue
			}
			i += n
			continue
		}
		if c == '<' {
			if _, end, ok := normalizeAngleMarkdown(s, i); ok {
				i = end
				continue
			}
			i++
			continue
		}
		if c == '!' && i+1 < len(s) && s[i+1] == '[' {
			if _, end, ok := parseMarkdownLink(s, i+1); ok {
				i = end
				continue
			}
		}
		if c == '[' {
			if _, end, ok := parseMarkdownLink(s, i); ok {
				i = end
				continue
			}
		}
		if c == marker {
			n := delimiterRun(s, i, marker)
			if n == markerLen && canCloseDelimiter(s, i, n, marker) {
				return i, true
			}
			i += n
			continue
		}
		i++
	}
	return 0, false
}
