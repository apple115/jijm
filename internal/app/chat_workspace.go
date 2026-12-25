package app

import (
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/git"
	"jijm/internal/i18n"
)

type workspaceMenuPage uint8

const (
	workspacePageBranches workspaceMenuPage = iota
	workspacePageRepos
	workspacePageWorktrees
	workspacePageNewBranch
)

type workspaceMenuState struct {
	open      bool
	page      workspaceMenuPage
	newBranch string
	err       string
	observed  observedWorkspaceState
}

func (a *App) gitReadsActive() bool {
	return a.git.open || a.workspace.open || a.remoteGitLiveSupported(a.active()) ||
		a.workspaceAutoBindPending() || a.projectlessHarnessActive() || a.observedWorkspaceActive()
}

func (a *App) agentHarnessRun(c *chatState) (Run, bool) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return Run{}, false
	}
	if r, ok := a.selected(); ok && strings.TrimSpace(r.Cwd) != "" && a.runMatchesActiveChat(r) {
		return r, true
	}
	var found Run
	have := false
	for _, r := range a.runs {
		if r.ChatID != c.meta.ID || strings.TrimSpace(r.Cwd) == "" {
			continue
		}
		if have && (found.Host != r.Host || !samePath(found.Cwd, r.Cwd)) {
			return Run{}, false
		}
		found, have = r, true
	}
	return found, have
}

func (a *App) workspaceForHarnessCwd(root, on, runCwd string, paths []string) (repo, worktree string, ok bool) {
	root = strings.TrimSpace(root)
	runCwd = strings.TrimSpace(runCwd)
	if root == "" || runCwd == "" || !filepath.IsAbs(runCwd) {
		return "", "", false
	}
	runCwd = filepath.Clean(runCwd)
	if !pathWithin(root, runCwd) {
		return "", "", false
	}
	local := strings.TrimSpace(on) == "" || strings.TrimSpace(on) == "local"
	checkout := ""
	if local {
		if found, linked, foundOK := fileutil.LocalCheckout(root, runCwd); foundOK {
			checkout = found
			if linked {
				if main, mainOK := fileutil.LinkedWorktreeMain(found); mainOK && pathWithin(root, main) {
					return filepath.Clean(main), filepath.Clean(found), true
				}
				return filepath.Clean(found), "", true
			}
		}
	}
	match := checkout
	if match == "" {
		for _, path := range paths {
			path = strings.TrimSpace(path)
			if path == "" || !filepath.IsAbs(path) || !pathWithin(path, runCwd) {
				continue
			}
			path = filepath.Clean(path)
			if match == "" || len(path) > len(match) {
				match = path
			}
		}
	}
	if match == "" {
		return "", "", false
	}
	if len(a.git.data.Worktrees) > 0 {
		main := ""
		for _, w := range a.git.data.Worktrees {
			if w.Main && strings.TrimSpace(w.Path) != "" {
				main = filepath.Clean(w.Path)
				break
			}
		}
		for _, w := range a.git.data.Worktrees {
			if strings.TrimSpace(w.Path) == "" || !samePath(w.Path, match) {
				continue
			}
			if w.Main || main == "" || samePath(main, match) {
				return match, "", true
			}
			return main, match, true
		}
	}
	if local {
		if main, mainOK := fileutil.LinkedWorktreeMain(match); mainOK && pathWithin(root, main) {
			return filepath.Clean(main), filepath.Clean(match), true
		}
	}
	return match, "", true
}

func (a *App) workspaceAutoBindPending() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || a.chatIsRemote(c) {
		return false
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok || strings.TrimSpace(p.Path) == "" {
		return false
	}
	if repo, worktree := chatWorkspaceRepoWorktree(c); repo != "" || worktree != "" {
		return false
	}
	run, ok := a.agentHarnessRun(c)
	if !ok || run.Host != p.Machine {
		return false
	}
	return pathWithin(p.Path, strings.TrimSpace(run.Cwd))
}

