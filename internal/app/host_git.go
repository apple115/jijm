package app

import (
	"context"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/host"
)

// remoteGitCaptureTimeout bounds the UI-thread lookup a server-side read
// needs. A wedged UI still answers the connection.
const remoteGitCaptureTimeout = 10 * time.Second

// localGitHost is the host a local target reads through. execOverride makes
// it the runner a test injects; a nil client means Git has nothing to read.
func (a *App) localGitHost() *host.LocalHost {
	exec := a.gitExec()
	if exec == nil {
		return nil
	}
	return host.NewLocalHost("local", hcGitRunner{exec: exec, timeout: gitExecTimeout}, nil, host.Caps{})
}

// GitHost is the same local implementation the host process registers on the
// wire. Its resolver posts a project lookup to the UI thread, so the server
// can call it from a connection goroutine.
func (a *App) GitHost() *host.LocalHost {
	return host.NewLocalHost("local", nil, a.resolveHostGitTarget, host.Caps{})
}

// resolveHostGitTarget resolves one server-side Git read. A target that
// already names a path needs no lookup; a project id is resolved on the UI
// thread, which owns the project list and the machine connection.
func (a *App) resolveHostGitTarget(_ context.Context, ref host.ProjectRef) (host.Target, error) {
	if strings.TrimSpace(ref.Cwd) != "" {
		return host.Target{
			On:     ref.Machine,
			Cwd:    ref.Cwd,
			Runner: hcGitRunner{exec: a.gitExec(), timeout: gitExecTimeout},
		}, nil
	}
	type resolved struct {
		target host.Target
		err    error
	}
	ch := make(chan resolved, 1)
	a.submit(func() {
		p, ok := a.projectByID(ref.ProjectID)
		if !ok {
			ch <- resolved{err: host.ErrUnknownProject}
			return
		}
		exec := a.projectExec()
		if exec == nil {
			ch <- resolved{err: host.ErrNotReady}
			return
		}
		// hc names this machine with an empty address; the project's display
		// host says "local" for it.
		ch <- resolved{target: host.Target{
			On:     pathPickerOn(p.Host()),
			Cwd:    p.Path,
			Runner: hcGitRunner{exec: exec, timeout: gitExecTimeout},
		}}
	})
	select {
	case r := <-ch:
		return r.target, r.err
	case <-time.After(remoteGitCaptureTimeout):
		return host.Target{}, host.ErrNotReady
	}
}

// remoteGitHost is the host one remote panel target reads through. Its
// capabilities are the ones that host announced in hello, read from the link
// so a reconnect with another build is reflected without a restart.
func (a *App) remoteGitHost(target remotePanelTarget) host.Host {
	return host.NewRemoteHost(target.host, target.link, target.link.Caps())
}

// gitReadSource is the one place a Git read chooses its host: a remote
// chat's machine, or this machine for a local target. Both answer the same
// interface, so the loader below has no local/remote branch.
func (a *App) gitReadSource(runID, on, cwd, repo string) (host.Git, host.ProjectRef, bool) {
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok {
			return nil, host.ProjectRef{}, false
		}
		return a.remoteGitHost(target).Git(), host.ProjectRef{
			ProjectID: target.projectID,
			Machine:   target.host,
			Cwd:       cwd,
		}, true
	}
	local := a.localGitHost()
	if local == nil {
		return nil, host.ProjectRef{}, false
	}
	return local.Git(), host.ProjectRef{
		ProjectID: gitProjectID(runID),
		RunID:     runID,
		Machine:   on,
		Cwd:       cwd,
	}, true
}

// gitProjectID names the project a target follows, empty for a bare run.
func gitProjectID(runID string) string {
	if id, ok := strings.CutPrefix(runID, "project:"); ok {
		return id
	}
	return ""
}

// gitTargetCurrent reports whether the panel still points at the target a
// request names. A remote reply is stale when its chat, project or link is
// gone, even if no newer load bumped the panel's seq yet.
func (a *App) gitTargetCurrent(runID string) bool {
	if !strings.HasPrefix(runID, "remote:") {
		return true
	}
	target, ok := a.remoteGitPanelTarget()
	return ok && target.link.State() == remoteChatOnline && remoteGitRunID(target) == runID
}

// gitCanWrite is the capability gate every write entry point asks. The local
// host writes; this version's remote host cannot, so a remote tab can never
// stage, commit, push or review into a repository on this machine.
func (a *App) gitCanWrite() bool {
	if !a.chatIsRemote(a.active()) {
		return true
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		return false
	}
	return a.remoteGitHost(target).Git().CanWrite()
}

// gitHostOnline reports that the active remote chat's link is live.
func (a *App) gitHostOnline() bool {
	if !a.chatIsRemote(a.active()) {
		return false
	}
	l := a.remoteChatLink()
	return l != nil && l.State() == remoteChatOnline
}

