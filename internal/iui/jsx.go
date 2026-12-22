package iui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	allowedImports = map[string]bool{
		"react":             true,
		"react/jsx-runtime": true,
		"jijm":              true,
		"jijm/ui":           true,
	}

	reImportStmt  = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+(?:(?:[^;"'\r\n]|\{[\s\S]*?\})*?\s+from[ \t]+)?["']([^"']+)["'][ \t]*(?:;|[ \t]*\r?$)`)
	reExportDecl  = regexp.MustCompile(`(?m)^([ \t]*)export[ \t]+((?:async[ \t]+)?function|const|let|var|type|interface|class)\b`)
	reTopFunc     = regexp.MustCompile(`(?m)^(?:async[ \t]+)?function[ \t]+([A-Z][A-Za-z0-9_$]*)[ \t]*[(<]`)
	reTopConst    = regexp.MustCompile(`(?m)^(?:const|let|var)[ \t]+([A-Z][A-Za-z0-9_$]*)[ \t]*(?::[^=]+)?=[ \t]*(?:async[ \t]+)?(?:\(|[A-Za-z_$][A-Za-z0-9_$]*[ \t]*=>|function\b)`)
	reExpDefFunc  = regexp.MustCompile(`(?m)^([ \t]*)export[ \t]+default[ \t]+(async[ \t]+)?function[ \t]+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reExpDefAnon  = regexp.MustCompile(`(?m)^([ \t]*)export[ \t]+default[ \t]+`)
	reExpDefIdent = regexp.MustCompile(`^([A-Za-z_$][A-Za-z0-9_$]*)[ \t]*;?[ \t]*(?:\r?\n|$)`)
)

// TranspileJSX prepares an LLM-authored JSX/TSX snippet for compilation via
// moejs.CompileScriptWith(..., CompileOptions{TypeScript: true}).
// The returned script is wrapped in an IIFE so streaming hot-reloads never
// collide on top-level declarations, and evaluates to the entry component
// function as its completion value.
func TranspileJSX(src string, streaming bool) (string, error) {
	if len(src) > MaxSourceBytes {
		return "", fmt.Errorf("ui source exceeds %d bytes", MaxSourceBytes)
	}
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if strings.TrimSpace(src) == "" {
		return "", fmt.Errorf("ui source is empty")
	}

	var err error
	src, err = stripImports(src)
	if err != nil {
		return "", err
	}

	trimmed := skipLeadingSpaceAndComments(src)
	if trimmed == "" {
		return "", fmt.Errorf("ui source is empty")
	}

	bareJSX := strings.HasPrefix(trimmed, "<")
	entryName := ""

	if !bareJSX {
		src, entryName = rewriteExports(src)
		if entryName == "" {
			entryName = detectEntryComponent(src)
		}
	}

	p := &jsxParser{
		src:       src,
		streaming: streaming,
		prevKind:  tokStart,
	}
	lowered, err := p.parseJS(0)
	if err != nil {
		return "", err
	}

	if bareJSX {
		lowered = strings.TrimSpace(lowered)
		if lowered == "" {
			return "", fmt.Errorf("incomplete ui jsx")
		}
		return "(function() {\nvar __jijmEntry = function() { return (\n" + lowered + "\n); };\nreturn __jijmEntry;\n})();\n", nil
	}

	if streaming {
		lowered = closeOpenDelimiters(lowered)
	}

	var b strings.Builder
	b.WriteString("(function() {\nvar __jijmEntry;\n")
	b.WriteString(lowered)
	b.WriteString("\n")
	if entryName != "" && entryName != "__jijmEntry" {
		b.WriteString("if (typeof " + entryName + " === \"function\") { __jijmEntry = " + entryName + "; }\n")
	}
	b.WriteString("return __jijmEntry;\n})();\n")
	return b.String(), nil
}

func stripImports(src string) (string, error) {
	var firstErr error
	out := reImportStmt.ReplaceAllStringFunc(src, func(match string) string {
		if firstErr != nil {
			return match
		}
		sub := reImportStmt.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		spec := strings.TrimSpace(sub[1])
		// Keep comment-only lines untouched if regex accidentally crossed them.
		if strings.HasPrefix(strings.TrimSpace(match), "//") {
			return match
		}
		if !allowedImports[spec] {
			firstErr = fmt.Errorf("unsupported import %q", spec)
			return match
		}
		// Preserve line count for readable error stacks.
		return strings.Repeat("\n", strings.Count(match, "\n"))
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

func rewriteExports(src string) (string, string) {
	entryName := ""

	// export default function App(...) -> function App(...)
	if loc := reExpDefFunc.FindStringSubmatchIndex(src); loc != nil {
		indent := src[loc[2]:loc[3]]
		asyncKW := ""
		if loc[4] >= 0 {
			asyncKW = src[loc[4]:loc[5]]
		}
		name := src[loc[6]:loc[7]]
		entryName = name
		src = src[:loc[0]] + indent + asyncKW + "function " + name + src[loc[1]:]
	} else if loc := reExpDefAnon.FindStringSubmatchIndex(src); loc != nil {
		indent := src[loc[2]:loc[3]]
		after := src[loc[1]:]
		if idm := reExpDefIdent.FindStringSubmatch(after); idm != nil && !isJSKeyword(idm[1]) {
			entryName = idm[1]
			src = src[:loc[0]] + indent + src[loc[1]:]
		} else {
			entryName = "__jijmEntry"
			src = src[:loc[0]] + indent + "__jijmEntry = " + src[loc[1]:]
		}
	}

	// Strip remaining `export ` modifiers on declarations.
	src = reExportDecl.ReplaceAllString(src, "$1$2")
	return src, entryName
}

func detectEntryComponent(src string) string {
	// Prefer explicit App component.
	for _, m := range reTopFunc.FindAllStringSubmatch(src, -1) {
		if m[1] == "App" {
			return "App"
		}
	}
	for _, m := range reTopConst.FindAllStringSubmatch(src, -1) {
		if m[1] == "App" {
			return "App"
		}
	}
	// Otherwise prefer the last top-level capitalized function/const component.
	last := ""
	bestIdx := -1
	for _, loc := range reTopFunc.FindAllStringSubmatchIndex(src, -1) {
		if loc[0] > bestIdx {
			bestIdx = loc[0]
			last = src[loc[2]:loc[3]]
		}
	}
	for _, loc := range reTopConst.FindAllStringSubmatchIndex(src, -1) {
		if loc[0] > bestIdx {
			bestIdx = loc[0]
			last = src[loc[2]:loc[3]]
		}
	}
	return last
}

func skipLeadingSpaceAndComments(s string) string {
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			i += 2
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return ""
			}
			i += 2 + end + 2
			continue
		}
		break
	}
	return s[i:]
}

type tokKind uint8

const (
	tokStart tokKind = iota
	tokExprStart
	tokIdent
	tokLiteral
	tokClose
	tokArrow
)

type jsxParser struct {
	src       string
	pos       int
	streaming bool
	prevKind  tokKind
	truncated bool
}

// parseJS parses JavaScript/TS until EOF, or when stopBrace > 0 until the
// matching '}' at brace depth 0.
func (p *jsxParser) parseJS(stopBrace int) (string, error) {
	var out strings.Builder
	depth := 0
	for p.pos < len(p.src) {
		c := p.src[p.pos]

		// Whitespace
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			out.WriteByte(c)
			p.pos++
			continue
		}

		// Comments
		if c == '/' && p.pos+1 < len(p.src) {
			next := p.src[p.pos+1]
			if next == '/' {
				start := p.pos
				p.pos += 2
				for p.pos < len(p.src) && p.src[p.pos] != '\n' {
					p.pos++
				}
				out.WriteString(p.src[start:p.pos])
				continue
			}
			if next == '*' {
				start := p.pos
				end := strings.Index(p.src[p.pos+2:], "*/")
				if end < 0 {
					if p.streaming {
						p.pos = len(p.src)
						out.WriteString(p.src[start:])
						out.WriteString("*/")
						p.truncated = true
						return out.String(), nil
					}
					return "", fmt.Errorf("unterminated block comment")
				}
				p.pos += 2 + end + 2
				out.WriteString(p.src[start:p.pos])
				continue
			}
		}

		// Strings
		if c == '\'' || c == '"' {
			lit, err := p.scanString(c)
			if err != nil {
				return "", err
			}
			out.WriteString(lit)
			p.prevKind = tokLiteral
			continue
		}

		// Template literal (may contain ${...} with nested JSX!)
		if c == '`' {
			lit, err := p.scanTemplate()
			if err != nil {
				return "", err
			}
			out.WriteString(lit)
			p.prevKind = tokLiteral
			continue
		}

		// Regex literal vs division
		if c == '/' && p.canStartRegex() {
			lit, err := p.scanRegex()
			if err != nil {
				return "", err
			}
			out.WriteString(lit)
			p.prevKind = tokLiteral
			continue
		}

		// Potential JSX
		if c == '<' && p.looksLikeJSX() {
			jsx, ok, err := p.parseJSXElement()
			if err != nil {
				return "", err
			}
			if ok {
				out.WriteString(jsx)
				p.prevKind = tokClose
				continue
			}
			// Streaming truncation right at an incomplete opening tag.
			if p.truncated {
				return out.String(), nil
			}
		}

		// Brace tracking for JSX expression containers
		if c == '{' {
			depth++
			out.WriteByte(c)
			p.pos++
			p.prevKind = tokExprStart
			continue
		}
		if c == '}' {
			if stopBrace > 0 && depth == 0 {
				p.pos++
				return out.String(), nil
			}
			if depth > 0 {
				depth--
			}
			out.WriteByte(c)
			p.pos++
			p.prevKind = tokClose
			continue
		}

		// Arrow =>
		if c == '=' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
			out.WriteString("=>")
			p.pos += 2
			p.prevKind = tokArrow
			continue
		}

		// Identifiers / keywords
		if isIdentStart(c) {
			start := p.pos
			p.pos++
			for p.pos < len(p.src) && isIdentPart(p.src[p.pos]) {
				p.pos++
			}
			word := p.src[start:p.pos]
			out.WriteString(word)
			if isExprStartKeyword(word) {
				p.prevKind = tokExprStart
			} else {
				p.prevKind = tokIdent
			}
			continue
		}

		// Numbers
		if c >= '0' && c <= '9' {
			start := p.pos
			p.pos++
			for p.pos < len(p.src) && (isIdentPart(p.src[p.pos]) || p.src[p.pos] == '.') {
				p.pos++
			}
			out.WriteString(p.src[start:p.pos])
			p.prevKind = tokLiteral
			continue
		}

		// Punctuators
		out.WriteByte(c)
		p.pos++
		switch c {
		case ')', ']':
			p.prevKind = tokClose
		case '(', '[', ',', ';', ':', '?', '=', '!', '&', '|', '^', '~', '+', '-', '*', '%', '<', '>':
			p.prevKind = tokExprStart
		default:
			p.prevKind = tokExprStart
		}
	}
	return out.String(), nil
}

