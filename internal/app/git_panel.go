package app

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	"jijm/internal/hc"
)

const (
	gitPanelWidth  = 380
	gitExecTimeout = 20 * time.Second
	gitLoadTimeout = 45 * time.Second
	// gitLogLimit is the first page of history. Loading more adds one
	// gitLogLimit at a time, up to gitLogMax.
	gitLogLimit = 20
	gitLogMax   = 200
)

// execCaller is the part of *hc.Client the Git adapter uses. It is an
// interface only so tests can record the request without a connection.
type execCaller interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

// hcGitRunner adapts machine.exec to git.Runner. hc has already decoded
// stdout and stderr; a nil exit code means a signal ended the program, so
// it maps to a failed exit and git.CommandError keeps the stderr.
type hcGitRunner struct {
	exec    execCaller
	timeout time.Duration
}

func (r hcGitRunner) Exec(ctx context.Context, on, cwd string, argv []string) (git.Result, error) {
	res, err := r.exec.Exec(ctx, hc.ExecSpec{
		On:      on,
		Cwd:     cwd,
		Argv:    argv,
		Timeout: r.timeout,
	})
	if err != nil {
		return git.Result{}, err
	}
	code := -1
	if res.Code != nil {
		code = int(*res.Code)
	}
	return git.Result{
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Code:      code,
		TimedOut:  res.TimedOut,
		Truncated: res.Truncated,
	}, nil
}

// gitRequest names the run and machine one panel load reads from. seq
// invalidates results from an earlier request.
type gitRequest struct {
	seq   int
	runID string
	on    string
	cwd   string
}

// gitData is one complete panel load. Err is the first command error's
// text, which is git's stderr verbatim; the other sections still load.
type gitData struct {
	Status git.Status
	Stat   git.Diff
	Log    git.Log
	// Worktrees is every worktree of the repository, the main one first.
	// A failed command leaves it empty, which hides the selector without
	// touching the other sections.
	Worktrees []git.Worktree
	Err       string
}

// gitLogRequest is one page of history, read independently of the panel
// load so "load more" keeps the rows already shown.
type gitLogRequest struct {
	seq   int
	runID string
	on    string
	cwd   string
	limit int
}

// gitDiffRequest names the patch one load reads: a status entry, or the
// commit whose hash is set. The two are exclusive, as their selections are.
// Its seq is separate from the panel load's so a file or commit switch only
// invalidates the patch.
type gitDiffRequest struct {
	seq    int
	runID  string
	on     string
	cwd    string
	entry  git.Entry
	commit string
	// allChanges asks for every change in the working tree instead of one
	// status entry's or one commit's patch.
	allChanges bool
}

// gitDiffSection is one file of a patch: its staged changes, its
// working-tree changes, an untracked file's addition, or one file of a
// commit's patch. Exactly one of state, raw and note is used: a parsed
// DiffView, the original text when no hunk could be parsed, or a short
// explanation of a change with nothing to show, as a binary file or a
// pure rename.
type gitDiffSection struct {
	label     string
	note      string
	raw       string
	hunks     int
	truncated bool
	state     *editor.DiffState
}

// gitPanelState is the right column's plain data. It lives on the UI
// thread only; background loads hand results back through submit.
type gitPanelState struct {
	review       gitReviewState
	repositories gitRepositories
	historyTab   bool
	// navWidth is the change list's requested width in the wide split. Zero
	// uses the default share; dragging the separator stores the choice.
	navWidth float32
	open     bool
	loading  bool
	pending  bool // a newer request waited while one was in flight
	busy     bool // a background load is running
	seq      int
	req      gitRequest
	data     gitData

	statusList ui.ListState
	logList    ui.ListState

	// selectedPath is the status entry whose patch the list shows, and
	// selectedRow its index for statusList.Selected (-1 for none). The
	// path survives a refresh; a changed run or a closed panel clears it.
	selectedPath string
	selectedRow  int

	// selectedCommit is the log commit whose patch the panel shows, and
	// selectedCommitRow its index for logList.Selected (-1 for none). It
	// and selectedPath are mutually exclusive: selecting either clears the
	// other, so the panel never shows two patches at once.
	selectedCommit    git.Commit
	selectedCommitRow int

	// allChanges shows the whole working tree's patch, the staged and the
	// unstaged parts. It is the third exclusive choice beside a file and
	// a commit.
	allChanges bool

	// worktreePath overrides the target cwd when the panel follows another
	// worktree of the same repository. worktreeID is the base target the
	// choice belongs to; another run or machine drops it.
	worktreePath string
	worktreeID   string

	// logLimit is how many commits the next log read asks for. A separate
	// request reads it so "load more" keeps the rows already shown, with
	// the same seq rule: an older page is dropped.
	logLimit   int
	logSeq     int
	logReq     gitLogRequest
	logBusy    bool
	logPending bool
	logLoading bool
	logErr     string

	// diff is the selected file's load and commitDiff the selected
	// commit's. Their seq is independent of the panel load's, so a file or
	// commit switch replaces just the patch, and it is shared so a reply
	// from the superseded selection is dropped either way.
	diffSeq     int
	diffReq     gitDiffRequest
	diffBusy    bool
	diffPending bool
	diffLoading bool
	diff        git.FileDiff
	commitDiff  git.Diff
	diffErr     string
	sections    []gitDiffSection
}

// toggleGitPanel opens or closes the inspector. Opening returns to the
// Git tab and reads both Git and the Files root; closing invalidates
// in-flight results from either tab.
func (a *App) toggleGitPanel() {
	a.git.open = !a.git.open
	if a.git.open {
		a.inspector.tab = inspectorGit
		a.stopTerminal()
		a.loadGit()
		a.loadFiles()
		return
	}
	a.cancelBrowserPick()
	a.closeGitReview()
	a.resetGitRepositories()
	a.git.seq++
	a.git.pending = false
	a.git.loading = false
	a.git.selectedPath = ""
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.worktreePath = ""
	a.git.worktreeID = ""
	a.git.logSeq++
	a.git.logLimit = gitLogLimit
	a.git.logBusy = false
	a.git.logPending = false
	a.git.logLoading = false
	a.git.logErr = ""
	a.clearGitDiff()
	a.resetFiles()
	a.stopTerminal()
	a.resetComputer()
	a.capabilities.open = false
}

// gitBaseTarget binds the panel to the active project first, because a
// project is itself a directory; without one it follows the selected run.
func (a *App) gitBaseTarget() (gitRequest, bool) {
	if p, ok := a.selectedProject(); ok {
		return gitRequest{runID: "project:" + p.ID, on: p.Machine, cwd: p.Path}, true
	}
	if r, ok := a.selected(); ok {
		return gitRequest{runID: r.ID, on: r.Host, cwd: r.Cwd}, true
	}
	return gitRequest{}, false
}

