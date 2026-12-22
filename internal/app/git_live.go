package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"jijm/internal/git"

	"jijm/internal/gitwatch"
	"jijm/internal/i18n"
	"jijm/internal/platform"
)

// The UI owns this state. Only the selected local checkout has a stream,
// including when the Git panel is closed. Its identity fences late replies.
type liveGitState struct {
	cwd                string
	cancel             context.CancelFunc
	status             git.Status
	stat               git.Diff
	lastEvent, updated time.Time
	elapsed            time.Duration
	warning, detail    string
	detailsSeq         int
}

// Local desktop chats also use the host protocol. Check ownership separately
// from the transport before touching a project path on this machine.
func (a *App) liveGitTarget() (string, bool) {
	c := a.active()
	// Every chat runs on a host (the embedded local one included) and
	// the host watch + host Git reads are the one live path. The local
	// stream below is only the fallback for a chat whose host has no
	// link yet or predates git.watch.
	if a.remoteGitLiveSupported(c) {
		return "", false
	}
	if !a.isLocalHostID(a.chatHostID(c)) {
		return "", true
	}
	p, ok := a.selectedProject()
	if !ok {
		return "", false
	}
	if !a.isLocalHostID(a.chatHostID(c)) || !a.isLocalHostID(p.HostID) || (p.Machine != "" && p.Machine != "local") {
		return "", true
	}
	if c != nil && c.meta.ProjectID != "" && c.meta.ProjectID != p.ID {
		return "", false
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return "", true
	}
	target, ok := a.gitTarget()
	if ok {
		return target.cwd, false
	}
	return "", false
}

func (a *App) syncLiveGit() {
	if a.runCtx == nil || a.stopping {
		return
	}
	a.syncRemoteLiveGit()
	cwd, _ := a.liveGitTarget()
	if old := a.liveGit; old != nil {
		if old.cwd == cwd {
			return
		}
		old.cancel()
		a.liveGit = nil
	}
	if !filepath.IsAbs(cwd) {
		return
	}
	ctx, cancel := context.WithCancel(a.runCtx)
	live := &liveGitState{cwd: cwd, cancel: cancel}
	a.liveGit = live
	go runGitStream(ctx, cwd, func(result liveGitResult) {
		a.submit(func() {
			if a.liveGit != live || ctx.Err() != nil {
				return
			}
			if !result.event.IsZero() {
				live.lastEvent = result.event
			}
			live.warning, live.detail = result.warning, result.detail
			if result.err != nil {
				live.detail = result.err.Error()
			} else {
				live.status, live.stat = result.status, result.stat
				live.updated, live.elapsed = result.updated, result.elapsed
			}
			a.applyLiveGit(result.refs, false, result.changedPath)
			a.publishUI()
		})
	})
}

func (a *App) restartLiveGit() {
	if a.liveGit != nil {
		a.liveGit.cancel()
		a.liveGit = nil
	}
	a.publishUI()
}

func (l *liveGitState) tooltip() string {
	var lines []string
	if l.detail != "" {
		lines = append(lines, l.detail)
	}
	if !l.lastEvent.IsZero() {
		lines = append(lines, i18n.T("Last event ", "最后事件 ")+l.lastEvent.Format("15:04:05"))
	}
	if !l.updated.IsZero() {
		lines = append(lines, fmt.Sprintf("%s%s · %d ms", i18n.T("Last update ", "最后更新 "), l.updated.Format("15:04:05"), l.elapsed.Milliseconds()))
	}
	return strings.Join(lines, "\n")
}

type liveGitResult struct {
	status          git.Status
	stat            git.Diff
	event, updated  time.Time
	elapsed         time.Duration
	refs            bool
	changedPath     string
	err             error
	warning, detail string
}

func (a *App) liveGitPanel() bool {
	l := a.liveGit
	return l != nil && a.gitReadsActive() && samePath(a.git.req.cwd, l.cwd) && a.gitTargetCurrent(a.git.req.runID)
}

func (a *App) applyLiveGit(refs, opening bool, changedPath string) {
	if !a.liveGitPanel() {
		return
	}
	l := a.liveGit
	if l.updated.IsZero() && l.warning == "" {
		if opening {
			a.git.data = gitData{}
		}
		return
	}
	data := a.git.data
	if opening {
		data = gitData{}
	}
	data.Status, data.Stat, data.Err = l.status, l.stat, l.detail
	// A save outside the selected file must not blank and reload its patch.
	unchanged := changedPath != "" && a.git.selectedPath != "" && !a.git.allChanges && a.git.selectedPath != changedPath
	if unchanged {
		before, ok := a.selectedGitEntry()
		unchanged = ok && slices.Contains(l.status.Entries, before)
	}
	if unchanged || l.updated.IsZero() || a.git.historyTab || a.chatGitTreeShown() || !opening && a.git.selectedCommit.Hash != "" {
		a.git.data = data
		a.git.loading = false
		if a.chatIsRemote(a.active()) {
			a.git.remote.loaded = true
		}
	} else {
		a.applyGitResult(a.git.seq, data)
	}
	if (refs || opening) && !l.updated.IsZero() {
		a.loadLiveGitDetails()
	}
}