func (p *jsxParser) canStartRegex() bool {
	return p.prevKind == tokStart || p.prevKind == tokExprStart || p.prevKind == tokArrow
}

func (p *jsxParser) looksLikeJSX() bool {
	if p.prevKind != tokStart && p.prevKind != tokExprStart && p.prevKind != tokArrow {
		return false
	}
	i := p.pos + 1
	if i >= len(p.src) {
		return p.streaming
	}
	// Fragment <>
	if p.src[i] == '>' {
		return true
	}
	if !isIdentStart(p.src[i]) {
		return false
	}
	start := i
	i++
	for i < len(p.src) && (isIdentPart(p.src[i]) || p.src[i] == '.' || p.src[i] == '-') {
		i++
	}
	name := p.src[start:i]
	if i >= len(p.src) {
		// Streaming incomplete tag like `<Card` at EOF.
		return p.streaming
	}
	ch := p.src[i]
	if ch == '>' || ch == '/' {
		return true
	}
	if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
		// Avoid confusing TypeScript generics like `<T extends Foo>` with JSX.
		rest := skipLeadingSpaceAndComments(p.src[i:])
		if strings.HasPrefix(rest, "extends ") || strings.HasPrefix(rest, "extends\t") || strings.HasPrefix(rest, "extends\n") {
			return false
		}
		// Single-letter tag name followed by `=` or `,` is likely a TS generic.
		if len(name) == 1 && (strings.HasPrefix(rest, ",") || strings.HasPrefix(rest, "=")) {
			return false
		}
		return true
	}
	return false
}