// gitTargetID names the project or run a worktree choice belongs to, so
// switching back does not apply it to another target.
func gitTargetID(t gitRequest) string { return t.runID + "\x00" + t.on + "\x00" + t.cwd }

// gitTarget is gitBaseTarget with the chosen worktree's path as the cwd.
// Only git commands follow it: projects and runs still decide the machine.
func (a *App) gitTarget() (gitRequest, bool) {
	target, ok := a.gitBaseTarget()
	if !ok {
		return target, false
	}
	baseID := gitTargetID(target)
	if r := a.git.repositories; sameGitBase(r.base, target) && r.selected != "" {
		target.cwd = r.selected
	}
	if a.git.worktreePath != "" && a.git.worktreeID == baseID {
		target.cwd = a.git.worktreePath
	}
	return target, true
}

// syncGitPanel reloads when the panel follows a different project, run,
// host or cwd. refresh calls it after selection settles.
func (a *App) syncGitPanel() {
	a.syncGitReview()
	if !a.git.open {
		return
	}
	target, ok := a.gitTarget()
	if !ok {
		if a.git.req.runID != "" {
			a.loadGit()
		}
		return
	}
	if a.git.req.runID == target.runID && a.git.req.on == target.on &&
		a.git.req.cwd == target.cwd {
		return
	}
	a.loadGit()
}

// loadGit starts or queues one load for the current selection. Only one
// request is in flight; a newer selection replaces the queued one.
func (a *App) loadGit() {
	if !a.git.open {
		return
	}
	a.ensureGitRepositories(false)
	a.syncGitReview()
	a.checkGitReview()
	a.git.seq++
	// A refresh of the same target keeps its data on screen while the new
	// read runs; another target must not show the previous repository.
	if current, currentOK := a.gitTarget(); !currentOK || current.runID != a.git.req.runID ||
		current.on != a.git.req.on || current.cwd != a.git.req.cwd {
		a.git.data = gitData{}
	}
	a.git.loading = true

	// A worktree choice belongs to the project or run it was made for.
	if base, ok := a.gitBaseTarget(); ok &&
		a.git.worktreeID != "" && a.git.worktreeID != gitTargetID(base) {
		a.git.worktreePath = ""
		a.git.worktreeID = ""
	}

	target, ok := a.gitTarget()
	prev := a.git.req
	if !ok || prev.runID != target.runID || prev.on != target.on {
		// A refresh of the same target keeps the selected file or commit;
		// another project or run must not show either patch, nor keep the
		// page of history one of them chose.
		a.git.selectedPath = ""
		a.git.selectedCommit = git.Commit{}
		a.git.allChanges = false
		a.clearGitDiff()
		a.git.logSeq++
		a.git.logLimit = gitLogLimit
		a.git.logPending = false
		a.git.logLoading = false
		a.git.logErr = ""
	}
	if !ok || prev.cwd != target.cwd {
		a.clearGitDiff()
		a.git.logSeq++
		a.git.logLimit = gitLogLimit
		a.git.logPending, a.git.logLoading = false, false
		a.git.logErr = ""
		a.git.logReq = gitLogRequest{}
	}
	if !ok || a.hc == nil {
		target.seq = a.git.seq
		a.git.req = target
		a.git.pending = false
		a.git.loading = false
		if ok {
			// The inspector opens without hc for the Browser; Git says why
			// it has nothing instead of showing a blank column.
			a.git.data = gitData{Err: "hc 未连接"}
		}
		return
	}
	target.seq = a.git.seq
	a.git.req = target
	if a.git.busy {
		a.git.pending = true
		return
	}
	a.startGitLoad()
}

// startGitLoad runs Status, DiffStat and Log sequentially in one
// goroutine. It never holds a ui.Element; the result comes back as plain
// data through submit.
func (a *App) startGitLoad() {
	if !a.git.open || a.git.busy {
		return
	}
	req := a.git.req
	client := a.hc
	if client == nil || req.runID == "" {
		a.git.pending = false
		a.git.loading = false
		return
	}

	a.git.busy = true
	a.git.pending = false
	runner := hcGitRunner{exec: client, timeout: gitExecTimeout}
	repo := git.New(runner, req.on, req.cwd)
	limit := a.git.logLimit
	if limit <= 0 {
		limit = gitLogLimit
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		data := fetchGit(ctx, repo, limit)
		a.submit(func() {
			a.git.busy = false
			a.applyGitResult(req.seq, data)
			if a.git.pending {
				a.git.pending = false
				a.startGitLoad()
			}
			// A "load more" asked while the panel read was in flight runs
			// now, on top of the page just installed.
			if a.git.logPending && !a.git.busy {
				a.git.logPending = false
				a.startGitLogLoad()
			}
		})
	}()
}

// fetchGit reads the four sections in order, so one machine.exec is in
// flight at a time. The first error wins and keeps git's stderr text; the
// other sections still load. Worktrees is best effort: a missing or
// unsupported command only hides the selector.
func fetchGit(ctx context.Context, repo *git.Repo, logLimit int) gitData {
	var data gitData
	if status, err := repo.Status(ctx); err != nil {
		data.Err = err.Error()
	} else {
		data.Status = status
	}
	if stat, err := repo.DiffStat(ctx); err != nil {
		if data.Err == "" {
			data.Err = err.Error()
		}
	} else {
		data.Stat = stat
	}
	if log, err := repo.Log(ctx, logLimit); err != nil {
		if data.Err == "" {
			data.Err = err.Error()
		}
	} else {
		data.Log = log
	}
	if worktrees, err := repo.Worktrees(ctx); err == nil {
		data.Worktrees = worktrees
	}
	return data
}

// applyGitResult installs a result only when it belongs to the newest
// request. This is what makes a run switch ignore the old run's reply.
func (a *App) applyGitResult(seq int, data gitData) {
	if seq != a.git.seq {
		return
	}
	a.git.data = data
	a.git.loading = false
	if a.git.selectedCommit.Hash != "" {
		// A refresh reads the commit patch again, as it does a file's.
		a.loadGitCommitDiff()
		return
	}
	if a.git.allChanges {
		// The whole working tree's patch is read again too.
		a.loadGitDiff()
		return
	}
	if a.git.selectedPath == "" {
		return
	}
	if _, ok := a.selectedGitEntry(); ok {
		// A refresh reads the patch again, now that the status is current.
		a.loadGitDiff()
		return
	}
	a.git.selectedPath = ""
	a.clearGitDiff()
}

// selectedGitEntry returns the status entry the list has selected.
func (a *App) selectedGitEntry() (git.Entry, bool) {
	for _, e := range a.git.data.Status.Entries {
		if e.Path == a.git.selectedPath {
			return e, true
		}
	}
	return git.Entry{}, false
}

