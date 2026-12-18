package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// observedWorkspaceState is the working checkout the active chat's agent
// most recently wrote in, read from its own file-writing tool calls. It is
// UI-only: the chat's saved workspace keeps deciding the engine's cwd, while
// the composer chip and Git panel can follow the worktree the agent moved
// into on its own.
type observedWorkspaceState struct {
	chatID, sig    string
	repo, worktree string
	found          bool
	// dismissed remembers the tool signature a person manually chose a
	// workspace over, so an explicit pick wins until the agent writes again.
	dismissed map[string]string
}

// observedWorkspaceSignature changes when a new tool call arrives or the
// newest one settles, which is when a created worktree can first be seen.
func observedWorkspaceSignature(c *chatState) string {
	if c == nil {
		return ""
	}
	n := len(c.items)
	for i := n - 1; i >= 0; i-- {
		it := &c.items[i]
		if it.Kind != ChatTool {
			continue
		}
		return fmt.Sprintf("%s|%d|%s|%t|%t|%d", c.meta.ID, n, it.ID, it.ToolDone, it.ToolOK, it.ToolEnd.UnixNano())
	}
	return fmt.Sprintf("%s|%d", c.meta.ID, n)
}

// syncObservedWorkspace recomputes the active chat's observed checkout when
// its tool activity changed.
func (a *App) syncObservedWorkspace() {
	st := &a.workspace.observed
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || a.chatIsRemote(c) ||
		strings.TrimSpace(c.meta.ProjectID) == "" || !a.isLocalHostID(a.chatHostID(c)) {
		st.chatID, st.sig, st.repo, st.worktree, st.found = "", "", "", "", false
		return
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok || a.projectOnRemoteHost(p) || strings.TrimSpace(p.Path) == "" {
		st.chatID, st.sig, st.repo, st.worktree, st.found = "", "", "", "", false
		return
	}
	sig := observedWorkspaceSignature(c)
	if st.chatID == c.meta.ID && st.sig == sig {
		return
	}
	st.chatID, st.sig = c.meta.ID, sig
	st.repo, st.worktree, st.found = a.detectObservedWorkspace(c, p)
}

// observedWorkspaceActive reports whether the active chat is currently
// showing a checkout observed from its agent's tool calls.
func (a *App) observedWorkspaceActive() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || strings.TrimSpace(c.meta.ProjectID) == "" || a.chatIsRemote(c) {
		return false
	}
	a.syncObservedWorkspace()
	st := &a.workspace.observed
	return st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig
}

// chatEffectiveWorkspace is the workspace the chat surfaces should show:
// the agent-observed worktree while it is editing there, otherwise the
// workspace saved on the chat row.
func (a *App) chatEffectiveWorkspace(c *chatState) (repo, worktree string) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return "", ""
	}
	repo, worktree = chatWorkspaceRepoWorktree(c)
	if c.meta.ID == a.activeChatID && strings.TrimSpace(c.meta.ProjectID) != "" && !a.chatIsRemote(c) {
		a.syncObservedWorkspace()
		st := &a.workspace.observed
		if st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig {
			return st.repo, st.worktree
		}
	}
	return repo, worktree
}

// dismissObservedWorkspace gives a manual workspace pick priority over the
// latest observed checkout until the agent produces a newer tool action.
func (a *App) dismissObservedWorkspace(c *chatState) bool {
	if c == nil || a.workspace.observed.chatID != c.meta.ID {
		return false
	}
	st := &a.workspace.observed
	if st.dismissed == nil {
		st.dismissed = map[string]string{}
	}
	if st.dismissed[c.meta.ID] == st.sig {
		return false
	}
	st.dismissed[c.meta.ID] = st.sig
	return true
}