func (p *jsxParser) parseJSXElement() (string, bool, error) {
	save := p.pos
	if p.pos >= len(p.src) || p.src[p.pos] != '<' {
		return "", false, nil
	}
	p.pos++ // skip '<'

	// Fragment <>...</>
	if p.pos < len(p.src) && p.src[p.pos] == '>' {
		p.pos++
		children, err := p.parseJSXChildren("")
		if err != nil {
			return "", false, err
		}
		return formatH("_Frag", "null", children), true, nil
	}

	tagStart := p.pos
	for p.pos < len(p.src) && (isIdentPart(p.src[p.pos]) || p.src[p.pos] == '.' || p.src[p.pos] == '-') {
		p.pos++
	}
	tag := p.src[tagStart:p.pos]
	if tag == "" {
		if p.streaming && p.pos >= len(p.src) {
			p.truncated = true
			return "", false, nil
		}
		p.pos = save
		return "", false, nil
	}

	props, selfClosing, ok, err := p.parseJSXProps()
	if err != nil {
		return "", false, err
	}
	if !ok {
		if p.streaming {
			p.truncated = true
			return "", false, nil
		}
		p.pos = save
		return "", false, nil
	}

	tagRef := jsxTagExpr(tag)
	if selfClosing {
		return formatH(tagRef, props, nil), true, nil
	}

	children, err := p.parseJSXChildren(tag)
	if err != nil {
		return "", false, err
	}
	return formatH(tagRef, props, children), true, nil
}