func (a *App) projectlessHarnessActive() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || a.chatIsRemote(c) {
		return false
	}
	if strings.TrimSpace(c.meta.ProjectID) != "" {
		return false
	}
	_, ok := a.agentHarnessRun(c)
	return ok
}

func (a *App) syncWorkspaceAutoBind() {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || a.chatIsRemote(c) {
		return
	}
	a.syncObservedWorkspace()
	if a.observedWorkspaceActive() {
		if target, ok := a.gitTarget(); ok &&
			(a.git.req.runID != target.runID || a.git.req.on != target.on ||
				!samePath(a.git.req.cwd, target.cwd)) {
			a.loadGit()
		}
		return
	}
	run, ok := a.agentHarnessRun(c)
	if !ok || strings.TrimSpace(run.Cwd) == "" {
		return
	}
	if _, hasProject := a.projectByID(c.meta.ProjectID); hasProject {
		if a.workspaceAutoBindPending() {
			a.ensureGitRepositories(false)
		}
		return
	}
	if strings.TrimSpace(c.meta.ProjectID) != "" {
		return
	}
	target := gitRequest{runID: run.ID, on: run.Host, cwd: filepath.Clean(run.Cwd)}
	if a.git.req.runID == target.runID && a.git.req.on == target.on &&
		samePathOrBothEmpty(a.git.req.cwd, target.cwd) && a.git.req.runID != "" {
		return
	}
	a.loadGit()
}

func chatWorkspaceRepoWorktree(c *chatState) (repo, worktree string) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return "", ""
	}
	repo = strings.TrimSpace(c.meta.RepoPath)
	worktree = strings.TrimSpace(c.meta.WorktreePath)
	if repo != "" {
		repo = filepath.Clean(repo)
	}
	if worktree != "" {
		worktree = filepath.Clean(worktree)
	}
	if worktree != "" && repo != "" && samePath(worktree, repo) {
		worktree = ""
	}
	return repo, worktree
}

func chatWorkspaceCwdFor(project Project, meta Chat) string {
	return core.ChatWorkspaceCwd(&project, meta)
}

func (a *App) chatWorkspaceDir(c *chatState, project Project) string {
	if c == nil {
		return project.Path
	}
	repo, worktree := a.chatEffectiveWorkspace(c)
	return chatWorkspaceDirFor(project, c.meta, repo, worktree, a.observedWorkspaceActive())
}

func chatWorkspaceDirFor(project Project, meta Chat, repo, worktree string, observedActive bool) string {
	if repo != "" {
		cwd := repo
		if worktree != "" {
			cwd = worktree
		}
		if pathWithin(project.Path, cwd) || observedActive {
			return filepath.Clean(cwd)
		}
	}
	return chatWorkspaceCwdFor(project, meta)
}

func containsSamePath(paths []string, target string) bool {
	if target == "" {
		return false
	}
	for _, path := range paths {
		if samePath(path, target) {
			return true
		}
	}
	return false
}

func samePathOrBothEmpty(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return a == "" && b == ""
	}
	return samePath(a, b)
}

func defaultGitRepositoryChoice(paths []string, baseCwd string) string {
	if len(paths) == 0 {
		return ""
	}
	choice := paths[0]
	for _, path := range paths {
		if pathWithin(path, baseCwd) {
			choice = path
			break
		}
	}
	return choice
}

func (a *App) chatWorkspaceTargetID() string {
	if a.chatIsRemote(a.active()) {
		if target, ok := a.remoteGitPanelTarget(); ok {
			return remoteGitRunID(target)
		}
		return ""
	}
	if base, ok := a.gitBaseTarget(); ok {
		return gitTargetID(base)
	}
	return ""
}