// selectGitEntry shows one status entry's patch. A click on the row that
// is already selected changes nothing. Selecting a file clears the commit
// and whole-tree selections, so only one patch is ever shown.
func (a *App) selectGitEntry(path string) {
	if path == "" || path == a.git.selectedPath {
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.selectedPath = path
	a.loadGitDiff()
}

// selectGitAll shows the whole working tree's patch, staged and unstaged.
// It is the third exclusive choice: it clears the file and commit
// selections, which clear it in turn.
func (a *App) selectGitAll() {
	if a.git.allChanges {
		return
	}
	a.git.selectedPath = ""
	a.git.selectedRow = 0
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = true
	a.loadGitDiff()
}

// selectGitCommit shows one log commit's patch. It clears the status file
// and whole-tree selections, the mirror of selectGitEntry, and a click on
// the commit already selected changes nothing.
func (a *App) selectGitCommit(commit git.Commit) {
	if commit.Hash == "" || commit.Hash == a.git.selectedCommit.Hash {
		return
	}
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.allChanges = false
	a.git.selectedCommit = commit
	a.loadGitCommitDiff()
}

// clearGitDiff drops the selected patch, whichever kind it is, and
// invalidates any load in flight. A later result carries an older seq and
// is ignored.
func (a *App) clearGitDiff() {
	a.git.diffSeq++
	a.git.diffReq = gitDiffRequest{}
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.diffLoading = false
	a.git.diffPending = false
	a.git.sections = nil
}

// loadGitDiff starts or queues one patch load for whichever selection is
// live. Only one is in flight; a newer selection replaces the queued one,
// as the panel load does.
func (a *App) loadGitDiff() {
	if !a.git.open {
		return
	}
	if a.git.selectedCommit.Hash != "" {
		a.loadGitCommitDiff()
		return
	}
	if a.git.allChanges {
		a.loadGitWorktreeDiff()
		return
	}
	entry, ok := a.selectedGitEntry()
	if !ok {
		a.clearGitDiff()
		return
	}
	a.git.diffSeq++
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.sections = nil
	a.git.diffLoading = true
	a.git.diffReq = gitDiffRequest{
		seq:   a.git.diffSeq,
		runID: a.git.req.runID,
		on:    a.git.req.on,
		cwd:   a.git.req.cwd,
		entry: entry,
	}
	if a.hc == nil || a.git.diffReq.runID == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}
	if a.git.diffBusy {
		a.git.diffPending = true
		return
	}
	a.startGitDiffLoad()
}

// loadGitCommitDiff starts or queues one patch load for the selected
// commit, with the same single-flight rule as a file's.
func (a *App) loadGitCommitDiff() {
	commit := a.git.selectedCommit
	if !a.git.open || commit.Hash == "" {
		return
	}
	a.git.diffSeq++
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.sections = nil
	a.git.diffLoading = true
	a.git.diffReq = gitDiffRequest{
		seq:    a.git.diffSeq,
		runID:  a.git.req.runID,
		on:     a.git.req.on,
		cwd:    a.git.req.cwd,
		commit: commit.Hash,
	}
	if a.hc == nil || a.git.diffReq.runID == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}
	if a.git.diffBusy {
		a.git.diffPending = true
		return
	}
	a.startGitDiffLoad()
}

// loadGitWorktreeDiff starts or queues one load of the whole working
// tree's patch, with the same single-flight rule as a file's.
func (a *App) loadGitWorktreeDiff() {
	if !a.git.open || !a.git.allChanges {
		return
	}
	a.git.diffSeq++
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.sections = nil
	a.git.diffLoading = true
	a.git.diffReq = gitDiffRequest{
		seq:        a.git.diffSeq,
		runID:      a.git.req.runID,
		on:         a.git.req.on,
		cwd:        a.git.req.cwd,
		allChanges: true,
	}
	if a.hc == nil || a.git.diffReq.runID == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}
	if a.git.diffBusy {
		a.git.diffPending = true
		return
	}
	a.startGitDiffLoad()
}

// startGitDiffLoad reads the selected file's or commit's patch in one
// goroutine. It never holds a ui.Element; the result comes back as plain
// data through submit.
func (a *App) startGitDiffLoad() {
	if !a.git.open || a.git.diffBusy {
		return
	}
	req := a.git.diffReq
	client := a.hc
	if client == nil || req.runID == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}

	a.git.diffBusy = true
	a.git.diffPending = false
	runner := hcGitRunner{exec: client, timeout: gitExecTimeout}
	repo := git.New(runner, req.on, req.cwd)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		if req.commit != "" {
			d, err := repo.CommitDiff(ctx, req.commit)
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			a.submit(func() {
				a.git.diffBusy = false
				a.applyGitCommitResult(req.seq, d, msg)
				if a.git.diffPending {
					a.git.diffPending = false
					a.startGitDiffLoad()
				}
			})
			return
		}
		var fd git.FileDiff
		var err error
		if req.allChanges {
			fd, err = repo.WorktreeDiff(ctx)
		} else {
			fd, err = repo.FileDiff(ctx, req.entry)
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		a.submit(func() {
			a.git.diffBusy = false
			a.applyGitDiffResult(req.seq, fd, msg)
			if a.git.diffPending {
				a.git.diffPending = false
				a.startGitDiffLoad()
			}
		})
	}()
}

// applyGitDiffResult installs a patch only when it belongs to the newest
// selection. Switching files, changing run and closing the panel each bump
// diffSeq, so their replies are dropped here.
func (a *App) applyGitDiffResult(seq int, fd git.FileDiff, errText string) {
	if seq != a.git.diffSeq {
		return
	}
	a.git.diff = fd
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = errText
	a.git.diffLoading = false
	a.git.sections = nil
	sections, err := buildGitDiffSections(fd)
	if err != nil && a.git.diffErr == "" {
		a.git.diffErr = err.Error()
	}
	a.git.sections = sections
}

// applyGitCommitResult installs a commit patch only when it belongs to the
// newest selection. Switching commits or files, changing run and closing
// the panel each bump diffSeq, so their replies are dropped here.
func (a *App) applyGitCommitResult(seq int, d git.Diff, errText string) {
	if seq != a.git.diffSeq {
		return
	}
	a.git.commitDiff = d
	a.git.diffErr = errText
	a.git.diffLoading = false
	a.git.sections = nil
	sections, err := buildGitCommitSections(d)
	if err != nil && a.git.diffErr == "" {
		a.git.diffErr = err.Error()
	}
	a.git.sections = sections
}