func jsxTagExpr(tag string) string {
	if strings.Contains(tag, ".") {
		return tag
	}
	r, _ := utf8.DecodeRuneInString(tag)
	if unicode.IsUpper(r) {
		return tag
	}
	b, _ := json.Marshal(tag)
	return string(b)
}

type jsxPropEntry struct {
	spread bool
	key    string
	val    string
}

func (p *jsxParser) parseJSXProps() (string, bool, bool, error) {
	var entries []jsxPropEntry
	hasSpread := false

	for {
		p.skipWS()
		if p.pos >= len(p.src) {
			if p.streaming {
				return "", false, false, nil
			}
			return "", false, false, fmt.Errorf("unterminated jsx opening tag")
		}
		c := p.src[p.pos]
		if c == '>' {
			p.pos++
			break
		}
		if c == '/' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '>' {
			p.pos += 2
			return buildPropsExpr(entries, hasSpread), true, true, nil
		}
		if c == '/' && p.pos+1 >= len(p.src) && p.streaming {
			return "", false, false, nil
		}

		// Spread {...expr}
		if c == '{' {
			p.pos++
			p.skipWS()
			if strings.HasPrefix(p.src[p.pos:], "...") {
				p.pos += 3
				expr, err := p.parseJS(1)
				if err != nil {
					return "", false, false, err
				}
				if p.truncated {
					return "", false, false, nil
				}
				expr = strings.TrimSpace(expr)
				if expr != "" {
					entries = append(entries, jsxPropEntry{spread: true, val: expr})
					hasSpread = true
				}
				continue
			}
			return "", false, false, fmt.Errorf("invalid jsx attribute expression")
		}

		// Attribute name
		nameStart := p.pos
		for p.pos < len(p.src) && (isIdentPart(p.src[p.pos]) || p.src[p.pos] == '-' || p.src[p.pos] == ':') {
			p.pos++
		}
		name := p.src[nameStart:p.pos]
		if name == "" {
			if p.streaming {
				return "", false, false, nil
			}
			return "", false, false, fmt.Errorf("expected jsx attribute name")
		}

		p.skipWS()
		if p.pos >= len(p.src) {
			if p.streaming {
				return "", false, false, nil
			}
			return "", false, false, fmt.Errorf("unterminated jsx attribute %q", name)
		}
		if p.src[p.pos] != '=' {
			entries = append(entries, jsxPropEntry{key: name, val: "true"})
			continue
		}
		p.pos++ // skip '='
		p.skipWS()
		if p.pos >= len(p.src) {
			if p.streaming {
				return "", false, false, nil
			}
			return "", false, false, fmt.Errorf("missing value for jsx attribute %q", name)
		}

		valCh := p.src[p.pos]
		if valCh == '"' || valCh == '\'' {
			lit, err := p.scanString(valCh)
			if err != nil {
				return "", false, false, err
			}
			if p.truncated {
				return "", false, false, nil
			}
			entries = append(entries, jsxPropEntry{key: name, val: lit})
			continue
		}
		if valCh == '{' {
			p.pos++
			p.prevKind = tokExprStart
			expr, err := p.parseJS(1)
			if err != nil {
				return "", false, false, err
			}
			if p.truncated {
				return "", false, false, nil
			}
			expr = strings.TrimSpace(expr)
			if expr == "" {
				expr = "undefined"
			}
			entries = append(entries, jsxPropEntry{key: name, val: expr})
			continue
		}
		if p.streaming {
			return "", false, false, nil
		}
		return "", false, false, fmt.Errorf("invalid value for jsx attribute %q", name)
	}

	return buildPropsExpr(entries, hasSpread), false, true, nil
}

