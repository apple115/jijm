package hostcore

import (
	"path/filepath"
	"strings"

	"jijm/internal/core"
	"jijm/internal/fileutil"
)

// The observed checkout is the working tree this chat's agent most
// recently wrote in: a linked worktree it created or moved into, or the
// main checkout. The host owns the files, so the host decides it -- from
// the tool calls streaming through its own session and from the file
// changes its workspace monitor attributes to the chat -- and projects it
// on every ChatSnapshot. Clients render it identically whether this host
// is the embedded local one or a remote jijm-host; the chat's saved
// workspace still decides the engine's cwd.

// noteObserved records a checkout the agent verifiably wrote in. It is a
// no-op when the value does not change, so every call site (tool scan,
// monitor attribution) may report freely.
func noteObserved(c *runtimeSession, repo, worktree string) {
	if c == nil || repo == "" {
		return
	}
	repo, worktree = filepath.Clean(repo), filepath.Clean(worktree)
	if worktree == "." {
		worktree = ""
	}
	if c.observedRepo == repo && c.observedWorktree == worktree {
		return
	}
	c.observedRepo, c.observedWorktree = repo, worktree
	c.observedRev++
}

// observedProjectRoot returns the host-side project path for a chat whose
// project lives on this host, or "" when the chat has no such project.
func (r *ChatRuntime) observedProjectRoot(meta core.Chat) string {
	if r == nil || r.cfg.Docs == nil || strings.TrimSpace(meta.ProjectID) == "" {
		return ""
	}
	for _, p := range r.cfg.Docs.ProjectList() {
		if p.ID == meta.ProjectID && runtimeProjectLocal(p, r.cfg.Docs.DeviceID()) {
			return strings.TrimSpace(p.Path)
		}
	}
	return ""
}

// noteObservedPath resolves one absolute path the monitor attributed to
// the chat into its checkout and records it.
func (r *ChatRuntime) noteObservedPath(c *runtimeSession, root, abs string) {
	if c == nil {
		return
	}
	projectRoot := r.observedProjectRoot(c.meta)
	if projectRoot == "" {
		projectRoot = root
	}
	if repo, worktree, ok := fileutil.ObservedCheckout(projectRoot, root, abs); ok {
		noteObserved(c, repo, worktree)
	}
}

// scanObservedCheckout re-derives the observed checkout from the chat's
// recent tool calls, newest first. It runs at snapshot time keyed by the
// session revision, so a host restart (which loses the in-memory value)
// rebuilds it from the persisted items instead of needing persistence.
// A scan that finds nothing leaves the monitor-attributed value alone.
func (r *ChatRuntime) scanObservedCheckout(c *runtimeSession, items []core.ChatItem) {
	if c == nil || c.observedScanRev == c.rev {
		return
	}
	c.observedScanRev = c.rev
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return
	}
	projectRoot := r.observedProjectRoot(c.meta)
	if projectRoot == "" {
		return
	}
	engineCwd := filepath.Clean(projectRoot)
	if cwd, ok := r.localTurnCwd(c.meta); ok && cwd != "" {
		engineCwd = cwd
	}
	if repo, worktree, found := detectObservedCheckout(items, projectRoot, engineCwd); found {
		noteObserved(c, repo, worktree)
	}
}

// detectObservedCheckout scans tool calls from newest to oldest and
// returns the checkout the newest file-writing (or shell) action names.
// A linked worktree wins over the main checkout when one tool names
// both. No path a tool names outside the project's repositories counts.
func detectObservedCheckout(items []core.ChatItem, projectRoot, engineCwd string) (repo, worktree string, found bool) {
	projectRoot = filepath.Clean(projectRoot)
	if engineCwd == "" {
		engineCwd = projectRoot
	}
	seen := 0
	for i := len(items) - 1; i >= 0 && seen < 64; i-- {
		it := items[i]
		if it.Kind != core.ChatTool || it.Subagent {
			continue
		}
		writeTool := observedWrite(it.ToolName)
		if !writeTool && !core.IsShellTool(it.ToolName) {
			continue
		}
		seen++
		fallback := ""
		for _, raw := range core.ToolPathCandidates(it.ToolInput) {
			r, wt, ok := fileutil.ObservedCheckout(projectRoot, engineCwd, raw)
			if !ok {
				continue
			}
			if wt != "" {
				return r, wt, true
			}
			// A bare shell command word often resolves to the engine's
			// current checkout without naming a worktree. Only
			// file-writing tools move the display back to the main
			// checkout; a shell call switches only when it names a
			// linked worktree (cd, git worktree add, -C, ...).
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

func observedWrite(name string) bool {
	switch core.ClassifyFileTool(name) {
	case "edit", "write", "patch":
		return true
	}
	return false
}
