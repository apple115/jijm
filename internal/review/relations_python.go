package review

import "fmt"

func relationPythonImports(text string) ([]relationImport, []string, error) {
	tokens, err := relationLex(text, true)
	if err != nil {
		return nil, nil, err
	}
	imports := []relationImport{}
	restrictions := []string{"Python support covers literal import/from declarations at logical statement starts, including indented blocks. Inline suites, dynamic imports and imports inside strings are not extracted; interpolated strings make the version unsupported. Relative names and imported attributes are not resolved; conditional declarations do not prove execution."}
	statement := []relationToken{}
	stack := []string{}
	consume := func() {
		if len(statement) == 0 {
			return
		}
		if statement[0].text == "import" || statement[0].text == "from" {
			found, ok := relationPythonDeclaration(statement)
			if ok {
				imports = append(imports, found...)
			} else if len(restrictions) < 16 {
				restrictions = append(restrictions, fmt.Sprintf("Unsupported or malformed Python import at line %d was not extracted.", statement[0].start))
			} else if len(restrictions) == 16 {
				restrictions = append(restrictions, "Additional unsupported Python declarations were omitted; individual line reports are capped.")
			}
		}
		statement = statement[:0]
	}
	for _, tok := range tokens {
		if tok.kind == 'n' {
			if len(stack) == 0 {
				consume()
			}
			continue
		}
		if tok.kind == 'p' {
			switch tok.text {
			case "(", "[", "{":
				stack = append(stack, tok.text)
			case ")", "]", "}":
				if len(stack) == 0 || !relationBracketsMatch(stack[len(stack)-1], tok.text) {
					return nil, nil, fmt.Errorf("unbalanced Python delimiters")
				}
				stack = stack[:len(stack)-1]
			case ";":
				if len(stack) == 0 {
					consume()
					continue
				}
			}
		}
		statement = append(statement, tok)
	}
	if len(stack) != 0 {
		return nil, nil, fmt.Errorf("unbalanced Python delimiters")
	}
	consume()
	return imports, restrictions, nil
}

func relationBracketsMatch(left, right string) bool {
	return left == "(" && right == ")" || left == "[" && right == "]" || left == "{" && right == "}"
}

func relationPythonDeclaration(tokens []relationToken) ([]relationImport, bool) {
	start, end := tokens[0].start, tokens[len(tokens)-1].end
	makeImport := func(module string) relationImport {
		return relationImport{module: module, basis: "static-import", start: start, end: end}
	}
	if tokens[0].text == "import" {
		names, ok := relationPythonNames(tokens[1:], true, false)
		if !ok {
			return nil, false
		}
		imports := make([]relationImport, 0, len(names))
		for _, name := range names {
			imports = append(imports, makeImport(name))
		}
		return imports, true
	}
	at := 1
	module := ""
	for at < len(tokens) && tokens[at].text == "." {
		module += "."
		at++
	}
	name, next := relationDottedName(tokens, at)
	module += name
	at = next
	if module == "" || at >= len(tokens) || tokens[at].text != "import" {
		return nil, false
	}
	at++
	if at >= len(tokens) {
		return nil, false
	}
	names := tokens[at:]
	parenthesized := len(names) >= 2 && names[0].text == "(" && names[len(names)-1].text == ")"
	if parenthesized {
		names = names[1 : len(names)-1]
	}
	if len(names) == 1 && names[0].text == "*" && !parenthesized {
		return []relationImport{makeImport(module)}, true
	}
	if _, ok := relationPythonNames(names, false, parenthesized); !ok {
		return nil, false
	}
	// from pkg import thing proves a declaration from pkg, not that thing is a module.
	return []relationImport{makeImport(module)}, true
}

func relationPythonNames(tokens []relationToken, dotted, trailingComma bool) ([]string, bool) {
	names := []string{}
	for at := 0; at < len(tokens); {
		if !relationPythonName(tokens[at]) {
			return nil, false
		}
		name := tokens[at].text
		at++
		if dotted {
			name, at = relationDottedName(tokens, at-1)
		}
		names = append(names, name)
		if at < len(tokens) && tokens[at].text == "as" {
			at++
			if at >= len(tokens) || !relationPythonName(tokens[at]) {
				return nil, false
			}
			at++
		}
		if at == len(tokens) {
			return names, true
		}
		if tokens[at].text != "," {
			return nil, false
		}
		at++
		if at == len(tokens) {
			return names, trailingComma
		}
	}
	return nil, false
}