// currentLogLimit is the page of history the panel asked for last.
func (a *App) currentLogLimit() int {
	if a.git.logLimit <= 0 {
		return gitLogLimit
	}
	return a.git.logLimit
}

// loadMoreGitLog asks for the next page: one gitLogLimit more, never past
// gitLogMax. The rows already shown stay until the new page arrives.
func (a *App) loadMoreGitLog() {
	if !a.git.open {
		return
	}
	if a.git.logErr != "" {
		// Retry the page that failed, not a larger one.
		a.loadGitLog()
		return
	}
	limit := a.currentLogLimit()
	if limit >= gitLogMax {
		return
	}
	limit += gitLogLimit
	if limit > gitLogMax {
		limit = gitLogMax
	}
	a.git.logLimit = limit
	a.loadGitLog()
}

// loadGitLog starts or queues one page of history on the panel's current
// target. The page only replaces the log, so a selection and the rows
// already shown survive the read.
func (a *App) loadGitLog() {
	if !a.git.open || a.git.req.runID == "" {
		return
	}
	a.git.logSeq++
	a.git.logLoading = true
	a.git.logReq = gitLogRequest{
		seq:   a.git.logSeq,
		runID: a.git.req.runID,
		on:    a.git.req.on,
		cwd:   a.git.req.cwd,
		limit: a.currentLogLimit(),
	}
	if a.hc == nil || a.git.logReq.runID == "" {
		a.git.logPending = false
		a.git.logLoading = false
		return
	}
	if a.git.logBusy || a.git.busy {
		a.git.logPending = true
		return
	}
	a.startGitLogLoad()
}

// startGitLogLoad reads one page of history in one goroutine. It never
// holds a ui.Element; the result comes back as plain data through submit.
func (a *App) startGitLogLoad() {
	if !a.git.open || a.git.logBusy {
		return
	}
	req := a.git.logReq
	client := a.hc
	if client == nil || req.runID == "" {
		a.git.logPending = false
		a.git.logLoading = false
		return
	}

	a.git.logBusy = true
	a.git.logPending = false
	runner := hcGitRunner{exec: client, timeout: gitExecTimeout}
	repo := git.New(runner, req.on, req.cwd)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		log, err := repo.Log(ctx, req.limit)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		a.submit(func() {
			a.git.logBusy = false
			a.applyGitLogResult(req.seq, log, msg)
			if a.git.logPending {
				a.git.logPending = false
				a.startGitLogLoad()
			}
		})
	}()
}

// applyGitLogResult installs a page only when it belongs to the newest
// request, so a target switch or a close drops a page still in flight.
func (a *App) applyGitLogResult(seq int, log git.Log, errText string) {
	if seq != a.git.logSeq {
		return
	}
	a.git.logLoading = false
	if errText != "" {
		a.git.logErr = errText
		return
	}
	a.git.logErr = ""
	a.git.data.Log = log
}

// buildGitDiffSections turns each part of a working-tree patch into one
// section per file, so a whole-tree read shows every file under its own
// name. A binary file, a pure rename or mode change, or a directory git
// cannot diff becomes a note instead of an empty viewer.
func buildGitDiffSections(fd git.FileDiff) ([]gitDiffSection, error) {
	var sections []gitDiffSection
	if fd.Untracked {
		return appendGitDiffSections(sections, "new file", fd.Path, fd.Staged), nil
	}
	sections = appendGitDiffSections(sections, "staged", "", fd.Staged)
	sections = appendGitDiffSections(sections, "working tree", "", fd.Work)
	for _, u := range fd.UntrackedEntries {
		sections = appendGitDiffSections(sections, "untracked", u.Path, u.Diff)
	}
	return sections, nil
}

// buildGitCommitSections turns a commit's patch into one section per file,
// each under the file's name. Every hunk keeps its own @@ header; binary
// files and pure renames or mode changes become a note.
func buildGitCommitSections(d git.Diff) ([]gitDiffSection, error) {
	return appendGitDiffSections(nil, "", "", d), nil
}

// appendGitDiffSections splits one diff text at its diff --git boundaries
// and parses each file on its own. When the output was cut inside a hunk,
// the hunks that did parse still show and the incomplete tail is dropped;
// a file nothing could be parsed from keeps its raw text, so a truncated
// patch never turns into nothing but an error.
func appendGitDiffSections(sections []gitDiffSection, label, fallbackPath string, d git.Diff) []gitDiffSection {
	if d.Text == "" {
		if d.Note == "" {
			return sections
		}
		return append(sections, gitDiffSection{
			label: partLabel(label, fallbackPath), note: d.Note, truncated: d.Truncated,
		})
	}

	segments := splitDiffSegments(d.Text)
	for i, segment := range segments {
		if strings.TrimSpace(segment) == "" {
			continue
		}
		// The cut, if any, falls in the last segment; a parse error marks
		// the one segment it happened in.
		cut := d.Truncated && i == len(segments)-1
		patches, err := editor.ParsePatch(segment)
		emitted := false
		for _, p := range patches {
			if err != nil && !patchHasDetail(p) {
				// The cut caught this file before its first complete hunk.
				continue
			}
			sections = append(sections, sectionForPatch(
				partLabel(label, patchTitle(p)), p, cut || err != nil))
			emitted = true
		}
		if !emitted {
			// Keep the file name the headers did give, so the raw section
			// stays identifiable.
			name := fallbackPath
			for _, p := range patches {
				if title := patchTitle(p); title != "" {
					name = title
					break
				}
			}
			sections = append(sections, gitDiffSection{
				label: partLabel(label, name), raw: segment, truncated: d.Truncated,
			})
		}
	}
	return sections
}

// splitDiffSegments cuts a unified diff at each diff --git line. Output
// that has no such line stays one segment.
func splitDiffSegments(text string) []string {
	var segments []string
	var current strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "diff --git ") && current.Len() > 0 {
			segments = append(segments, current.String())
			current.Reset()
		}
		current.WriteString(line)
	}
	if current.Len() > 0 {
		segments = append(segments, current.String())
	}
	return segments
}

// sectionForPatch is one file's viewer, or a note when the file has no
// lines to show.
func sectionForPatch(label string, p editor.FilePatch, truncated bool) gitDiffSection {
	section := gitDiffSection{label: label, hunks: len(p.Hunks), truncated: truncated}
	switch {
	case p.Binary:
		section.note = "binary"
	case len(p.Hunks) == 0:
		section.note = patchNoTextNote(p)
	default:
		section.state = newGitDiffState()
		section.state.SetPatch(p)
		// The calm artboard reads a patch as one color, the + and - tints
		// carrying the change; syntax colors fight the list beside it.
		section.state.Old.SetLanguage(nil)
		section.state.New.SetLanguage(nil)
	}
	return section
}

