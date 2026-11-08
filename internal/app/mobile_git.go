package app

import (
	"context"
	"time"

	"jijm/internal/git"
	"jijm/internal/remote"
)

// The phone's Git reads are read-only and run off the UI thread. Each
// command gets the Git panel's timeout; the whole read is bounded so a
// wedged machine still answers the connection.
const (
	remoteGitExecTimeout    = 20 * time.Second
	remoteGitLoadTimeout    = 45 * time.Second
	remoteGitCaptureTimeout = 10 * time.Second
)

// remoteGitTarget resolves what a Git read needs: the machine.exec caller
// and the project's machine and path. The App's hc state is UI-thread only,
// so the lookup is posted there and waited for on the calling (server)
// goroutine.
func (a *App) remoteGitTarget(projectID string) (execCaller, string, string, error) {
	type target struct {
		exec execCaller
		on   string
		cwd  string
		err  error
	}
	ch := make(chan target, 1)
	a.submit(func() {
		p, ok := a.projectByID(projectID)
		if !ok {
			ch <- target{err: remote.ErrUnknownProject}
			return
		}
		exec := a.projectExec()
		if exec == nil {
			ch <- target{err: remote.ErrNotReady}
			return
		}
		// hc names this machine with an empty address; the project's
		// display host says "local" for it.
		ch <- target{exec: exec, on: pathPickerOn(p.Host()), cwd: p.Path}
	})
	select {
	case t := <-ch:
		return t.exec, t.on, t.cwd, t.err
	case <-time.After(remoteGitCaptureTimeout):
		return nil, "", "", remote.ErrNotReady
	}
}

// GitStatus reads one project's working-tree state: status, the diffstat
// and the newest 20 commits. The first command error's text goes to Error
// while the other sections still fill, mirroring the Git panel.
func (a *App) GitStatus(projectID string) (remote.GitStatusResult, error) {
	exec, on, cwd, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitStatusResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	repo := git.New(hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}, on, cwd)

	result := remote.GitStatusResult{
		ProjectID: projectID,
		Entries:   []remote.GitEntry{},
		Log:       []remote.GitCommitSummary{},
	}
	var first error
	if status, statusErr := repo.Status(ctx); statusErr != nil {
		first = statusErr
	} else {
		result.Branch = status.Branch
		result.Upstream = status.Upstream
		result.UpstreamGone = status.UpstreamGone
		result.Detached = status.Detached
		result.NoCommits = status.NoCommits
		result.Ahead = status.Ahead
		result.Behind = status.Behind
		result.Changed = status.Changed
		result.Untracked = status.Untracked
		result.Truncated = status.Truncated
		for _, entry := range status.Entries {
			result.Entries = append(result.Entries, remote.GitEntry{
				X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
			})
		}
	}
	if stat, statErr := repo.DiffStat(ctx); statErr != nil {
		if first == nil {
			first = statErr
		}
	} else {
		result.Stat = remote.GitText{Text: stat.Text, Truncated: stat.Truncated, Note: stat.Note}
	}
	if log, logErr := repo.Log(ctx, gitLogLimit); logErr != nil {
		if first == nil {
			first = logErr
		}
	} else {
		for _, commit := range log.Commits {
			result.Log = append(result.Log, remote.GitCommitSummary{
				Hash:    commit.Hash,
				Short:   commit.Short,
				Subject: commit.Subject,
				Author:  commit.Author,
				TimeMS:  commit.Time * 1000,
			})
		}
	}
	if first != nil {
		result.Error = first.Error()
	}
	return result, nil
}

// GitDiff reads one status entry's patch, split into its staged and
// working-tree parts like the Git panel.
func (a *App) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	exec, on, cwd, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitFileDiffResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	repo := git.New(hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}, on, cwd)

	fd, diffErr := repo.FileDiff(ctx, git.Entry{
		X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
	})
	result := remote.GitFileDiffResult{
		Path:      fd.Path,
		Untracked: fd.Untracked,
		Staged:    remote.GitText{Text: fd.Staged.Text, Truncated: fd.Staged.Truncated, Note: fd.Staged.Note},
		Work:      remote.GitText{Text: fd.Work.Text, Truncated: fd.Work.Truncated, Note: fd.Work.Note},
	}
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}