func buildPropsExpr(entries []jsxPropEntry, hasSpread bool) string {
	if len(entries) == 0 {
		return "null"
	}
	if !hasSpread {
		var b strings.Builder
		b.WriteByte('{')
		for i, e := range entries {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(propKeyExpr(e.key))
			b.WriteString(": ")
			b.WriteString(e.val)
		}
		b.WriteByte('}')
		return b.String()
	}
	var b strings.Builder
	b.WriteString("_assign({}")
	var obj strings.Builder
	flushObj := func() {
		if obj.Len() > 0 {
			b.WriteString(", {")
			b.WriteString(obj.String())
			b.WriteByte('}')
			obj.Reset()
		}
	}
	for _, e := range entries {
		if e.spread {
			flushObj()
			b.WriteString(", ")
			b.WriteString(e.val)
		} else {
			if obj.Len() > 0 {
				obj.WriteString(", ")
			}
			obj.WriteString(propKeyExpr(e.key))
			obj.WriteString(": ")
			obj.WriteString(e.val)
		}
	}
	flushObj()
	b.WriteByte(')')
	return b.String()
}

func propKeyExpr(k string) string {
	if !strings.ContainsAny(k, "-:") && isValidIdent(k) {
		return k
	}
	b, _ := json.Marshal(k)
	return string(b)
}

