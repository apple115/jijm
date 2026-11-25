package sshlogs

import (
	"errors"
	"strconv"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

type Query struct {
	Source   string
	Lines    int
	Offset   int
	Contains string
}

var errQuery = errors.New("expected tail [-n N] SOURCE followed optionally by | grep -F 'literal'")

// ParseQuery reduces a narrow shell grammar to data. Callers execute a
// separately constructed command using their own registered log path.
func ParseQuery(input string, maxLines int) (Query, error) {
	if maxLines < 1 || maxLines > maxQueryLines || len(input) > 1024 || strings.IndexFunc(input, unicode.IsControl) >= 0 {
		return Query{}, errQuery
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX), syntax.KeepComments(true)).Parse(strings.NewReader(input), "")
	if err != nil || len(file.Stmts) != 1 || len(file.Last) != 0 || !plainStmt(file.Stmts[0]) {
		return Query{}, errQuery
	}
	stmt := file.Stmts[0]
	var query Query
	if pipe, ok := stmt.Cmd.(*syntax.BinaryCmd); ok {
		if pipe.Op != syntax.Pipe {
			return Query{}, errQuery
		}
		args := plainArgs(pipe.Y)
		if len(args) != 3 || args[0].Lit() != "grep" || args[1].Lit() != "-F" || len(args[2].Parts) != 1 {
			return Query{}, errQuery
		}
		literal, ok := args[2].Parts[0].(*syntax.SglQuoted)
		if !ok || literal.Dollar || len(literal.Value) == 0 || len(literal.Value) > 256 {
			return Query{}, errQuery
		}
		query.Contains = literal.Value
		stmt = pipe.X
	}
	args := plainArgs(stmt)
	if (len(args) != 2 && len(args) != 4) || args[0].Lit() != "tail" {
		return Query{}, errQuery
	}
	query.Source = args[len(args)-1].Lit()
	if !validAlias(query.Source) {
		return Query{}, errQuery
	}

	query.Lines = min(100, maxLines)
	if len(args) == 4 {
		count := args[2].Lit()
		lines, err := strconv.Atoi(count)
		if args[1].Lit() != "-n" || err != nil || strings.Trim(count, "0123456789") != "" || lines < 1 || lines > maxLines {
			return Query{}, errQuery
		}
		query.Lines = lines
	}
	return query, nil
}

func plainStmt(stmt *syntax.Stmt) bool {
	return stmt != nil && !stmt.Negated && !stmt.Background && !stmt.Coprocess &&
		!stmt.Semicolon.IsValid() && len(stmt.Comments) == 0 && len(stmt.Redirs) == 0
}

func plainArgs(stmt *syntax.Stmt) []*syntax.Word {
	if !plainStmt(stmt) {
		return nil
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 {
		return nil
	}
	return call.Args
}

func validAlias(name string) bool {
	if len(name) < 1 || len(name) > 64 {
		return false
	}
	for i, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || i > 0 && strings.ContainsRune("._-", c) {
			continue
		}
		return false
	}
	return true
}