// patchHasDetail reports whether a parsed file says anything at all. On a
// parse error it distinguishes a file whose hunks parsed from one the cut
// reached before its first hunk.
func patchHasDetail(p editor.FilePatch) bool {
	return len(p.Hunks) > 0 || p.Binary || p.OldMode != "" || p.NewMode != "" ||
		(p.OldName != "" && p.NewName != "" && p.OldName != p.NewName)
}

// patchTitle is the section's name: the file's path, or old → new for a
// rename or copy.
func patchTitle(p editor.FilePatch) string {
	switch {
	case p.OldName == "" && p.NewName == "":
		return ""
	case p.OldName == "":
		return p.NewName
	case p.NewName == "":
		return p.OldName
	case p.OldName == p.NewName:
		return p.OldName
	default:
		return p.OldName + " → " + p.NewName
	}
}

// patchNoTextNote says what changed in a file with no hunk, as a pure
// rename or a mode change.
func patchNoTextNote(p editor.FilePatch) string {
	var parts []string
	switch {
	case p.OldName == "" && p.NewName != "":
		parts = append(parts, "new file")
	case p.OldName != "" && p.NewName == "":
		parts = append(parts, "deleted")
	case p.OldName != "" && p.NewName != "" && p.OldName != p.NewName:
		parts = append(parts, "renamed")
	}
	if p.OldMode != "" && p.NewMode != "" && p.OldMode != p.NewMode {
		parts = append(parts, "mode "+p.OldMode+" → "+p.NewMode)
	}
	if len(parts) == 0 {
		return "no text changes"
	}
	return strings.Join(parts, "; ")
}

// partLabel joins the part of the patch, as "staged", with the file's name.
func partLabel(label, name string) string {
	switch {
	case label == "":
		return name
	case name == "":
		return label
	default:
		return label + ": " + name
	}
}

// newGitDiffState is one unified, wrapping viewer: at the panel's 380 DIPs
// a split view would leave each side unreadable.
func newGitDiffState() *editor.DiffState {
	return &editor.DiffState{
		Layout: editor.DiffUnified,
		Wrap:   true,
		Font:   ui.Font{Family: "monospace", Size: 11.5},
		// The artboard's 20 DIP diff rhythm at this size.
		LineHeight: 1.74,
	}
}

func (a *App) gitPanelHeader(c *ui.Context) {
	t := c.Theme()
	st := a.git.data.Status
	ui.Row(c).Label("git panel header").Gap(6).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).Background(raisedSurface(t)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGit).FontSize(12).TextColor(t.TextMuted)
		ui.RichText(c, gitTrackSpans(t, st)...).SingleLine().MinWidth(0).Grow(1).Tooltip(gitTrackText(st))
		if st.Truncated {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Tooltip("状态输出已截断")
		}
		a.gitWorktreeSelector(c)
		if !a.git.review.open {
			_, _, available := a.gitReviewOwner()
			if ui.Button(c, "Review").FontSize(12).Height(26).Padding(0, 9).Radius(6).
				Border(0.5, t.Border).Label("open git review").
				Tooltip("审查当前选择的固定快照").Disabled(!available).Clicked() {
				a.openGitReview()
			}
		}
		if a.git.loading {
			a.spinner(c, "git", t.TextMuted)
		}
		iconButton(c, iconRefresh, "refresh git", "刷新 Git", a.git.loading, a.refreshGitRepositories).
			Width(26).Height(26)
		iconButton(c, iconEsc, "close git", "收起检查器", false, a.toggleGitPanel).
			Width(26).Height(26)
	})
}

// gitWorktreeSelector switches the panel to another worktree of the same
// repository. It shows only when there is more than one, so a normal
// checkout keeps the header unchanged, and a failed list hides it without
// touching the other sections.
func (a *App) gitWorktreeSelector(c *ui.Context) {
	worktrees := a.git.data.Worktrees
	if len(worktrees) < 2 {
		return
	}
	t := c.Theme()
	current, ok := a.currentWorktree()
	if !ok {
		return
	}
	choice := current.Path
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Height(26).Padding(0, 6).Radius(6).Label("worktree").Tooltip(current.Path).
		Children(func() {
			ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
			// The header shares its width with the branch and the actions;
			// a long directory name ellipsizes instead of crowding them out.
			ui.Text(c, worktreeName(current)).Font("monospace").FontSize(11.5).
				TextColor(t.Text).SingleLine().MaxWidth(100)
		})
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, w := range worktrees {
			item := sel.Item(w.Path).Padding(4, 6).Radius(4).Tooltip(w.Path)
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
				ui.Text(c, worktreeName(w)).Font("monospace").FontSize(12).
					TextColor(t.Text).SingleLine().Grow(1)
			})
		}
	})
	if sel.Trigger.Changed() {
		a.selectGitWorktree(choice)
	}
}

// currentWorktree is the worktree whose directory holds the panel's cwd,
// or the main one when the target is somewhere else in the repository.
func (a *App) currentWorktree() (git.Worktree, bool) {
	worktrees := a.git.data.Worktrees
	if len(worktrees) == 0 {
		return git.Worktree{}, false
	}
	cwd := a.git.req.cwd
	current := worktrees[0]
	matched := 0
	for _, w := range worktrees {
		if pathWithin(w.Path, cwd) && len(w.Path) > matched {
			current, matched = w, len(w.Path)
		}
	}
	return current, true
}

// worktreeName is the worktree's directory name: its data text. The path
// stays in the tooltip.
func worktreeName(w git.Worktree) string {
	if w.Path == "" {
		return ""
	}
	return filepath.Base(filepath.Clean(w.Path))
}

// selectGitWorktree points the panel at another worktree's directory. It
// keeps the selected file or commit, whose patch is read again from the
// new directory, and reloads status, stat and log.
func (a *App) selectGitWorktree(path string) {
	base, ok := a.gitBaseTarget()
	if !ok || path == "" {
		return
	}
	if current, ok := a.gitTarget(); ok && samePath(path, current.cwd) {
		return
	}
	repoPath := base.cwd
	if a.git.repositories.selected != "" {
		repoPath = a.git.repositories.selected
	}
	if samePath(path, repoPath) {
		a.git.worktreePath = ""
	} else {
		a.git.worktreePath = path
	}
	a.git.worktreeID = gitTargetID(base)
	a.loadGit()
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (a *App) gitPanelBody(c *ui.Context) {
	// The board's panel face is the window's background, not the softer
	// surface the shared inspector column paints behind its tabs.
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Background(c.Theme().Background).
		Children(func() {
			a.gitRepositorySelector(c)
			a.syncGitReview()
			if a.git.review.open {
				a.gitReviewView(c)
				return
			}
			if a.git.req.runID == "" {
				a.gitEmptyState(c, "选择一个运行或项目", "在左侧选择运行或项目后查看变更")
				return
			}
			if a.git.loading && gitDataEmpty(a.git.data) {
				a.gitLoadingState(c)
				return
			}
			if a.inspectorWide(c) {
				a.gitWideBody(c)
				return
			}
			a.gitNarrowBody(c)
		})
}

// gitDataEmpty reports whether a load has nothing worth drawing. It is used
// only while a read is in flight, when a blank body would otherwise say
// nothing at all.
func gitDataEmpty(d gitData) bool {
	return d.Err == "" && d.Status.Branch == "" && len(d.Status.Entries) == 0 &&
		d.Stat.Text == "" && d.Stat.Note == "" && len(d.Log.Commits) == 0
}

func (a *App) gitEmptyState(c *ui.Context, title, hint string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconGit).FontSize(26).TextColor(t.TextMuted).Label("git empty").Tooltip(hint)
		ui.Text(c, title).FontSize(13).TextColor(t.Text).Tooltip(hint)
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted).Tooltip(hint)
		}
	})
}