// Metadata is needed only by the visible workbench selectors or history.
// It never blocks the live summary or requests another status snapshot.
func (a *App) loadLiveGitDetails() {
	l := a.liveGit
	history := a.git.historyTab
	tree := a.chatGitTreeShown()
	logShown := history || tree
	selectors := a.gitToolsShown() || a.workspace.open || tree
	if !logShown && !selectors {
		return
	}
	l.detailsSeq++
	seq, req, limit := l.detailsSeq, a.git.seq, a.currentLogLimit()
	a.git.logLoading = logShown
	ctx, cancel := context.WithTimeout(a.runCtx, gitLoadTimeout)
	go func() {
		defer cancel()
		repo := git.New(desktopGitReader{}, "", l.cwd)
		var log git.Log
		var branches []git.Branch
		var trees []git.Worktree
		var err error
		if logShown {
			log, err = repo.Log(ctx, limit)
		}
		if selectors {
			branches, _ = repo.Branches(ctx)
			trees, _ = repo.Worktrees(ctx)
		}
		a.submit(func() {
			if a.liveGit != l || seq != l.detailsSeq || req != a.git.seq || !a.liveGitPanel() {
				return
			}
			if selectors {
				a.git.data.Branches = branches
				a.git.data.Worktrees = trees
			}
			if logShown {
				a.git.logLoading = false
				a.git.logErr = ""
				if err != nil {
					a.git.logErr = err.Error()
				} else {
					a.git.data.Log = log
					if history && a.git.selectedCommit.Hash == "" {
						a.ensureWorkbenchGitDefaultDiff()
					}
				}
			}
			a.publishUI()
		})
	}()
}

type desktopGitReader struct{}

func (desktopGitReader) Exec(ctx context.Context, on, cwd string, argv []string) (git.Result, error) {
	if on != "" || len(argv) < 2 || argv[0] != "git" {
		return git.Result{}, errors.New("invalid local Git read")
	}
	out, err := platform.ReadGit(ctx, cwd, argv[1:]...)
	return git.Result{Stdout: out}, err
}

func readLiveGit(ctx context.Context, cwd string) liveGitResult {
	ctx, cancel := context.WithTimeout(ctx, gitExecTimeout)
	defer cancel()
	start := time.Now()
	var result liveGitResult
	var statErr error
	var wg sync.WaitGroup
	wg.Go(func() { result.stat.Text, statErr = platform.ReadGit(ctx, cwd, "diff", "--shortstat", "--no-color") })
	repo := git.New(desktopGitReader{}, "", cwd)
	result.status, result.err = repo.Status(ctx)

	wg.Wait()
	if result.err == nil {
		result.err = statErr
	}
	result.updated = time.Now()
	result.elapsed = result.updated.Sub(start)
	if result.err != nil {
		result.warning = i18n.T("Git read failed · stale", "Git 读取失败 · 已过期")
	}
	return result
}

// Only a non-empty batch arms the timer. While a read is in flight the
// callback merges all subsequent events, keeping a single pending batch.
func runGitStream(ctx context.Context, cwd string, publish func(liveGitResult)) {
	fail := func(err error) { publish(liveGitResult{warning: i18n.T("Watch failed", "监听异常"), err: err}) }
	changes := make(chan gitwatch.Change, 8)
	stop, err := gitwatch.Watch(ctx, cwd, func(change gitwatch.Change) {
		select {
		case changes <- change:
		case <-ctx.Done():
		}
	})
	if err != nil {
		fail(err)
		return
	}
	defer stop()
	result := readLiveGit(ctx, cwd)
	result.refs = true
	publish(result)
	for {
		select {
		case <-ctx.Done():
			return
		case change := <-changes:
			if change.Err != nil {
				fail(change.Err)
				return
			}
			result := readLiveGit(ctx, cwd)
			result.event = change.At
			result.refs = change.Refs
			result.changedPath = change.Path
			if change.Rescan && result.err == nil {
				result.warning = i18n.T("Missed events · rescanned", "事件丢失 · 已重读")
				result.detail = "Watch overflow · rescanned"
			}
			publish(result)
		}
	}
}