// remoteGitCaps is the active remote host's advertised capabilities, and
// whether its hello event has arrived.
func (a *App) remoteGitCaps() (host.Caps, bool) {
	if !a.chatIsRemote(a.active()) {
		return host.Caps{}, false
	}
	l := a.remoteChatLink()
	if l == nil {
		return host.Caps{}, false
	}
	return l.Caps(), l.HelloSeen()
}

// gitHostNeedsUpgrade reports the one upgrade prompt a remote panel shows
// when the host interface is older than this build requires.
func (a *App) gitHostNeedsUpgrade() bool {
	caps, seen := a.remoteGitCaps()
	return seen && a.gitHostOnline() && caps.Outdated()
}

// gitHostMissingDomain reports a same-version host that does not serve the
// Git domain, which disables this panel as a whole instead of probing every
// method.
func (a *App) gitHostMissingDomain() bool {
	caps, seen := a.remoteGitCaps()
	return seen && a.gitHostOnline() && !caps.Has(host.DomainGit)
}

// fetchGitHost reads the five sections in order through the host, so one
// command or RPC is in flight at a time. The first error wins and keeps git's
// stderr text; the other sections still load. Worktrees and Branches are best
// effort: a missing or unsupported read only hides its selector.
func fetchGitHost(ctx context.Context, g host.Git, ref host.ProjectRef, repo string, logLimit int) gitData {
	var data gitData
	if status, err := g.Status(ctx, ref, repo, logLimit); err != nil {
		data.Err = err.Error()
	} else {
		data.Status = gitStatusFromHost(status)
		data.Stat = gitDiffFromHost(status.Stat)
		for _, commit := range status.Log {
			data.Log.Commits = append(data.Log.Commits, git.Commit{
				Hash:    commit.Hash,
				Short:   commit.Short,
				Subject: commit.Subject,
				Author:  commit.Author,
				// The wire carries Unix milliseconds; the panel's commits are
				// Unix seconds.
				Time: commit.TimeMS / 1000,
			})
		}
		data.Err = status.Error
	}
	if worktrees, err := g.Worktrees(ctx, ref, repo); err == nil && worktrees.Error == "" {
		for _, w := range worktrees.Worktrees {
			data.Worktrees = append(data.Worktrees, git.Worktree{
				Path: w.Path, Head: w.Head, Branch: w.Branch, Detached: w.Detached,
				Bare: w.Bare, Locked: w.Locked, Prunable: w.Prunable, Main: w.Main,
			})
		}
	}
	if branches, err := g.Branches(ctx, ref, repo); err == nil && branches.Error == "" {
		for _, b := range branches.Branches {
			data.Branches = append(data.Branches, git.Branch{
				Name: b.Name, Current: b.Current, Upstream: b.Upstream,
			})
		}
	}
	return data
}

// gitStatusFromHost maps a host status result into the panel's status.
func gitStatusFromHost(res host.StatusResult) git.Status {
	status := git.Status{
		Branch:       res.Branch,
		Upstream:     res.Upstream,
		UpstreamGone: res.UpstreamGone,
		Detached:     res.Detached,
		NoCommits:    res.NoCommits,
		Ahead:        res.Ahead,
		Behind:       res.Behind,
		Changed:      res.Changed,
		Untracked:    res.Untracked,
		Truncated:    res.Truncated,
	}
	for _, entry := range res.Entries {
		status.Entries = append(status.Entries, git.Entry(entry))
	}
	return status
}

// gitDiffFromHost maps one host text block into the panel's diff.
func gitDiffFromHost(text host.Text) git.Diff {
	return git.Diff{Text: text.Text, Truncated: text.Truncated, Note: text.Note}
}

// gitFileDiffFromHost maps one host file diff into the panel's diff. The
// wire's error text is kept as the patch's failure, like git's stderr.
func gitFileDiffFromHost(res host.FileDiffResult, entry git.Entry, err error) (git.FileDiff, string) {
	if err != nil {
		return git.FileDiff{}, err.Error()
	}
	path := res.Path
	if path == "" {
		path = entry.Path
	}
	fd := git.FileDiff{
		Path:      path,
		Untracked: res.Untracked,
		Staged:    gitDiffFromHost(res.Staged),
		Work:      gitDiffFromHost(res.Work),
	}
	for _, u := range res.UntrackedEntries {
		fd.UntrackedEntries = append(fd.UntrackedEntries, git.UntrackedEntry{
			Path: u.Path,
			Dir:  u.Dir,
			Diff: gitDiffFromHost(u.Diff),
		})
	}
	return fd, res.Error
}

// gitCommitDiffFromHost maps one host commit patch into the panel's diff.
func gitCommitDiffFromHost(res host.DiffResult, err error) (git.Diff, string) {
	if err != nil {
		return git.Diff{}, err.Error()
	}
	return git.Diff{Text: res.Text, Truncated: res.Truncated, Note: res.Note}, res.Error
}
