package hostcore

import (
	"path/filepath"
	"strings"

	"jijm/internal/core"
	"jijm/internal/fileutil"
)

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