// detectObservedWorkspace scans the chat's recent tool calls from newest to
// oldest and returns the checkout the newest file-writing (or shell) action
// names. A linked worktree wins over the main checkout when one tool names
// both. No path a tool names outside the project's repositories counts.
func (a *App) detectObservedWorkspace(c *chatState, p Project) (repo, worktree string, found bool) {
	projectRoot := filepath.Clean(p.Path)
	engineCwd := chatWorkspaceCwdFor(p, c.meta)
	if engineCwd == "" {
		engineCwd = projectRoot
	}
	seen := 0
	for i := len(c.items) - 1; i >= 0 && seen < 64; i-- {
		it := c.items[i]
		if it.Kind != ChatTool || it.Subagent {
			continue
		}
		writeTool := observedWriteTool(it.ToolName)
		shellTool := observedShellTool(it.ToolName)
		if !writeTool && !shellTool {
			continue
		}
		seen++
		candidates := observedToolCandidates(it.ToolInput)
		fallback := ""
		for _, raw := range candidates {
			r, wt, ok := observedCheckoutForToolPath(projectRoot, engineCwd, raw)
			if !ok {
				continue
			}
			if wt != "" {
				return r, wt, true
			}
			// A bare shell command word often resolves to the engine's
			// current checkout (the project root) without saying anything
			// about a worktree. Only file-writing tools move the display
			// back to the main checkout; a shell call switches only when
			// it names a linked worktree (cd, git worktree add, -C, ...).
			if writeTool && fallback == "" {
				fallback = r
			}
		}
		if fallback != "" {
			return fallback, "", true
		}
	}
	return "", "", false
}

func observedWriteTool(name string) bool {
	switch chatFileTool(name) {
	case "edit", "write", "patch":
		return true
	}
	switch strings.ToLower(strings.TrimPrefix(name, "functions.")) {
	case "str_replace_editor", "multi_edit", "filechange", "create_file", "write_file", "edit_file":
		return true
	}
	return false
}

func observedShellTool(name string) bool {
	switch strings.ToLower(strings.TrimPrefix(name, "functions.")) {
	case "bash", "shell", "exec", "run_command", "command", "terminal", "execute_command":
		return true
	}
	return false
}

// observedToolCandidates walks one tool input's JSON for path-like fields,
// patch file directives and shell command words. Inputs differ across
// Claude Code, Codex, pi and agy; reading the raw JSON keeps the detector
// independent of which engine's tool name carried it.
func observedToolCandidates(raw json.RawMessage) []string {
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
						for _, word := range observedShellWords(s) {
							add(word)
						}
						// Scripts inside `python -c "..."` or a heredoc are
						// one quoted shell word, so also scan the raw command
						// text for path-like runs.
						for _, token := range observedScriptPaths(s) {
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

// observedScriptPaths pulls path-like runs out of a command body, including
// paths inside Python/JS code passed to `python -c`, heredocs, or nested
// `bash -lc "..."` strings where shell word splitting leaves one blob.
func observedScriptPaths(cmd string) []string {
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

// observedShellWords splits a shell command into rough words, keeping
// quoted spans together so a worktree path with spaces resolves.
func observedShellWords(cmd string) []string {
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

func observedCheckoutForToolPath(projectRoot, engineCwd, raw string) (repo, worktree string, ok bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, "\"'`")
	if i := strings.IndexByte(raw, '='); i > 0 && strings.HasPrefix(raw, "-") {
		raw = raw[i+1:]
	}
	raw = strings.TrimSuffix(raw, ":")
	if raw == "" || raw == "." || raw == ".." || strings.HasPrefix(raw, "-") ||
		strings.ContainsAny(raw, "\x00\r\n\t*?[]") || strings.Contains(raw, "://") {
		return "", "", false
	}
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(engineCwd, filepath.FromSlash(p))
	}
	p = filepath.Clean(p)
	dir := p
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		dir = filepath.Dir(p)
	} else if err != nil {
		dir = filepath.Dir(p)
	}
	for {
		gitEntry := filepath.Join(dir, ".git")
		if info, err := os.Stat(gitEntry); err == nil {
			if info.IsDir() {
				if pathWithin(projectRoot, dir) {
					return dir, "", true
				}
				return "", "", false
			}
			if main, mainOK := linkedWorktreeMain(dir); mainOK {
				if pathWithin(projectRoot, main) || observedPathSame(projectRoot, main) {
					return filepath.Clean(main), dir, true
				}
			}
			return "", "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

// observedPathSame also matches a root and its symlink-resolved form, as
// macOS temp directories and user paths can disagree on /var vs /private.
func observedPathSame(root, path string) bool {
	if samePath(root, path) {
		return true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	return samePath(realRoot, realPath)
}