func (p *jsxParser) parseJSXChildren(openTag string) ([]string, error) {
	var children []string
	var textBuf strings.Builder
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		cleaned := cleanJSXText(textBuf.String())
		textBuf.Reset()
		if cleaned != "" {
			b, _ := json.Marshal(cleaned)
			children = append(children, string(b))
		}
	}

	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '<' {
			// Closing tag </...>
			if p.pos+1 < len(p.src) && p.src[p.pos+1] == '/' {
				flushText()
				p.pos += 2
				nameStart := p.pos
				for p.pos < len(p.src) && (isIdentPart(p.src[p.pos]) || p.src[p.pos] == '.' || p.src[p.pos] == '-') {
					p.pos++
				}
				closeTag := p.src[nameStart:p.pos]
				p.skipWS()
				if p.pos < len(p.src) && p.src[p.pos] == '>' {
					p.pos++
					if closeTag == openTag || (p.streaming && openTag == "") {
						return children, nil
					}
					if p.streaming {
						// Mismatched close while streaming: stop closing at this level.
						return children, nil
					}
					return nil, fmt.Errorf("mismatched jsx closing tag </%s> for <%s>", closeTag, openTag)
				}
				if p.streaming {
					p.truncated = true
					return children, nil
				}
				return nil, fmt.Errorf("unterminated jsx closing tag </%s>", closeTag)
			}
			// Streaming EOF right at '<'
			if p.pos+1 >= len(p.src) && p.streaming {
				flushText()
				p.pos = len(p.src)
				p.truncated = true
				return children, nil
			}
			// Child JSX element
			flushText()
			child, ok, err := p.parseJSXElement()
			if err != nil {
				return nil, err
			}
			if ok {
				children = append(children, child)
			}
			if p.truncated {
				return children, nil
			}
			continue
		}

		if c == '{' {
			flushText()
			p.pos++
			p.prevKind = tokExprStart
			expr, err := p.parseJS(1)
			if err != nil {
				return nil, err
			}
			trimmed := stripJSCommentsOnly(expr)
			if trimmed != "" {
				children = append(children, trimmed)
			}
			if p.truncated {
				return children, nil
			}
			continue
		}

		textBuf.WriteByte(c)
		p.pos++
	}

	flushText()
	if p.streaming {
		p.truncated = true
		return children, nil
	}
	if openTag == "" {
		return nil, fmt.Errorf("unterminated jsx fragment")
	}
	return nil, fmt.Errorf("unterminated jsx element <%s>", openTag)
}

func formatH(tagRef, props string, children []string) string {
	var b strings.Builder
	b.WriteString("_h(")
	b.WriteString(tagRef)
	b.WriteString(", ")
	b.WriteString(props)
	for _, ch := range children {
		b.WriteString(", ")
		b.WriteString(ch)
	}
	b.WriteByte(')')
	return b.String()
}

func cleanJSXText(raw string) string {
	if !strings.ContainsRune(raw, '\n') {
		return decodeEntities(raw)
	}
	lines := strings.Split(raw, "\n")
	var kept []string
	last := len(lines) - 1
	for i, line := range lines {
		if i > 0 {
			line = strings.TrimLeft(line, " \t")
		}
		if i < last {
			line = strings.TrimRight(line, " \t")
		}
		if line != "" {
			kept = append(kept, line)
		}
	}
	return decodeEntities(strings.Join(kept, " "))
}

func decodeEntities(s string) string {
	if !strings.ContainsRune(s, '&') {
		return s
	}
	r := strings.NewReplacer(
		"&lt;", "<",
		"&gt;", ">",
		"&amp;", "&",
		"&quot;", `"`,
		"&#39;", "'",
		"&apos;", "'",
		"&nbsp;", " ",
	)
	return r.Replace(s)
}

func stripJSCommentsOnly(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	// Quick check for JSX comment-only expressions {/* ... */}.
	if strings.HasPrefix(trimmed, "/*") && strings.HasSuffix(trimmed, "*/") && strings.Count(trimmed, "*/") == 1 {
		return ""
	}
	return trimmed
}

