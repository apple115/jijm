package app

import (
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/core"
	"jijm/internal/git"
	"jijm/internal/i18n"
)

// workspaceMenuPage is one lightweight page of the chat workspace picker.
type workspaceMenuPage uint8

const (
	workspacePageBranches workspaceMenuPage = iota
	workspacePageRepos
	workspacePageWorktrees
	workspacePageNewBranch
)

// workspaceMenuState is transient UI state for the composer workspace chip.
// The persisted target itself lives on the chat row (Chat.RepoPath and
// Chat.WorktreePath). UI thread only.
type workspaceMenuState struct {
	open      bool
	page      workspaceMenuPage
	newBranch string
	err       string
	observed  observedWorkspaceState
}

// gitReadsActive reports whether a Git read has a visible consumer: the
// inspector tools card, the composer's workspace picker, the chip of a
// remote chat whose host can push live updates, or a chat whose workspace
// is still being detected from its agent harness run.
func (a *App) gitReadsActive() bool {
	return a.git.open || a.workspace.open || a.remoteGitLiveSupported(a.active()) ||
		a.workspaceAutoBindPending() || a.projectlessHarnessActive() || a.observedWorkspaceActive()
}

// agentHarnessRun returns the run whose working directory is this chat's
// current agent harness: the selected run when it serves the chat, otherwise
// the chat's own labelled run when every run of the chat shares one host and
// working directory. Conflicting runs are ambiguous and report false.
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

// linkedWorktreeMain reads a linked worktree's .git pointer and returns the
// main checkout it names.
func linkedWorktreeMain(worktree string) (string, bool) {
	info, err := os.Stat(filepath.Join(worktree, ".git"))
	if err != nil || info.IsDir() {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(worktree, ".git"))
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(data))
	rest, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", false
	}
	gitDir := strings.TrimSpace(rest)
	if gitDir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktree, gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	if filepath.Base(filepath.Dir(gitDir)) != "worktrees" || filepath.Base(filepath.Dir(filepath.Dir(gitDir))) != ".git" {
		return "", false
	}
	main := filepath.Dir(filepath.Dir(filepath.Dir(gitDir)))
	if main == "" || samePath(main, worktree) {
		return "", false
	}
	return main, true
}

// localHarnessCheckout finds the checkout root containing runCwd on this
// machine by walking up to the nearest .git entry.
func localHarnessCheckout(root, runCwd string) (checkout string, linked bool, ok bool) {
	dir := filepath.Clean(runCwd)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			info, statErr := os.Stat(filepath.Join(dir, ".git"))
			return dir, statErr == nil && !info.IsDir(), true
		}
		if samePath(dir, root) {
			return "", false, false
		}
		parent := filepath.Dir(dir)
		if parent == dir || !pathWithin(root, parent) {
			return "", false, false
		}
		dir = parent
	}
}

// workspaceForHarnessCwd maps an agent harness working directory onto the
// deepest discovered checkout that contains it. A linked worktree resolves
// back to its main repository when the worktree list, the local .git
// pointer, or the checkout containing the run names the main checkout.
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
		if found, linked, foundOK := localHarnessCheckout(root, runCwd); foundOK {
			checkout = found
			if linked {
				if main, mainOK := linkedWorktreeMain(found); mainOK && pathWithin(root, main) {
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
		if main, mainOK := linkedWorktreeMain(match); mainOK && pathWithin(root, main) {
			return filepath.Clean(main), filepath.Clean(match), true
		}
	}
	return match, "", true
}

// workspaceAutoBindPending reports whether the active project chat has no
// bound workspace yet and its current agent harness works inside the project
// tree, so repository discovery should run to bind it automatically.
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

// projectlessHarnessActive reports whether an active projectless chat is
// following an agent harness run, so its chip and Git read have a target.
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

// syncWorkspaceAutoBind follows the current agent harness: an unbound
// project chat discovers repositories so it can bind the run's checkout
// automatically, while a projectless chat lets the chip and Git read follow
// the run's directory without persisting a project binding.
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

// chatWorkspaceRepoWorktree returns the cleaned repository and linked
// worktree stored on a chat. An empty worktree means the repository's main
// worktree. Bot chats do not bind a workspace.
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

// chatWorkspaceCwdFor is the working directory a chat uses inside project.
func chatWorkspaceCwdFor(project Project, meta Chat) string {
	return core.ChatWorkspaceCwd(&project, meta)
}

// chatWorkspaceDir returns the absolute directory for one chat's workspace on
// its project's host, or the project path when nothing valid is bound.
func chatWorkspaceDir(c *chatState, project Project) string {
	if c == nil {
		return project.Path
	}
	return chatWorkspaceCwdFor(project, c.meta)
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

// chatWorkspaceTargetID names the Git target a worktree selection belongs to.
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

// applyChatWorkspace points the App's live Git selection at the chat's saved
// workspace. Git reads for a local chat read the chat row directly as well;
// this keeps the inspector selectors and remote Git loader in step when the
// active chat changes.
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

// setActiveChatWorkspace saves the active chat's repository and linked
// worktree. A move to another directory opens a fresh engine session on the
// host while the chat's message history stays in the document.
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

// assignActiveChatWorkspace writes one workspace binding to the chat and
// updates every panel that follows it.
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

// bindActiveChatWorkspaceForDiscovery initializes a chat that has never bound
// a workspace to the Git default it already shows. It does not mark an
// untouched placeholder chat as used.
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

// restoreActiveChatWorkspace applies a saved chat workspace after local
// repository discovery. If the chat has never chosen one, the default Git
// target is saved to the chat; an explicit project-root choice stays valid
// even when the root itself is not a repository.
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
		// A bounded discovery is not proof the remembered repository left;
		// keep the saved target rather than replacing it with a sample.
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

// restoreRemoteActiveChatWorkspace is the remote-host half of
// restoreActiveChatWorkspace.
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

// projectRootIsRepo reports whether the project directory itself is a Git
// checkout, using discovered repositories, loaded worktrees or a local .git
// entry. It only chooses a label; targets come from the chat row.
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

// workspaceRepoDisplayName names a repository by its directory, or the
// project name when it is the project root itself.
func workspaceRepoDisplayName(p Project, repo string) string {
	if repo == "" || samePath(repo, p.Path) {
		return p.Name
	}
	return filepath.Base(filepath.Clean(repo))
}

// chatHoverWorkspaceLabel is the hover card's workspace line for a chat:
// the repository and worktree it is bound to, or empty when it has none.
// Bot chats are drawn from the bot's own card, so they have no workspace
// line here.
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

// chatWorkspaceCrumbs returns the chip's repository and worktree labels:
// worktree is empty for a main-worktree repository and "根目录" for an
// explicit project-root workspace.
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

// workspaceRepoPaths lists the repositories the picker offers for the active
// project, excluding linked worktrees (those belong to the worktree page).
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

// workspaceWorktrees lists the active repository's worktrees, always
// including the main checkout even before the host's list arrives.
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

// workspaceGitReady reports whether the picker already has the active
// workspace's branch and repository data, so opening it does not flash the
// card to a loading state after a recent read.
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