func (a *App) gitLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
		a.spinner(c, "git loading", t.TextMuted)
		ui.Text(c, "正在读取 Git…").FontSize(12).TextColor(t.TextMuted)
	})
}

func (a *App) gitNarrowBody(c *ui.Context) {
	a.gitErrorText(c)

	a.gitChangesView(c, false)

	a.gitDiffView(c)
	a.gitStatView(c)
	a.gitLogView(c)
}

// gitChangesView is the change list. withStat draws the total stat line at
// the list's foot, as the wide navigation does; the narrow body has its own
// place for it below the diff.
func (a *App) gitChangesView(c *ui.Context, withStat bool) {
	t := c.Theme()
	entries := a.git.data.Status.Entries
	if len(entries) == 0 {
		ui.Text(c, "没有变更").FontSize(12).TextColor(t.TextMuted).Padding(8, 8)
		return
	}
	// Row 0 is the whole working tree; a status entry follows it, so
	// selectedRow is one more than its index in entries.
	a.git.selectedRow = -1
	switch {
	case a.git.allChanges:
		a.git.selectedRow = 0
	default:
		for i, e := range entries {
			if e.Path == a.git.selectedPath {
				a.git.selectedRow = i + 1
				break
			}
		}
	}
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Row(c).Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "变更").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, strconv.Itoa(len(entries))).Font("monospace").FontSize(11).
				TextColor(t.TextMuted.Alpha(0.7))
		})
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					a.gitAllChangesRow(c, entries)
					for _, e := range entries {
						a.gitChangeRow(c, e, !a.git.allChanges && e.Path == a.git.selectedPath)
					}
				})
				if withStat {
					a.gitStatView(c)
				}
			})
		})
	})
}

// gitAllChangesRow is the whole working tree's row: a quiet, always soft
// row above the files, with the count its data text. Its label keeps the
// count for assistive technology while the row itself reads 全部改动.
func (a *App) gitAllChangesRow(c *ui.Context, entries []git.Entry) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Height(28).Padding(0, 8).Radius(5).Gap(7).
		Label(gitAllChangesText(entries)).Tooltip("全部改动").Children(func() {
		ui.Text(c, "全部改动").FontSize(12).TextColor(t.TextMuted).
			SingleLine().Grow(1).MinWidth(0)
	})
	switch {
	case a.git.allChanges:
		row.Background(gitAccentSoft(t))
		gitSelectedBar(row, t.Accent)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	default:
		row.Background(t.Surface)
	}
	if row.Clicked() {
		a.selectGitAll()
	}
}

// gitChangeRow is one status entry: its porcelain mark, colored by what it
// says, and the mono path. The chosen row takes the soft accent and the
// 2 DIP bar at its start, as the artboard's list does.
func (a *App) gitChangeRow(c *ui.Context, e git.Entry, selected bool) {
	t := c.Theme()
	path := e.Path
	if e.Orig != "" {
		path = e.Orig + " → " + e.Path
	}
	pathColor := t.Text
	if selected {
		pathColor = t.Accent
	}
	row := ui.ButtonBase(c).FillWidth().Height(28).Padding(0, 8).Radius(5).Gap(7).
		Label(e.Path).Tooltip(path).Children(func() {
		ui.Text(c, gitEntryMark(e)).Font("monospace").FontSize(11).
			TextColor(gitEntryColor(t, e)).Width(16).Shrink(0)
		ui.Text(c, path).Font("monospace").FontSize(11.5).TextColor(pathColor).
			SingleLine().Grow(1).MinWidth(0).Tooltip(path)
	})
	switch {
	case selected:
		row.Background(gitAccentSoft(t))
		gitSelectedBar(row, t.Accent)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.selectGitEntry(e.Path)
	}
}

// gitSelectedBar draws the chosen row's inset accent edge.
func gitSelectedBar(row ui.Element, color ui.Color) {
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: 2, H: r.H}, color, 0)
	})
}

// gitDiffView is the selected file's or commit's patch. Each part is a
// mygo DiffView that scrolls itself; at 380 DIPs a unified, wrapping
// layout stays readable where a split one would not.
func (a *App) gitDiffView(c *ui.Context) {
	icon, title, tip := iconFile, a.git.selectedPath, a.git.selectedPath
	if commit := a.git.selectedCommit; commit.Hash != "" {
		icon, tip = iconGit, commit.Hash+"\n"+commitTimeTip(commit)+"\n"+commit.Parents
		title = commit.Short
		if commit.Subject != "" {
			if title != "" {
				title += "  "
			}
			title += commit.Subject
		}
	} else if a.git.allChanges {
		icon, tip = iconGit, "全部改动"
		title = gitAllChangesText(a.git.data.Status.Entries)
	} else if title == "" {
		return
	}
	a.gitPatchView(c, icon, title, tip)
}

