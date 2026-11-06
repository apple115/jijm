package review

import (
	"fmt"
	"strings"
)

func relationJSImports(text string) ([]relationImport, []string, error) {
	tokens, err := relationLex(text, false)
	if err != nil {
		return nil, nil, err
	}
	tokens = relationWithoutNewlines(tokens)
	imports := []relationImport{}
	restrictions := []string{"JavaScript/TypeScript support is limited to the initial static module declaration block. CommonJS, dynamic import, import attributes, escaped specifiers, JSX and later declarations are not resolved; type-only imports are declarations, not runtime dependencies."}
	for at := 0; at < len(tokens); {
		if tokens[at].text == ";" {
			at++
			continue
		}
		// Directive prologues such as "use client" are opaque strings.
		if tokens[at].kind == 's' {
			next, ok := relationJSEnd(tokens, at+1)
			if !ok || tokens[at].text[0] == '`' {
				break
			}
			at = next
			continue
		}
		if tokens[at].text != "import" && tokens[at].text != "export" {
			break
		}
		start := at
		module, next, basis, ok := relationJSDeclaration(tokens, at)
		if !ok {
			restrictions = append(restrictions, fmt.Sprintf("Unsupported or malformed module declaration at line %d; this declaration and the remaining source were not extracted.", tokens[start].start))
			break
		}
		end := tokens[next-1].end
		after, ok := relationJSEnd(tokens, next)
		if !ok {
			restrictions = append(restrictions, fmt.Sprintf("Unsupported module declaration suffix at line %d; this declaration and the remaining source were not extracted.", tokens[start].start))
			break
		}
		imports = append(imports, relationImport{module: module, basis: basis, start: tokens[start].start, end: end})
		at = after
	}
	return imports, restrictions, nil
}

func relationJSEnd(tokens []relationToken, at int) (int, bool) {
	if at == len(tokens) {
		return at, true
	}
	if tokens[at].text == ";" {
		return at + 1, true
	}
	if at > 0 && tokens[at].start > tokens[at-1].end {
		switch tokens[at].text {
		case "with", "assert", ".", "(", "[", ",", "?", ":", "+", "-", "*", "=", "`":
			return at, false
		}
		return at, true
	}
	return at, false
}

func relationJSDeclaration(tokens []relationToken, at int) (string, int, string, bool) {
	export := tokens[at].text == "export"
	basis := "static-import"
	if export {
		basis = "static-export-from"
	}
	at++
	if at >= len(tokens) {
		return "", at, basis, false
	}
	if !export && tokens[at].kind == 's' {
		module, ok := relationJSModule(tokens[at])
		return module, at + 1, basis, ok
	}
	// "type" can also be an ordinary default binding: import type from "x".
	if tokens[at].text == "type" && at+1 < len(tokens) && tokens[at+1].text != "from" && tokens[at+1].text != "," {
		at++
	}
	if at >= len(tokens) {
		return "", at, basis, false
	}
	if !export && relationJSBindingName(tokens[at]) {
		at++
		if at < len(tokens) && tokens[at].text == "," {
			at++
		} else {
			return relationJSFrom(tokens, at, basis)
		}
	}
	if at >= len(tokens) {
		return "", at, basis, false
	}
	switch tokens[at].text {
	case "*":
		at++
		if at < len(tokens) && tokens[at].text == "as" {
			at++
			if at >= len(tokens) || !relationJSName(tokens[at], export) {
				return "", at, basis, false
			}
			at++
		} else if !export {
			return "", at, basis, false
		}
	case "{":
		var ok bool
		at, ok = relationJSBindings(tokens, at+1, export)
		if !ok {
			return "", at, basis, false
		}
	default:
		return "", at, basis, false
	}
	return relationJSFrom(tokens, at, basis)
}

func relationJSBindings(tokens []relationToken, at int, export bool) (int, bool) {
	for at < len(tokens) && tokens[at].text != "}" {
		if tokens[at].text == "type" && at+1 < len(tokens) && tokens[at+1].kind == 'i' && tokens[at+1].text != "as" {
			at++
		}
		// The first name is a ModuleExportName, so reserved words are valid
		// before an alias; without an alias an import also binds it locally.
		if at >= len(tokens) || tokens[at].kind != 'i' {
			return at, false
		}
		name := tokens[at]
		at++
		aliased := at < len(tokens) && tokens[at].text == "as"
		if !export && !aliased && !relationJSBindingName(name) {
			return at, false
		}
		if aliased {
			at++
			if at >= len(tokens) || !relationJSName(tokens[at], export) {
				return at, false
			}
			at++
		}
		if at < len(tokens) && tokens[at].text == "," {
			at++
			continue
		}
		if at >= len(tokens) || tokens[at].text != "}" {
			return at, false
		}
	}
	return at + 1, at < len(tokens) && tokens[at].text == "}"
}

func relationJSFrom(tokens []relationToken, at int, basis string) (string, int, string, bool) {
	if at+1 >= len(tokens) || tokens[at].text != "from" {
		return "", at, basis, false
	}
	module, ok := relationJSModule(tokens[at+1])
	return module, at + 2, basis, ok
}

func relationJSModule(tok relationToken) (string, bool) {
	if tok.kind != 's' || len(tok.text) < 3 || (tok.text[0] != '\'' && tok.text[0] != '"') || strings.ContainsAny(tok.text, "\\\r\n") {
		return "", false
	}
	return tok.text[1 : len(tok.text)-1], true
}