func (a *App) applyChatWorkspace(c *chatState) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return
	}
	repo, worktree := chatWorkspaceRepoWorktree(c)
	if repo == "" {
		a.git.repositories.selected = ""
		a.git.worktreePath, a.git.worktreeID = "", ""
		return
	}
	a.git.repositories.selected = repo
	a.git.worktreePath = worktree
	if worktree != "" {
		a.git.worktreeID = a.chatWorkspaceTargetID()
	} else {
		a.git.worktreeID = ""
	}
}

func (a *App) setActiveChatWorkspace(repo, worktree string) bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return false
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok || strings.TrimSpace(p.Path) == "" {
		return false
	}
	repo = strings.TrimSpace(repo)
	worktree = strings.TrimSpace(worktree)
	if repo == "" {
		return false
	}
	repo = filepath.Clean(repo)
	if !pathWithin(p.Path, repo) {
		return false
	}
	if worktree != "" {
		worktree = filepath.Clean(worktree)
		if !pathWithin(p.Path, worktree) {
			return false
		}
		if samePath(worktree, repo) {
			worktree = ""
		}
	}
	a.dismissObservedWorkspace(c)
	oldRepo, oldWT := chatWorkspaceRepoWorktree(c)
	if samePathOrBothEmpty(oldRepo, repo) && samePathOrBothEmpty(oldWT, worktree) {
		a.syncWorkspaceAutoBind()
		a.publishUI()
		return false
	}
	return a.assignActiveChatWorkspace(c, p, repo, worktree)
}

func (a *App) assignActiveChatWorkspace(c *chatState, p Project, repo, worktree string) bool {
	if c == nil {
		return false
	}
	oldCwd := chatWorkspaceCwdFor(p, c.meta)
	c.meta.RepoPath, c.meta.WorktreePath = repo, worktree
	newCwd := chatWorkspaceCwdFor(p, c.meta)
	if oldCwd != newCwd {
		c.meta.SessionID = ""
	}
	c.noteUsed()
	a.workspace.err = ""
	a.applyChatWorkspace(c)
	a.saveChats()
	if a.git.open {
		a.loadGit()
		a.syncHostPanelsForActive()
	}
	a.publishUI()
	return true
}

func (a *App) bindActiveChatWorkspaceForDiscovery(c *chatState, p Project, repo, worktree string) bool {
	if c == nil || repo == "" || ChatRoleOf(c.meta) == ChatRoleBot {
		return false
	}
	if strings.TrimSpace(c.meta.RepoPath) != "" || strings.TrimSpace(c.meta.WorktreePath) != "" {
		return false
	}
	oldCwd := chatWorkspaceCwdFor(p, c.meta)
	c.meta.RepoPath, c.meta.WorktreePath = repo, worktree
	newCwd := chatWorkspaceCwdFor(p, c.meta)
	if oldCwd != newCwd {
		c.meta.SessionID = ""
	}
	a.saveChats()
	return true
}

func (a *App) restoreActiveChatWorkspace(base gitRequest, paths []string, limited bool) (restored, bound bool) {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return false, false
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok || !strings.HasPrefix(base.runID, "project:") || base.cwd == "" {
		return false, false
	}
	if base.runID != "project:"+p.ID || !samePath(base.cwd, p.Path) {
		return false, false
	}
	r := &a.git.repositories
	repo, worktree := chatWorkspaceRepoWorktree(c)
	valid := repo != "" && (samePath(repo, base.cwd) || containsSamePath(paths, repo))
	if valid {
		r.selected = repo
		a.git.worktreePath = worktree
		if worktree != "" {
			a.git.worktreeID = gitTargetID(base)
		} else {
			a.git.worktreeID = ""
		}
		return true, false
	}
	if len(paths) == 0 {
		return false, false
	}
	choice := defaultGitRepositoryChoice(paths, base.cwd)
	if choice == "" {
		return false, false
	}
	r.selected = choice
	a.git.worktreePath, a.git.worktreeID = "", ""
	if repo != "" && limited {

		return false, false
	}
	if run, hasRun := a.agentHarnessRun(c); hasRun && run.Host == base.on {
		if autoRepo, autoWorktree, ok := a.workspaceForHarnessCwd(base.cwd, base.on, run.Cwd, paths); ok {
			r.selected = autoRepo
			a.git.worktreePath = autoWorktree
			if autoWorktree != "" {
				a.git.worktreeID = gitTargetID(base)
			} else {
				a.git.worktreeID = ""
			}
			bound = a.bindActiveChatWorkspaceForDiscovery(c, p, autoRepo, autoWorktree)
			return false, bound
		}
	}
	if repo == "" || !limited {
		bound = a.bindActiveChatWorkspaceForDiscovery(c, p, choice, "")
	}
	return false, bound
}