// gitPatchView draws one patch header and its sections. The title is the
// file's path or the commit's short hash and subject; the tooltip carries
// the full path or hash.
func (a *App) gitPatchView(c *ui.Context, ic *ui.SVG, title, tip string) {
	t := c.Theme()
	ui.Column(c).Grow(2).MinHeight(120).FillWidth().Children(func() {
		ui.Row(c).Height(38).Padding(0, 12).Gap(7).AlignItems(ui.Center).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
			ui.Icon(c, ic).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, title).Font("monospace").FontSize(11.5).
				TextColor(t.Text).SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
			if a.git.diffLoading {
				a.spinner(c, "git-diff", t.TextMuted)
			}
			if a.git.diffErr != "" {
				iconButton(c, iconRefresh, "retry diff", "重试 diff", false, a.loadGitDiff).
					Width(24).Height(24)
			}
			iconButton(c, iconEsc, "clear diff", "收起 diff", false, a.clearGitSelection).
				Width(24).Height(24)
		})
		if commit := a.git.selectedCommit; commit.Hash != "" {
			ui.Row(c).Height(26).Padding(0, 14).Gap(6).AlignItems(ui.Center).
				Background(gitSubsurface(t)).BorderWidth(0, 0, 0.5, 0).
				BorderColor(t.Border).Children(func() {
				ui.Text(c, gitAuthor(commit)).FontSize(11).TextColor(t.TextMuted).
					SingleLine().Grow(1).MinWidth(0).Tooltip(commitTimeTip(commit))
				if commit.Refs != "" {
					ui.Text(c, commit.Refs).FontSize(11).TextColor(t.TextMuted).
						SingleLine().MaxWidth(200)
				}
			})
		}
		if a.git.diffErr != "" {
			ui.Column(c).Gap(2).Padding(6, 14, 4, 14).Children(func() {
				for _, line := range strings.Split(a.git.diffErr, "\n") {
					ui.Text(c, line).Font("monospace").FontSize(12).
						TextColor(t.Danger).Selectable().MaxWidth(gitPanelWidth - 28)
				}
			})
		}
		for i := range a.git.sections {
			section := &a.git.sections[i]
			if section.label != "" || section.truncated {
				ui.Row(c).Height(26).Padding(0, 14).Gap(6).AlignItems(ui.Center).
					Background(gitSubsurface(t)).BorderWidth(0, 0, 0.5, 0).
					BorderColor(t.Border).Children(func() {
					label, mono := gitSectionLabel(section, title)
					text := ui.Text(c, label).FontSize(11).TextColor(t.TextMuted).
						SingleLine().Grow(1).MinWidth(0)
					if mono {
						text.Font("monospace").FontSize(11.5)
					}
					if section.truncated {
						ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
							Tooltip("diff 输出已截断")
					}
				})
			}
			if section.state != nil {
				editor.DiffView(c, section.state).Grow(1).FillWidth()
				continue
			}
			if section.raw != "" {
				// Nothing in this file could be parsed, which is what a cut
				// inside its first hunk leaves. Keep the text readable rather
				// than dropping it.
				ui.Column(c).Grow(1).FillWidth().Padding(0, 14).Children(func() {
					ui.TextArea(c, &section.raw).ReadOnly(true).Grow(1).
						Font("monospace").FontSize(11.5).TextColor(t.Text)
				})
				continue
			}
			ui.Text(c, section.note).Font("monospace").FontSize(11.5).
				TextColor(t.TextMuted).Selectable().Padding(4, 14).MaxWidth(gitPanelWidth - 28)
		}
	})
}

// gitSectionLabel names one part of a patch as the detail's sub-band does:
// its part alone when the header already names the file, its part and file
// otherwise, and how many hunks it holds. A label naming a file is mono,
// as every path in this panel is.
func gitSectionLabel(section *gitDiffSection, title string) (string, bool) {
	label := section.label
	mono := true
	if title != "" {
		for _, prefix := range []string{"staged: ", "working tree: ", "new file: ", "untracked: "} {
			if label == prefix+title {
				label = strings.TrimSuffix(prefix, ": ")
				mono = false
				break
			}
		}
	} else if label == "" {
		mono = false
	}
	if section.hunks > 0 {
		label += " · " + strconv.Itoa(section.hunks)
		if section.hunks == 1 {
			label += " hunk"
		} else {
			label += " hunks"
		}
	}
	return label, mono
}

// gitSubsurface is the quiet band under the detail header, a step up from
// the panel face.
func gitSubsurface(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Surface
	}
	return ui.Hex("#fbfbf9")
}

// clearGitSelection closes the patch and returns the panel to status,
// stat and log. It clears all three selections, which are exclusive.
func (a *App) clearGitSelection() {
	a.git.selectedPath = ""
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.clearGitDiff()
}

// gitEntryColor reads the porcelain pair as the artboard's marks do:
// added is the success color, modified and renamed warning, deleted
// danger, an untracked entry quiet, and the rest plain text.
func gitEntryColor(t *ui.Theme, e git.Entry) ui.Color {
	switch {
	case e.X == "?" || e.Y == "?":
		return t.TextMuted
	case e.X == "A" || e.Y == "A":
		return t.Success
	case e.X == "D" || e.Y == "D":
		return t.Danger
	case e.X == "M" || e.Y == "M", e.X == "R" || e.Y == "R":
		return t.Warning
	default:
		return t.Text
	}
}

// gitEntryMark is the porcelain pair as one mark: the index side when it
// says something, the working-tree side otherwise, both when both do.
func gitEntryMark(e git.Entry) string {
	return strings.TrimSpace(e.X + e.Y)
}

// gitAccentSoft is the chosen row's tint: the accent washed over the
// panel, light or dark.
func gitAccentSoft(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(140, 170, 240, 0.18)
	}
	return ui.RGBA(73, 109, 192, 0.09)
}

// gitAllChangesText is the data text of the whole-tree row: how many
// entries the working tree has. The glyph and the row's place say what it
// stands for.
func gitAllChangesText(entries []git.Entry) string {
	if len(entries) == 0 {
		return ""
	}
	return strconv.Itoa(len(entries)) + " changed"
}

type gitTrackTone uint8

const (
	gitTrackBranch gitTrackTone = iota
	gitTrackMuted
	gitTrackAhead
)

type gitTrackPart struct {
	text string
	tone gitTrackTone
}

// gitTrackParts is the header's branch line in its parts: the branch
// itself, then where it tracks and how far it moved.
func gitTrackParts(st git.Status) []gitTrackPart {
	branch := st.Branch
	if st.Detached {
		branch = "HEAD"
	}
	parts := []gitTrackPart{{text: branch, tone: gitTrackBranch}}
	if st.Upstream != "" {
		parts = append(parts, gitTrackPart{text: " → " + st.Upstream, tone: gitTrackMuted})
	}
	if st.Ahead > 0 {
		parts = append(parts, gitTrackPart{text: " ↑" + strconv.Itoa(st.Ahead), tone: gitTrackAhead})
	}
	if st.Behind > 0 {
		parts = append(parts, gitTrackPart{text: " ↓" + strconv.Itoa(st.Behind), tone: gitTrackMuted})
	}
	if st.UpstreamGone {
		parts = append(parts, gitTrackPart{text: " gone", tone: gitTrackMuted})
	}
	if st.NoCommits {
		parts = append(parts, gitTrackPart{text: " (no commits)", tone: gitTrackMuted})
	}
	return parts
}

func gitTrackText(st git.Status) string {
	var b strings.Builder
	for _, p := range gitTrackParts(st) {
		b.WriteString(p.text)
	}
	return b.String()
}

