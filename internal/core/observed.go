package core

import (
	"encoding/json"
	"strings"
)

// ToolPathCandidates walks one tool call's raw JSON input for path-like
// fields, patch file directives and shell command words. Inputs differ
// across Claude Code, Codex, pi and agy; reading the raw JSON keeps the
// host's observed-checkout detection independent of which engine's tool
// name carried the path.
func ToolPathCandidates(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && len(out) < 64 {
			out = append(out, s)
		}
	}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				lk := strings.ToLower(k)
				if s, ok := val.(string); ok {
					switch lk {
					case "file_path", "filepath", "path", "absolute_path", "target_file", "notebook_path", "file", "filename":
						add(s)
					case "cwd", "workdir", "directory", "dir":
						add(s)
					case "patch", "input":
						for _, line := range strings.Split(s, "\n") {
							for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
								if rest, ok := strings.CutPrefix(line, prefix); ok {
									add(rest)
								}
							}
						}
					case "command", "cmd", "commandline", "command_line":
						for _, word := range shellWords(s) {
							add(word)
						}
						// Scripts inside `python -c "..."` or a heredoc are
						// one quoted shell word, so also scan the raw command
						// text for path-like runs.
						for _, token := range scriptPaths(s) {
							add(token)
						}
					}
					continue
				}
				walk(val)
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(v)
	return out
}

// scriptPaths pulls path-like runs out of a command body, including paths
// inside Python/JS code passed to `python -c`, heredocs, or nested
// `bash -lc "..."` strings where shell word splitting leaves one blob.
func scriptPaths(cmd string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		tok := strings.TrimRight(b.String(), ".")
		b.Reset()
		if tok == "" || strings.Contains(tok, "://") || strings.HasPrefix(tok, "//") {
			return
		}
		if strings.HasPrefix(tok, "/") || strings.Contains(tok, "/") {
			out = append(out, tok)
		}
	}
	for _, r := range cmd {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '/' || r == '.' || r == '_' || r == '-' || r == '@' || r == '+' || r == '~' || r == '%' {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}

// shellWords splits a shell command into rough words, keeping quoted
// spans together so a worktree path with spaces resolves.
func shellWords(cmd string) []string {
	var words []string
	var b strings.Builder
	var quote rune
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for _, r := range cmd {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"', '`':
			quote = r
		case ' ', '\t', '\n', '\r', ';', '&', '|', '(', ')', '<', '>':
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return words
}
