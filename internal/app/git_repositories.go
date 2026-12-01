package app

import (
	"context"
	"os"
	"path/filepath"

	"jijm/internal/git"
	"jijm/internal/host"
)

const (
	gitDiscoverDirs    = host.DiscoverDirs
	gitDiscoverEntries = host.DiscoverEntries
	gitDiscoverDepth   = host.DiscoverDepth
)

type gitRepositories struct {
	base     gitRequest
	paths    []string
	selected string
	loading  bool
	limited  bool
	err      string
	seq      int
	cancel   context.CancelFunc
}

type gitDiscovery struct {
	paths   []string
	limited bool
	err     string
}

// discoverGitRepositories walks one project for repositories. The walk lives
// in the shared host implementation so a local panel, a remote host and a
// paired client all bound the same way.
func discoverGitRepositories(ctx context.Context, client execCaller, base gitRequest) gitDiscovery {
	paths, limited, errText := host.DiscoverGitRepositories(ctx,
		hcGitRunner{exec: client, timeout: gitExecTimeout}, base.on, base.cwd)
	return gitDiscovery{paths: paths, limited: limited, err: errText}
}

func sameGitBase(a, b gitRequest) bool { return a.runID == b.runID && a.on == b.on && a.cwd == b.cwd }

func (a *App) ensureGitRepositories(force bool) {
	base, ok := a.gitBaseTarget()
	if !ok {
		a.resetGitRepositories()
		return
	}
	r := &a.git.repositories
	if !force && sameGitBase(r.base, base) {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.seq++
	if !sameGitBase(r.base, base) {
		r.paths = nil
		r.selected = ""
		if r.base.runID != "" {
			a.clearGitSelection()
		}
	}
	r.base, r.err, r.limited = base, "", false
	client := a.hc
	if client == nil {
		r.loading = false
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	r.cancel, r.loading = cancel, true
	seq := r.seq
	hostGit := host.NewLocalHost("local", hcGitRunner{exec: client, timeout: gitExecTimeout}, nil, host.Caps{}).Git()
	ref := host.ProjectRef{
		ProjectID: gitProjectID(base.runID),
		RunID:     base.runID,
		Machine:   base.on,
		Cwd:       base.cwd,
	}
	go func() {
		defer cancel()
		res, err := hostGit.Repos(ctx, ref)
		result := gitDiscovery{paths: res.Paths, limited: res.Limited, err: res.Error}
		if err != nil {
			result = gitDiscovery{err: err.Error()}
		}
		a.submit(func() { a.applyGitRepositories(seq, base, result) })
	}()
}

func (a *App) applyGitRepositories(seq int, base gitRequest, result gitDiscovery) {
	r := &a.git.repositories
	current, ok := a.gitBaseTarget()
	if seq != r.seq || !ok || !sameGitBase(current, base) || (!a.git.open && !a.workbenchShell) {
		return
	}
	r.paths, r.limited, r.err, r.loading = result.paths, result.limited, result.err, false
	// A project may be a container of repositories rather than a checkout.
	if r.selected == "" && len(r.paths) > 0 {
		choice := r.paths[0]
		for _, path := range r.paths {
			if pathWithin(path, base.cwd) {
				choice = path
				break
			}
		}
		// Discovery can finish after a person has already chosen a worktree.
		// Establish its repository without undoing that newer choice.
		if a.git.worktreePath != "" {
			r.selected = choice
			return
		}
		a.selectGitRepository(choice)
	}
}

func (a *App) resetGitRepositories() {
	r := &a.git.repositories
	if r.cancel != nil {
		r.cancel()
	}
	*r = gitRepositories{seq: r.seq + 1}
}

func (a *App) gitRailRepositories() []string {
	r := &a.git.repositories
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok || !a.git.remote.online || !sameRemoteGitTarget(a.git.remote.target, target) ||
			r.base.runID != remoteGitRunID(target) || r.base.on != target.host {
			return nil
		}
	} else {
		base, ok := a.gitBaseTarget()
		if !ok || !sameGitBase(r.base, base) {
			return nil
		}
	}
	remote := a.chatIsRemote(a.active())
	filtered := make([]string, 0, len(r.paths))
	for _, p := range r.paths {
		if a.isLinkedWorktreePath(p, r.base.cwd, remote) {
			continue
		}
		filtered = append(filtered, p)
	}
	if len(filtered) <= 1 {
		return nil
	}
	return filtered
}

func (a *App) isLinkedWorktreePath(path, baseCwd string, remote bool) bool {
	if samePath(path, baseCwd) {
		return false
	}
	for _, w := range a.git.data.Worktrees {
		if w.Path != "" && samePath(w.Path, path) {
			return true
		}
	}
	if !remote {
		if info, err := os.Stat(filepath.Join(path, ".git")); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// gitRailWorktrees returns all linked worktrees belonging to the active
// repository, excluding the main repository checkout itself.
func (a *App) gitRailWorktrees() []git.Worktree {
	base, ok := a.gitBaseTarget()
	if !ok {
		return nil
	}
	mainPath := base.cwd
	if len(a.git.data.Worktrees) > 0 && a.git.data.Worktrees[0].Path != "" {
		mainPath = a.git.data.Worktrees[0].Path
	}
	var out []git.Worktree
	for _, w := range a.git.data.Worktrees {
		if w.Path == "" || samePath(w.Path, mainPath) || samePath(w.Path, base.cwd) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func (a *App) ensureRailGitRepositories() {
	if !a.workbenchShell {
		return
	}
	if !a.chatIsRemote(a.active()) {
		a.ensureGitRepositories(false)
		return
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		return
	}
	if !a.git.remote.known || !sameRemoteGitTarget(a.git.remote.target, target) {
		a.resetRemoteGitData()
		a.resetRemoteGitRepositories()
	}
	a.git.remote.target = target
	a.git.remote.known = true
	a.git.remote.online = target.link.State() == remoteChatOnline
	if !a.git.remote.online {
		if a.git.remote.reposLoaded || a.git.remote.reposBusy || len(a.git.repositories.paths) > 0 {
			a.resetRemoteGitRepositories()
		}
		a.git.remote.started = false
		a.git.remote.loaded = false
		return
	}
	if a.git.remote.reposLoaded {
		return
	}
	a.startRemoteGitReposLoad()
}

func (a *App) selectGitRepository(path string) {
	r := &a.git.repositories
	valid := false
	for _, candidate := range r.paths {
		if candidate == path {
			valid = true
			break
		}
	}
	if !valid || r.selected == path {
		return
	}
	r.selected = path
	a.git.worktreePath, a.git.worktreeID = "", ""
	a.clearGitSelection()
	if a.git.open {
		a.loadGit()
	}
}

func (a *App) refreshGitRepositories() { a.ensureGitRepositories(true); a.loadGit() }

// gitRepositoriesAreWorktrees reports whether discovery found exactly the
// worktrees the header already lists. The worktree selector then names every
// target once; the repository row would only repeat it.
func (a *App) gitRepositoriesAreWorktrees() bool {
	worktrees := a.git.data.Worktrees
	if len(worktrees) < 2 || len(a.git.repositories.paths) == 0 {
		return false
	}
	paths := make(map[string]bool, len(worktrees))
	for _, w := range worktrees {
		paths[filepath.Clean(w.Path)] = true
	}
	for _, path := range a.git.repositories.paths {
		if !paths[filepath.Clean(path)] {
			return false
		}
	}
	return true
}