func remoteDefaultGitChoice(root string, paths []string) string {
	if root != "" && containsSamePath(paths, root) {
		return root
	}
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func (a *App) restoreRemoteActiveChatWorkspace(target remotePanelTarget, root string, paths []string, limited bool) (restored, bound bool) {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return false, false
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok {
		return false, false
	}
	r := &a.git.repositories
	repo, worktree := chatWorkspaceRepoWorktree(c)
	valid := repo != "" && (samePath(repo, root) || containsSamePath(paths, repo))
	if valid {
		r.selected = repo
		a.git.worktreePath = worktree
		if worktree != "" {
			a.git.worktreeID = remoteGitRunID(target)
		} else {
			a.git.worktreeID = ""
		}
		return true, false
	}
	if repo != "" && limited {
		return false, false
	}
	choice := remoteDefaultGitChoice(root, paths)
	if choice == "" {
		choice = root
	}
	if choice == "" {
		return false, false
	}
	r.selected = choice
	a.git.worktreePath, a.git.worktreeID = "", ""
	if run, hasRun := a.agentHarnessRun(c); hasRun && (run.Host == target.host || target.host == "") {
		if autoRepo, autoWorktree, ok := a.workspaceForHarnessCwd(root, target.host, run.Cwd, paths); ok {
			r.selected = autoRepo
			a.git.worktreePath = autoWorktree
			if autoWorktree != "" {
				a.git.worktreeID = remoteGitRunID(target)
			} else {
				a.git.worktreeID = ""
			}
			bound = a.bindActiveChatWorkspaceForDiscovery(c, p, autoRepo, autoWorktree)
			return false, bound
		}
	}
	bound = a.bindActiveChatWorkspaceForDiscovery(c, p, choice, "")
	return false, bound
}

func (a *App) projectRootIsRepo(p Project) bool {
	root := strings.TrimSpace(p.Path)
	if root == "" {
		return false
	}
	for _, path := range a.git.repositories.paths {
		if samePath(path, root) {
			return true
		}
	}
	for _, w := range a.git.data.Worktrees {
		if samePath(w.Path, root) {
			return true
		}
	}
	if !a.projectOnRemoteHost(p) && (p.Machine == "" || p.Machine == "local") {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			return true
		}
	}
	return false
}

func workspaceRepoDisplayName(p Project, repo string) string {
	if repo == "" || samePath(repo, p.Path) {
		return p.Name
	}
	return filepath.Base(filepath.Clean(repo))
}

func (a *App) chatHoverWorkspaceLabel(c *chatState) string {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return ""
	}
	p, ok := a.projectByID(c.meta.ProjectID)
	if !ok || strings.TrimSpace(p.Path) == "" {
		if run, hasRun := a.agentHarnessRun(c); hasRun && strings.TrimSpace(run.Cwd) != "" {
			return filepath.Base(filepath.Clean(run.Cwd))
		}
		return ""
	}
	repo, worktree := a.chatEffectiveWorkspace(c)
	if repo == "" {
		if run, hasRun := a.agentHarnessRun(c); hasRun && strings.TrimSpace(run.Cwd) != "" {
			return filepath.Base(filepath.Clean(run.Cwd))
		}
		return ""
	}
	repoName := workspaceRepoDisplayName(p, repo)
	if samePath(repo, p.Path) && !a.projectRootIsRepo(p) {
		return repoName + " · " + i18n.T("root", "根目录")
	}
	if worktree != "" {
		return repoName + " · " + filepath.Base(worktree)
	}
	return repoName + " · " + i18n.T("main worktree", "主工作树")
}