// gitTrackSpans colors the branch line: the branch is the header's one
// piece of text, where it tracks is muted, and commits ahead are the
// success color, as the artboard's head does.
func gitTrackSpans(t *ui.Theme, st git.Status) []ui.Span {
	spans := make([]ui.Span, 0, 4)
	for _, p := range gitTrackParts(st) {
		color := t.TextMuted
		weight := 0
		switch p.tone {
		case gitTrackBranch:
			color, weight = t.Text, 500
		case gitTrackAhead:
			color = t.Success
		}
		spans = append(spans, ui.Span{
			Text: p.text, Font: "monospace", Size: 11.5, Weight: weight, Color: color,
		})
	}
	return spans
}

// gitStatSummary keeps the diffstat's closing line. Per-file rows already
// say what changed; repeating them here only competes with the change list.
func gitStatSummary(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.Contains(line, "changed") || strings.Contains(line, "insertion") || strings.Contains(line, "deletion") {
			return line
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// gitStatLine reads git's closing diffstat line: files changed, and the
// insertions and deletions it counted.
var gitStatLine = regexp.MustCompile(
	`^(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?$`)

// gitStatChanges finds the two counted halves in a summary the structured
// line did not match, as a localized git prints it.
var gitStatChanges = regexp.MustCompile(`\d+ insertions?\(\+\)|\d+ deletions?\(-\)`)

func (a *App) gitStatView(c *ui.Context) {
	text := strings.TrimRight(a.git.data.Stat.Text, "\n")
	summary := gitStatSummary(text)
	if summary == "" {
		return
	}
	t := c.Theme()
	// The row keeps git's own summary as its label, so assistive
	// technology hears the counts the compact line shows.
	row := ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(7).AlignItems(ui.Center).
		Margin(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).
		Label(summary).Tooltip(text)
	row.Children(func() {
		if a.git.data.Stat.Truncated {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Shrink(0).Tooltip("diff 输出已截断")
		}
		ui.Text(c, "合计").FontSize(11).TextColor(t.TextMuted).Shrink(0)
		if m := gitStatLine.FindStringSubmatch(summary); m != nil {
			ui.Text(c, m[1]+" 个文件").Font("monospace").FontSize(11).
				TextColor(t.TextMuted).SingleLine().Shrink(0)
			if m[2] != "" {
				ui.Text(c, "+"+m[2]).Font("monospace").FontSize(11).
					TextColor(t.Success).SingleLine().Shrink(0)
			}
			if m[3] != "" {
				ui.Text(c, "−"+m[3]).Font("monospace").FontSize(11).
					TextColor(t.Danger).SingleLine().Shrink(0)
			}
			return
		}
		ui.RichText(c, gitStatSpans(t, summary)...).SingleLine().MinWidth(0).Grow(1)
	})
}

// gitStatSpans colors the counted halves of a summary kept as git printed
// it, when the line is not one this panel reads as its own.
func gitStatSpans(t *ui.Theme, summary string) []ui.Span {
	spans := make([]ui.Span, 0, 5)
	last := 0
	add := func(text string, color ui.Color) {
		if text != "" {
			spans = append(spans, ui.Span{
				Text: text, Font: "monospace", Size: 11, Color: color,
			})
		}
	}
	for _, loc := range gitStatChanges.FindAllStringIndex(summary, -1) {
		add(summary[last:loc[0]], t.TextMuted)
		color := t.Success
		if strings.Contains(summary[loc[0]:loc[1]], "deletion") {
			color = t.Danger
		}
		add(summary[loc[0]:loc[1]], color)
		last = loc[1]
	}
	add(summary[last:], t.TextMuted)
	return spans
}

func (a *App) gitLogView(c *ui.Context) {
	commits := a.git.data.Log.Commits
	if len(commits) == 0 {
		return
	}
	t := c.Theme()
	if a.git.data.Log.Truncated {
		ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Tooltip("log 输出已截断")
	}
	if a.git.logErr != "" {
		ui.Text(c, a.git.logErr).FontSize(12).TextColor(t.Danger).Tooltip(a.git.logErr)
	}
	ui.Row(c).Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "历史").FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, strconv.Itoa(len(commits))).Font("monospace").FontSize(11).
			TextColor(t.TextMuted.Alpha(0.7))
	})
	a.gitHistoryRows(c)
	a.gitLogMore(c, len(commits))
}

// gitLogMore draws the next page's button under the log. It is there
// while the last page filled the limit and the cap has not been reached;
// while the read runs it turns into a spinner.
func (a *App) gitLogMore(c *ui.Context, loaded int) {
	limit := a.currentLogLimit()
	if !a.git.logLoading && a.git.logErr == "" &&
		(limit >= gitLogMax || loaded < limit) {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(2, 12, 4, 12).AlignItems(ui.Center).Children(func() {
		if a.git.logLoading {
			a.spinner(c, "git-log", t.TextMuted)
			ui.Text(c, strconv.Itoa(loaded)).Font("monospace").FontSize(12).
				TextColor(t.TextMuted).SingleLine().Grow(1)
			return
		}
		ui.Spacer(c)
		iconButton(c, iconDownload, "load more commits", "加载更多 log", false,
			a.loadMoreGitLog)
	})
}

// relativeTime is the compact age of a commit: now, 5m, 3h, 2d, 4w,
// 6mo, 1y. It is data, not a sentence.
func relativeTime(unix int64, now time.Time) string {
	if unix <= 0 {
		return ""
	}
	d := now.Sub(time.Unix(unix, 0))
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d < 7*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d < 30*24*time.Hour:
		return strconv.Itoa(int(d/(7*24*time.Hour))) + "w"
	case d < 365*24*time.Hour:
		return strconv.Itoa(int(d/(30*24*time.Hour))) + "mo"
	default:
		return strconv.Itoa(int(d/(365*24*time.Hour))) + "y"
	}
}

// commitTimeTip is the commit row's tooltip: the full author and the
// absolute time the narrow column cannot hold.
func commitTimeTip(commit git.Commit) string {
	at := time.Unix(commit.Time, 0).Format("2006-01-02 15:04")
	if commit.Author == "" {
		return at
	}
	return gitAuthor(commit) + "\n" + at
}

// gitErrorText keeps stderr as it arrived; each line is its own glyph row.
func (a *App) gitErrorText(c *ui.Context) {
	if a.git.data.Err == "" {
		return
	}
	t := c.Theme()
	ui.Column(c).Gap(2).Padding(6, 12, 4, 12).Children(func() {
		for _, line := range strings.Split(a.git.data.Err, "\n") {
			ui.Text(c, line).Font("monospace").FontSize(12).TextColor(t.Danger).
				Selectable().MaxWidth(gitPanelWidth - 24)
		}
	})
}