func (p *jsxParser) scanString(quote byte) (string, error) {
	start := p.pos
	p.pos++ // skip opening quote
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '\\' {
			p.pos += 2
			continue
		}
		if c == quote {
			p.pos++
			return p.src[start:p.pos], nil
		}
		if c == '\n' {
			if p.streaming {
				p.truncated = true
				return p.src[start:p.pos] + string(quote), nil
			}
			return "", fmt.Errorf("unterminated string literal")
		}
		p.pos++
	}
	if p.streaming {
		p.truncated = true
		return p.src[start:] + string(quote), nil
	}
	return "", fmt.Errorf("unterminated string literal")
}

func (p *jsxParser) scanTemplate() (string, error) {
	var b strings.Builder
	b.WriteByte('`')
	p.pos++ // skip '`'
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '\\' {
			b.WriteByte(c)
			p.pos++
			if p.pos < len(p.src) {
				b.WriteByte(p.src[p.pos])
				p.pos++
			}
			continue
		}
		if c == '`' {
			b.WriteByte('`')
			p.pos++
			return b.String(), nil
		}
		if c == '$' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '{' {
			b.WriteString("${")
			p.pos += 2
			p.prevKind = tokExprStart
			inner, err := p.parseJS(1)
			if err != nil {
				return "", err
			}
			b.WriteString(inner)
			b.WriteByte('}')
			continue
		}
		b.WriteByte(c)
		p.pos++
	}
	if p.streaming {
		p.truncated = true
		b.WriteByte('`')
		return b.String(), nil
	}
	return "", fmt.Errorf("unterminated template literal")
}

func (p *jsxParser) scanRegex() (string, error) {
	start := p.pos
	p.pos++ // skip '/'
	inClass := false
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '\\' {
			p.pos += 2
			continue
		}
		if c == '[' {
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if c == '/' && !inClass {
			p.pos++
			for p.pos < len(p.src) && isIdentPart(p.src[p.pos]) {
				p.pos++
			}
			return p.src[start:p.pos], nil
		} else if c == '\n' {
			if p.streaming {
				p.truncated = true
				return p.src[start:p.pos] + "/", nil
			}
			return "", fmt.Errorf("unterminated regex literal")
		}
		p.pos++
	}
	if p.streaming {
		p.truncated = true
		return p.src[start:] + "/", nil
	}
	return "", fmt.Errorf("unterminated regex literal")
}

func (p *jsxParser) skipWS() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			p.pos++
			continue
		}
		break
	}
}

func closeOpenDelimiters(js string) string {
	var stack []byte
	inSingle, inDouble, inTpl := false, false, false
	inLineComment, inBlockComment := false, false
	for i := 0; i < len(js); i++ {
		c := js[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(js) && js[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inSingle {
			if c == '\\' {
				i++
			} else if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' {
				i++
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inTpl {
			if c == '\\' {
				i++
			} else if c == '`' {
				inTpl = false
			}
			continue
		}
		if c == '/' && i+1 < len(js) {
			if js[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if js[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inTpl = true
		case '(', '[', '{':
			stack = append(stack, c)
		case ')', ']', '}':
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				if (c == ')' && top == '(') || (c == ']' && top == '[') || (c == '}' && top == '{') {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	if len(stack) == 0 {
		return js
	}
	var b strings.Builder
	b.WriteString(js)
	for i := len(stack) - 1; i >= 0; i-- {
		switch stack[i] {
		case '(':
			b.WriteByte(')')
		case '[':
			b.WriteByte(']')
		case '{':
			b.WriteByte('}')
		}
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func isValidIdent(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

func isExprStartKeyword(w string) bool {
	switch w {
	case "return", "throw", "case", "in", "of", "instanceof", "typeof", "void", "delete", "new", "yield", "await", "else", "do":
		return true
	}
	return false
}

func isJSKeyword(w string) bool {
	switch w {
	case "function", "class", "const", "let", "var", "async", "new", "true", "false", "null", "undefined":
		return true
	}
	return false
}