func (a *App) chatWorkspaceCrumbs() (repoLabel, worktreeLabel string) {
	c := a.active()
	p, ok := a.selectedProject()
	if c != nil && ChatRoleOf(c.meta) == ChatRoleBot {
		if ok {
			return p.Name, ""
		}
		return "", ""
	}
	if c != nil && strings.TrimSpace(c.meta.ProjectID) == "" {
		repo, worktree := chatWorkspaceRepoWorktree(c)
		if repo != "" {
			label := filepath.Base(filepath.Clean(repo))
			if worktree != "" {
				return label, filepath.Base(filepath.Clean(worktree))
			}
			return label, ""
		}
		if run, hasRun := a.agentHarnessRun(c); hasRun && strings.TrimSpace(run.Cwd) != "" {
			return filepath.Base(filepath.Clean(run.Cwd)), ""
		}
		return "", ""
	}
	if !ok {
		return "", ""
	}
	if c == nil {
		return p.Name, ""
	}
	repo, worktree := a.chatEffectiveWorkspace(c)
	if repo == "" {
		if a.projectRootIsRepo(p) {
			return p.Name, ""
		}
		return p.Name, i18n.T("root", "根目录")
	}
	repoLabel = workspaceRepoDisplayName(p, repo)
	if samePath(repo, p.Path) {
		if worktree != "" {
			return repoLabel, filepath.Base(worktree)
		}
		if !a.projectRootIsRepo(p) {
			return repoLabel, i18n.T("root", "根目录")
		}
		return repoLabel, ""
	}
	if worktree != "" {
		return repoLabel, filepath.Base(worktree)
	}
	return repoLabel, ""
}

func (a *App) workspaceRepoPaths() []string {
	r := &a.git.repositories
	remote := a.chatIsRemote(a.active())
	if remote {
		target, ok := a.remoteGitPanelTarget()
		if !ok || r.base.runID != remoteGitRunID(target) || r.base.on != target.host {
			return nil
		}
	} else {
		base, ok := a.gitBaseTarget()
		if !ok || !sameGitBase(r.base, base) {
			return nil
		}
	}
	out := make([]string, 0, len(r.paths))
	for _, path := range r.paths {
		if a.isLinkedWorktreePath(path, r.base.cwd, remote) {
			continue
		}
		out = append(out, path)
	}
	return out
}

func (a *App) workspaceWorktrees() []git.Worktree {
	repo, worktree := a.chatEffectiveWorkspace(a.active())
	if repo == "" {
		return nil
	}
	if len(a.git.data.Worktrees) > 0 {
		out := append([]git.Worktree(nil), a.git.data.Worktrees...)
		if out[0].Path == "" {
			out[0].Path = repo
		}
		return out
	}
	branch := ""
	currentCwd := repo
	if worktree != "" {
		currentCwd = worktree
	}
	if samePath(a.git.req.cwd, currentCwd) || samePath(a.git.req.cwd, repo) {
		branch = a.gitBranchName()
	}
	return []git.Worktree{{Path: repo, Branch: branch, Main: true}}
}

func (a *App) workspaceGitReady() bool {
	if a.git.loading {
		return false
	}
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok || !a.git.remote.online || !sameRemoteGitTarget(a.git.remote.target, target) {
			return false
		}
		return len(a.git.data.Branches) > 0 || a.git.data.Status.Branch != ""
	}
	target, ok := a.gitTarget()
	if !ok || a.git.req.runID != target.runID || a.git.req.on != target.on || !samePathOrBothEmpty(a.git.req.cwd, target.cwd) {
		return false
	}
	return len(a.git.data.Branches) > 0 || a.git.data.Status.Branch != ""
}
