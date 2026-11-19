package app

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

const (
	gitPanelWidth  = 380
	gitExecTimeout = 20 * time.Second
	gitLoadTimeout = 45 * time.Second
	// gitLogLimit is the first page of history. Loading more adds one
	// gitLogLimit at a time, up to gitLogMax.
	gitLogLimit = 20
	gitLogMax   = 200
	// gitDiffContextDefault is git's own unified context height. Choosing
	// it stores zero, leaving default invocations unchanged.
	gitDiffContextDefault = 3
)

// gitDiffContextOptions is the inline patch's context menu: git's default
// plus three wider reads that stay readable in the page's scroll.
var gitDiffContextOptions = []int{3, 10, 30, 100}

// iconGitSync is the header's sync glyph: two arrows turning around each
// other, distinct from the refresh action beside it.
var iconGitSync = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 0 1-15.4 6.3L3 16"/><path d="M3 12a9 9 0 0 1 15.4-6.3L21 8"/><path d="M3 21v-5h5"/><path d="M21 3v5h-5"/></svg>`)

// The three sync actions the header's popup offers. They are the popup
// items' values and the names syncBusy keeps while one runs.
const (
	gitSyncFetch = "fetch"
	gitSyncPull  = "pull"
	gitSyncPush  = "push"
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

// gitExec is the machine.exec caller the panel runs git through: hc in
// production and execOverride in a test. It never returns a typed nil.
func (a *App) gitExec() execCaller {
	if a.execOverride != nil {
		return a.execOverride
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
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
	// repo is the host-side repository root a remote read targets; empty
	// reads the project root as before.
	repo string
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
	// Branches is every local branch, the current one marked. It is best
	// effort as Worktrees is: a failed command leaves it empty, and the
	// header keeps its read-only branch line.
	Branches []git.Branch
	Err      string
}

// gitWriteState is the small state machine behind the panel's write
// actions. busy allows one command at a time, seq invalidates a reply from
// a write whose target or dialog the panel has left, and err keeps a
// failure's git stderr until the notice is dismissed.
type gitWriteState struct {
	busy bool
	seq  int
	err  string
}

// gitLogRequest is one page of history, read independently of the panel
// load so "load more" keeps the rows already shown.
type gitLogRequest struct {
	seq   int
	runID string
	on    string
	cwd   string
	repo  string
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
	repo   string
	entry  git.Entry
	commit string
	// context is the unified diff context height; zero keeps git's default.
	context int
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

// gitPanelState is the inspector's plain data. It lives on the UI thread
// only; background loads hand results back through submit.
type gitPanelState struct {
	review       gitReviewState
	repositories gitRepositories
	historyTab   bool
	moreOpen     bool // the header's overflow menu is open
	open         bool
	loading      bool
	pending      bool // a newer request waited while one was in flight
	busy         bool // a background load is running
	seq          int
	req          gitRequest
	data         gitData
	// remote is the remote-chat loader's bookkeeping. It lives beside the
	// local fields because the panel shows one target at a time.
	remote remoteGitPanel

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

	// contextLines is the unified diff context height the inline patch
	// asks git for. Zero keeps git's default of three lines.
	contextLines int

	// worktreePath overrides the target cwd when the panel follows another
	// worktree of the same repository. worktreeID is the base target the
	// choice belongs to; another run or machine drops it.
	worktreePath string
	worktreeID   string

	// branchSwitching is true while a git switch runs; the header's branch
	// trigger stays disabled and shows a spinner. branchSeq invalidates a
	// reply from a switch the panel has moved on from. actionErr keeps a
	// failed switch's git stderr until the notice is dismissed.
	branchSwitching bool
	branchSeq       int
	actionErr       string

	// write is the write-state machine: one stage, unstage, commit, stash
	// or discard runs at a time, and seq drops a reply from a write the
	// panel has moved on from. Its err is git's stderr for a failed write
	// that has no dialog of its own; the notice shows it until dismissed.
	write gitWriteState

	// syncOpen is the header's sync popup. syncBusy names the fetch, pull
	// or push running, so that row shows the spinner while every action
	// stays disabled; pullConfirm and pushConfirm hold the two questions a
	// fetch does not need.
	syncOpen    bool
	syncBusy    string
	pullConfirm bool
	pushConfirm bool

	// commitOpen, commitMessage and commitErr hold the commit dialog. The
	// message survives a cancel; a failure keeps the dialog open with git's
	// stderr inside it.
	commitOpen    bool
	commitMessage string
	commitErr     string

	// stashConfirm and discardConfirm open the two confirmation dialogs;
	// discardPath is the one file the discard names.
	stashConfirm   bool
	discardConfirm bool
	discardPath    string

	// branchCreateOpen, branchCreateName and branchCreateErr hold the new
	// branch dialog. A failure keeps it open with git's stderr inside it.
	branchCreateOpen bool
	branchCreateName string
	branchCreateErr  string

	// branchDeleteOpen names the branch the confirmation would delete.
	// branchDeleteErr is git's refusal; branchDeleteForce shows the second
	// question a forced delete asks, and branchDeleteNoForce marks a
	// refusal force cannot fix, as a branch checked out elsewhere.
	branchDeleteOpen    bool
	branchDeleteName    string
	branchDeleteErr     string
	branchDeleteForce   bool
	branchDeleteNoForce bool

	// worktreeCreateOpen and worktreeCreateErr hold the new worktree
	// dialog. worktreeCreateChoice is an existing branch name or the sentinel
	// that means a new branch, whose name is worktreeCreateName.
	worktreeCreateOpen   bool
	worktreeCreateChoice string
	worktreeCreateName   string
	worktreeCreateErr    string

	// worktreeRemoveOpen names the worktree the confirmation would remove.
	// worktreeRemoveErr is git's refusal; worktreeRemoveForce shows the
	// second question a forced removal asks.
	worktreeRemoveOpen  bool
	worktreeRemovePath  string
	worktreeRemoveErr   string
	worktreeRemoveForce bool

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
	// commitNote is a quiet reason the history page shows in place of a
	// commit patch, as when the host predates git.commit. It is muted text,
	// not the patch's error band, and the next selection clears it.
	commitNote string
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
	// Folded is always the rail state: closing a floating card resets the
	// presentation, so the next tool opens the docked column instead of
	// reviving the card.
	a.inspector.docked = true
	a.cancelBrowserPick()
	a.closeGitReview()
	a.resetGitRepositories()
	a.git.seq++
	a.git.pending = false
	a.git.loading = false
	a.git.selectedPath = ""
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.commitNote = ""
	a.git.worktreePath = ""
	a.git.worktreeID = ""
	a.git.branchSeq++
	a.git.branchSwitching = false
	a.git.actionErr = ""
	a.resetGitWrite()
	a.git.logSeq++
	a.git.logLimit = gitLogLimit
	a.git.logBusy = false
	a.git.logPending = false
	a.git.logLoading = false
	a.git.logErr = ""
	a.clearGitDiff()
	a.resetFiles()
	a.stopTerminal()
	a.closeComputerPanel()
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
	// A remote chat's repository lives on its host; this machine must not
	// read a local path under the same project id.
	if a.chatIsRemote(a.active()) {
		a.loadRemoteGit()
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
	if !ok || prev.runID != target.runID || prev.on != target.on || prev.cwd != target.cwd {
		// A switch belongs to the target it started on. Another project,
		// run or worktree drops its reply and the notice it left. A write
		// and its dialogs belong to that target in the same way.
		a.git.branchSeq++
		a.git.branchSwitching = false
		a.git.actionErr = ""
		a.resetGitWrite()
		// The Files panel followed this Git target; another one must not
		// leave it on the worktree the change row opened.
		a.files.gitFile = nil
	}
	if !ok || prev.runID != target.runID || prev.on != target.on {
		// A refresh of the same target keeps the selected file or commit;
		// another project or run must not show either patch, nor keep the
		// page of history one of them chose.
		a.git.selectedPath = ""
		a.git.selectedCommit = git.Commit{}
		a.git.allChanges = false
		a.clearGitDiff()
		a.git.commitNote = ""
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
	if !ok || a.gitExec() == nil {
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

// startGitLoad reads the panel's five sections through the target host in
// one goroutine. Local and remote targets take this same path; only the
// implementation behind host.Git differs. It never holds a ui.Element; the
// result comes back as plain data through submit.
func (a *App) startGitLoad() {
	if !a.git.open || a.git.busy {
		return
	}
	req := a.git.req
	gitHost, ref, ok := a.gitReadSource(req.runID, req.on, req.cwd, req.repo)
	if !ok || req.runID == "" {
		a.git.pending = false
		a.git.loading = false
		return
	}

	a.git.busy = true
	a.git.pending = false
	limit := a.currentLogLimit()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		data := fetchGitHost(ctx, gitHost, ref, req.repo, limit)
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

// fetchGit reads the five sections in order, so one machine.exec is in
// flight at a time. The first error wins and keeps git's stderr text; the
// other sections still load. Worktrees and Branches are best effort: a
// missing or unsupported command only hides its selector.
func fetchGit(ctx context.Context, repo *git.Repo, logLimit int) gitData {
	if repo == nil || repo.Runner == nil {
		return gitData{Err: git.ErrNoRunner.Error()}
	}
	local := host.NewLocalHost("local", repo.Runner, nil, host.Caps{})
	return fetchGitHost(ctx, local.Git(), host.ProjectRef{Machine: repo.On, Cwd: repo.Cwd}, "", logLimit)
}

// applyGitResult installs a result only when it belongs to the newest
// request. This is what makes a run switch ignore the old run's reply.
func (a *App) applyGitResult(seq int, data gitData) {
	if seq != a.git.seq || !a.gitTargetCurrent(a.git.req.runID) {
		return
	}
	a.git.data = data
	a.git.loading = false
	if a.chatIsRemote(a.active()) {
		a.git.remote.loaded = true
	}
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

// selectGitEntry opens one status entry's patch inline under its row. A
// second click on the open row closes it and clears the selection. Selecting
// a file clears the commit and whole-tree selections, so only one patch is
// ever shown.
func (a *App) selectGitEntry(path string) {
	if path == "" {
		return
	}
	if path == a.git.selectedPath {
		a.git.selectedPath = ""
		a.git.selectedRow = -1
		a.clearGitDiff()
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.selectedPath = path
	a.git.commitNote = ""
	a.loadGitDiff()
}

// selectGitAll opens the whole working tree's patch inline under its row,
// and closes it again on a second click. It is the third exclusive choice:
// it clears the file and commit selections, which clear it in turn.
func (a *App) selectGitAll() {
	if a.git.allChanges {
		a.git.allChanges = false
		a.git.selectedRow = -1
		a.clearGitDiff()
		return
	}
	a.git.selectedPath = ""
	a.git.selectedRow = 0
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = true
	a.git.commitNote = ""
	a.loadGitDiff()
}

// selectGitCommit opens one log commit's patch inline under its row, and
// closes it again on a second click. It clears the status file and
// whole-tree selections, the mirror of selectGitEntry. A remote target reads
// the patch through git.commit, the same way it reads a file's through
// git.diff.
func (a *App) selectGitCommit(commit git.Commit) {
	if commit.Hash == "" {
		return
	}
	if commit.Hash == a.git.selectedCommit.Hash {
		a.git.selectedCommit = git.Commit{}
		a.git.selectedCommitRow = -1
		a.clearGitDiff()
		return
	}
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.allChanges = false
	a.git.selectedCommit = commit
	a.git.commitNote = ""
	a.loadGitCommitDiff()
}

// openGitFileInFiles opens one change's absolute path in the Files panel on
// the machine and worktree the Git panel shows. A gitFileBinding keeps the
// Files panel on that root across tab switches and reloads, so the
// breadcrumb and up stay inside the worktree instead of returning to the
// project base. The Git selection and its patch are untouched, so returning
// to the Git tab finds them as they were.
func (a *App) openGitFileInFiles(e git.Entry) {
	if a.chatIsRemote(a.active()) {
		// A remote entry's path is project-relative, not a local path; the
		// Files tab already browses the same host project.
		return
	}
	if !a.git.open || e.Path == "" || e.Y == "D" {
		return
	}
	target, ok := a.gitTarget()
	if !ok {
		return
	}
	path := filepath.Join(target.cwd, e.Path)
	binding := &gitFileBinding{on: target.on, root: filepath.Clean(target.cwd)}
	a.files.gitFile = binding
	a.inspector.tab = inspectorFiles
	a.stopTerminal()
	a.beginFilesNavigation(filesRequest{target: binding.filesTarget(), file: path, git: binding})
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
		seq:     a.git.diffSeq,
		runID:   a.git.req.runID,
		on:      a.git.req.on,
		cwd:     a.git.req.cwd,
		repo:    a.git.req.repo,
		entry:   entry,
		context: a.git.contextLines,
	}
	if _, _, ok := a.gitReadSource(a.git.diffReq.runID, a.git.diffReq.on, a.git.diffReq.cwd, a.git.diffReq.repo); !ok || a.git.diffReq.runID == "" {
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
// commit, with the same single-flight rule as a file's. A remote target's
// request carries the host run id the panel's status read installed, so its
// reply is dropped on a target switch exactly like a local one.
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
		seq:     a.git.diffSeq,
		runID:   a.git.req.runID,
		on:      a.git.req.on,
		cwd:     a.git.req.cwd,
		repo:    a.git.req.repo,
		commit:  commit.Hash,
		context: a.git.contextLines,
	}
	if _, _, ok := a.gitReadSource(a.git.diffReq.runID, a.git.diffReq.on, a.git.diffReq.cwd, a.git.diffReq.repo); !ok || a.git.diffReq.runID == "" {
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
		repo:       a.git.req.repo,
		allChanges: true,
		context:    a.git.contextLines,
	}
	if _, _, ok := a.gitReadSource(a.git.diffReq.runID, a.git.diffReq.on, a.git.diffReq.cwd, a.git.diffReq.repo); !ok || a.git.diffReq.runID == "" {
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

// startGitDiffLoad reads the selected file's, commit's or whole-tree patch
// through the target host in one goroutine. It never holds a ui.Element; the
// result comes back as plain data through submit.
func (a *App) startGitDiffLoad() {
	if !a.git.open || a.git.diffBusy {
		return
	}
	req := a.git.diffReq
	gitHost, ref, ok := a.gitReadSource(req.runID, req.on, req.cwd, req.repo)
	if !ok || req.runID == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}

	a.git.diffBusy = true
	a.git.diffPending = false

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		if req.commit != "" {
			res, err := gitHost.CommitDiff(ctx, ref, req.repo, req.commit, req.context)
			d, msg := gitCommitDiffFromHost(res, err)
			unsupported := remoteUnsupported(err)
			a.submit(func() {
				a.git.diffBusy = false
				if unsupported {
					a.applyGitCommitUnsupported(req.seq)
				} else {
					a.applyGitCommitResult(req.seq, d, msg)
				}
				if a.git.diffPending {
					a.git.diffPending = false
					a.startGitDiffLoad()
				}
			})
			return
		}
		var res host.FileDiffResult
		var err error
		if req.allChanges {
			res, err = gitHost.WorktreeDiff(ctx, ref, req.repo, req.context)
		} else {
			res, err = gitHost.FileDiff(ctx, ref, req.repo, host.Entry(req.entry), req.context)
		}
		fd, msg := gitFileDiffFromHost(res, req.entry, err)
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

// remoteUnsupported reports that the host has no such method. It is the one
// per-method answer still handled quietly, for a host from before the
// interface version gate; an outdated host gets one upgrade prompt instead.
func remoteUnsupported(err error) bool {
	var protocolErr *remote.ProtocolError
	return errors.As(err, &protocolErr) && protocolErr.Code == "unsupported"
}

// applyGitCommitUnsupported clears a commit selection the host cannot serve,
// leaving the history a read-only list with a quiet reason instead of an
// error banner.
func (a *App) applyGitCommitUnsupported(seq int) {
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.selectedCommitRow = -1
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.diffLoading = false
	a.git.sections = nil
	a.git.commitNote = remoteCommitUnsupportedNote(a.git.remote.target.host)
}

// applyGitDiffResult installs a patch only when it belongs to the newest
// selection. Switching files, changing run and closing the panel each bump
// diffSeq, so their replies are dropped here.
func (a *App) applyGitDiffResult(seq int, fd git.FileDiff, errText string) {
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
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
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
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
// gitLogMax. The rows already shown stay until the new page arrives. A
// remote target pages the same way: the raised limit rides on the host's
// next git.status, and its single-flight slot and seq drop a stale page.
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
// already shown survive the read. A remote host sends its page with
// git.status, so the same read serves the larger limit.
func (a *App) loadGitLog() {
	if !a.git.open {
		return
	}
	if a.git.req.runID == "" {
		return
	}
	a.git.logSeq++
	a.git.logLoading = true
	a.git.logReq = gitLogRequest{
		seq:   a.git.logSeq,
		runID: a.git.req.runID,
		on:    a.git.req.on,
		cwd:   a.git.req.cwd,
		repo:  a.git.req.repo,
		limit: a.currentLogLimit(),
	}
	if _, _, ok := a.gitReadSource(a.git.logReq.runID, a.git.logReq.on, a.git.logReq.cwd, a.git.logReq.repo); !ok || a.git.logReq.runID == "" {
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
	gitHost, ref, ok := a.gitReadSource(req.runID, req.on, req.cwd, req.repo)
	if !ok || req.runID == "" {
		a.git.logPending = false
		a.git.logLoading = false
		return
	}

	a.git.logBusy = true
	a.git.logPending = false

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		res, err := gitHost.Status(ctx, ref, req.repo, req.limit)
		log := git.Log{}
		msg := ""
		if err != nil {
			msg = err.Error()
		} else {
			for _, commit := range res.Log {
				log.Commits = append(log.Commits, git.Commit{
					Hash:    commit.Hash,
					Short:   commit.Short,
					Subject: commit.Subject,
					Author:  commit.Author,
					Time:    commit.TimeMS / 1000,
				})
			}
			log.Truncated = res.LogTruncated
			msg = res.Error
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
	if seq != a.git.logSeq || !a.gitTargetCurrent(a.git.logReq.runID) {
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
	if fd.Truncated {
		// The transport kept only part of the whole-tree read. Say so once,
		// after the parts that did arrive, instead of ending on a silent cut.
		sections = append(sections, gitDiffSection{
			label:     "truncated",
			note:      "改动过多，部分内容未显示",
			truncated: true,
		})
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
		// The patch opens inline in the page's one scroll, so the viewer is
		// as high as its file instead of scrolling inside another scroll.
		section.state.FitContent = true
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

// newGitDiffState is one unified, wrapping viewer: an inline patch reads as
// one column at every inspector width, where a split view would leave each
// side narrow and unreadable.
func newGitDiffState() *editor.DiffState {
	return &editor.DiffState{
		Layout: editor.DiffUnified,
		Wrap:   true,
		Font:   ui.Font{Family: "monospace", Size: textSize(textCode, -0.5)},
		// The artboard's 20 DIP diff rhythm at this size.
		LineHeight: 1.74,
	}
}

// gitPanelHeader is the tool pane's one 36 DIP row: the branch and its
// ahead count, the change totals, Review, and the overflow that holds every
// action the old tab, action and summary rows carried. It lines up with the
// sidebar's window cell and the chat header.
func (a *App) gitPanelHeader(c *ui.Context) {
	// The remote tab follows the live link: a first sighting starts a read,
	// an offline link drops the claim, and a returning link reloads once.
	a.syncRemotePanels()
	t := c.Theme()
	st := a.git.data.Status
	width := a.inspectorWidth(c)
	entries := len(st.Entries)
	add, del := gitStatCounts(a.git.data.Stat.Text)
	ui.Row(c).Label("git panel header").FillWidth().MinWidth(0).Gap(5).
		Height(inspectorHeaderHeight).Padding(0, 10).AlignItems(ui.Center).
		Background(inspectorSurface(t)).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			a.gitBranchTrack(c)
			// The history page replaces the change count with the branch's
			// place against its upstream, both numbers even at zero, as the
			// design draws it.
			if st.Ahead > 0 || a.git.historyTab {
				ui.Text(c, "↑"+strconv.Itoa(st.Ahead)).Font("monospace").FontSize(textSize(textCode, -1.5)).
					TextColor(t.Success).SingleLine().Shrink(0)
			}
			if st.Behind > 0 || a.git.historyTab {
				ui.Text(c, "↓"+strconv.Itoa(st.Behind)).Font("monospace").FontSize(textSize(textCode, -1.5)).
					TextColor(t.TextMuted).SingleLine().Shrink(0)
			}
			if st.Truncated {
				ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Shrink(0).
					Tooltip("状态输出已截断")
			}
			if !a.gitCanWrite() {
				a.remoteReadOnlyBadge(c, "git remote read-only",
					"远端 host 当前只提供读取；暂存、提交、推送与 Review 在这里不可用")
			} else if width >= 240 {
				// The default 380 DIP pane has room for the totals; a narrow
				// pane keeps the branch and Review instead of clipping both.
				if entries > 0 && !a.git.historyTab {
					ui.Text(c, strconv.Itoa(entries)+" 文件").Font("monospace").FontSize(textSize(textCode, -1.5)).
						TextColor(t.TextMuted).SingleLine().Shrink(0).Tooltip("变更文件数")
				}
				if add != "" {
					ui.Text(c, "+"+add).Font("monospace").FontSize(textSize(textCode, -1.5)).
						TextColor(t.Success).SingleLine().Shrink(0)
				}
				if del != "" {
					ui.Text(c, "−"+del).Font("monospace").FontSize(textSize(textCode, -1.5)).
						TextColor(t.Danger).SingleLine().Shrink(0)
				}
			}
			if a.git.loading {
				a.spinner(c, "git", t.TextMuted)
			}
			ui.Spacer(c)
			a.gitReviewHeaderButton(c)
			a.gitOverflowButton(c)
		})
}

// gitStatCounts reads the additions and deletions from git's closing
// diffstat line. The file count comes from the status entries instead, so
// a truncated stat never makes the header's total smaller than the list.
func gitStatCounts(text string) (add, del string) {
	m := gitStatLine.FindStringSubmatch(gitStatSummary(text))
	if m == nil {
		return "", ""
	}
	return m[2], m[3]
}

// gitReviewHeaderButton is the header's one filled action. It hides while
// the review page is open, where the rail and the page's own return action
// take over, and on a paired host, whose panel has no snapshot to review.
func (a *App) gitReviewHeaderButton(c *ui.Context) {
	if a.git.review.open || !a.gitCanReview() {
		return
	}
	t := c.Theme()
	_, _, available := a.gitReviewOwner()
	tip := "审查当前选择的固定快照"
	b := ui.ButtonBase(c).Height(24).Padding(0, 9).Radius(6).
		Label("open git review").Tooltip(tip).Children(func() {
		ui.Text(c, "Review").FontSize(textSize(textInterface, -0.5)).TextColor(t.Background).SingleLine()
	})
	if !available {
		b.Opacity(0.35)
	} else {
		b.Background(t.Text)
		if b.Hovered() {
			b.Background(t.TextMuted)
		}
	}
	if b.Clicked() && available {
		a.openGitReview()
	}
}

// gitOverflowButton anchors the header's menu: every bulk action, history,
// sync, worktree switching and the pane's close live there now.
func (a *App) gitOverflowButton(c *ui.Context) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(24).Height(24).Radius(6).Center().
		Label("git overflow").Tooltip("更多 Git 操作")
	b.Children(func() {
		ui.Icon(c, iconMore).FontSize(13).TextColor(t.TextMuted)
	})
	if a.git.moreOpen || b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.git.moreOpen = !a.git.moreOpen
	}
	ui.Popover(c, b, &a.git.moreOpen, func() { a.gitMorePanel(c) })
}

// gitMorePanel is the header's overflow list. The first group is the old
// action row (now including commit, which had no other home), then history,
// sync and worktree, then refresh and close.
func (a *App) gitMorePanel(c *ui.Context) {
	t := c.Theme()
	busy := a.git.write.busy || a.git.branchSwitching
	staged := len(a.stagedGitEntries())
	ui.Scroll(c).MaxHeight(460).Children(func() {
		ui.Column(c).Width(230).Gap(1).Children(func() {
			if a.gitCanWrite() {
				commitTip := "提交已暂存的改动"
				if staged == 0 {
					commitTip = "先暂存改动"
				}
				a.gitMoreRow(c, iconCheck, "commit staged changes", "提交", commitTip,
					staged == 0 || busy, a.openGitCommit)
				a.gitMoreRow(c, iconPlus, "stage all changes", "全部暂存", "暂存工作区的全部改动",
					busy, a.stageAllGit)
				a.gitMoreRow(c, iconMinus, "unstage all changes", "全部取消暂存", "取消暂存全部已暂存改动",
					busy, a.unstageAllGit)
				a.gitMoreRow(c, iconDownload, "stash changes", "全部 stash",
					"把未提交的已跟踪改动收进 stash（不含未跟踪文件）", busy, a.openGitStashConfirm)
				hairline(c, t.Border, false)
			}
			a.gitMoreRow(c, iconClock, "git history", "历史", "查看提交历史", false, func() {
				a.git.historyTab = true
			})
			if a.gitCanWrite() {
				a.gitMoreRow(c, iconGitSync, "git sync fetch", "获取",
					"更新远程分支引用，不改动工作区", busy, a.startGitFetch)
				a.gitMoreRow(c, iconGitSync, "git sync pull", "拉取",
					"仅快进；分叉时需手动处理", busy, a.openGitPullConfirm)
				a.gitMoreRow(c, iconGitSync, "git sync push", "推送",
					gitPushHint(a), busy, a.openGitPushConfirm)
				a.gitMoreWorktrees(c, busy)
			}
			hairline(c, t.Border, false)
			a.gitMoreRow(c, iconRefresh, "refresh git", "刷新", "刷新 Git", a.git.loading,
				a.refreshGitPanel)
			a.gitMoreRow(c, iconEsc, "close git", "关闭检查器", "收起检查器", false,
				a.toggleGitPanel)
		})
	})
}

// gitPushHint names the upstream a push would land on.
func gitPushHint(a *App) string {
	if up := a.gitUpstreamName(); up != "" {
		return "推送到 " + up
	}
	return "未配置 upstream 时 git 会拒绝"
}

// gitMoreWorktrees lists the repository's worktrees in the overflow, with
// the current one checked, and the one way to create another.
func (a *App) gitMoreWorktrees(c *ui.Context, busy bool) {
	if len(a.git.data.Worktrees) == 0 {
		return
	}
	current, ok := a.currentWorktree()
	if !ok {
		return
	}
	t := c.Theme()
	for _, w := range a.git.data.Worktrees {
		w := w
		selected := samePath(w.Path, current.Path)
		label := "worktree " + w.Path
		ui.Row(c).FillWidth().Gap(1).AlignItems(ui.Center).Children(func() {
			b := ui.ButtonBase(c).Grow(1).MinWidth(0).Padding(6, 8).Radius(4).Gap(7).
				Label(label).Tooltip(w.Path).Disabled(selected || busy)
			b.Children(func() {
				if selected {
					ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent).
						Label("current worktree").Shrink(0)
				} else {
					ui.Box(c).Width(10).Shrink(0)
				}
				ui.Icon(c, iconFolder).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, worktreeName(w)).Font("monospace").FontSize(textSize(textCode, -0.5)).
					TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				if w.Branch != "" {
					ui.Text(c, w.Branch).Font("monospace").FontSize(textSize(textCode, -2)).
						TextColor(t.TextMuted).SingleLine().MaxWidth(90).Shrink(0)
				}
			})
			switch {
			case selected || busy:
				b.Opacity(0.5)
			case b.Hovered():
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() && !selected && !busy {
				a.git.moreOpen = false
				a.selectGitWorktree(w.Path)
			}
			// A linked, non-current worktree keeps its removal here, where the
			// old header selector used to hide it behind a hover.
			if !w.Main && !selected {
				gitRowAction(c, iconTrash, "remove worktree "+w.Path, "移除 worktree", busy, func() {
					a.git.moreOpen = false
					a.requestGitWorktreeRemove(w.Path)
				})
			}
		})
	}
	a.gitMoreRow(c, iconPlus, "new worktree", "新建 worktree",
		"新建一个 worktree 并切换过去", busy, a.openGitWorktreeCreate)
}

// gitMoreRow is one quiet row in the Git overflow. Choosing one closes the
// menu before the action runs so a dialog never opens under the popover.
func (a *App) gitMoreRow(c *ui.Context, ic *ui.SVG, label, text, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).FillWidth().Height(rowHeightList).Padding(0, 8).Radius(6).Gap(8).
		Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
	})
	switch {
	case disabled:
		b.Opacity(0.35)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && !disabled {
		a.git.moreOpen = false
		fn()
	}
}

// refreshGitPanel is the header's refresh: a remote tab rediscoveries and
// re-reads the host, while a local tab rescans the machine's repositories.
func (a *App) refreshGitPanel() {
	if a.chatIsRemote(a.active()) {
		// An explicit refresh is the recovery path for a discovery that
		// failed or timed out; the once-per-epoch rule still holds otherwise.
		a.resetRemoteGitRepositories()
		a.loadGit()
		return
	}
	a.refreshGitRepositories()
}

// gitBranchTrack is the header's branch line: the branch name as a
// drop-down when the local branch list loaded, then the upstream and
// ahead/behind text beside it. Without a list it stays one read-only line,
// so a failed branch read never removes the branch from the header.
func (a *App) gitBranchTrack(c *ui.Context) {
	t := c.Theme()
	st := a.git.data.Status
	if len(a.git.data.Branches) == 0 || a.gitBranchName() == "" {
		ui.RichText(c, gitTrackSpans(t, st)...).SingleLine().MinWidth(0).Shrink(1).
			MaxWidth(180).Tooltip(gitTrackText(st))
		return
	}
	a.gitBranchSelector(c)
}

// gitBranchSelector makes the branch name a drop-down of the local
// branches, the current one checked and in the accent. Choosing one runs
// git switch in the worktree the panel shows; while it runs the trigger is
// disabled and one small spinner stands beside it.
func (a *App) gitBranchSelector(c *ui.Context) {
	t := c.Theme()
	choice := a.gitBranchName()
	sel := ui.SelectBase(c, &choice)
	branchBusy := a.git.branchSwitching || a.git.write.busy
	trigger := sel.Trigger.Height(24).Padding(0, 6).Radius(6).Gap(4).MinWidth(0).Shrink(1).
		Label("git branch").Tooltip("切换分支").Disabled(branchBusy)
	trigger.Children(func() {
		ui.Text(c, a.gitBranchName()).Font("monospace").FontSize(textSize(textCode, -0.5)).
			TextColor(t.Text).SingleLine().MaxWidth(110).MinWidth(0)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if !branchBusy && trigger.Hovered() {
		trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, b := range a.git.data.Branches {
			item := sel.Item(b.Name).Padding(4, 6).Radius(4).
				Label("git branch option " + b.Name).Tooltip(branchTip(b))
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				if b.Current {
					ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent).
						Label("current branch").Shrink(0)
				} else {
					ui.Box(c).Width(12).Shrink(0)
				}
				nameColor := t.Text
				if b.Current {
					nameColor = t.Accent
				}
				ui.Text(c, b.Name).Font("monospace").FontSize(textSize(textCode, 0)).
					TextColor(nameColor).SingleLine().Grow(1)
				if b.Upstream != "" {
					ui.Text(c, b.Upstream).Font("monospace").FontSize(textSize(textCode, -1)).
						TextColor(t.TextMuted).SingleLine().MaxWidth(120)
				}
				if !b.Current {
					a.gitBranchDeleteAction(c, sel, b, item, branchBusy)
				}
			})
		}
		dialogRule(c)
		newBtn := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 6).Radius(4).Gap(6).
			Label("new branch").Tooltip("从当前 HEAD 新建分支并切换").Disabled(branchBusy)
		newBtn.Children(func() {
			ui.Icon(c, iconPlus).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "新建分支").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
		})
		switch {
		case branchBusy:
			newBtn.Opacity(0.35)
		case newBtn.Hovered():
			newBtn.Background(t.SurfaceHover)
		}
		if newBtn.Clicked() && !branchBusy {
			sel.SetOpen(false)
			a.openGitBranchCreate()
		}
	})
	if sel.Trigger.Changed() {
		a.switchGitBranch(choice)
	}
	if a.git.branchSwitching {
		a.spinner(c, "git-branch", t.TextMuted)
	}
}

// branchTip is one branch's tooltip: its name, and where it tracks.
func branchTip(b git.Branch) string {
	if b.Upstream == "" {
		return b.Name
	}
	return b.Name + " → " + b.Upstream
}

// gitBranchDeleteAction is one branch row's hover-revealed trash glyph. A
// branch checked out in any worktree cannot be deleted there, so its glyph
// stays disabled and the tooltip says why.
func (a *App) gitBranchDeleteAction(c *ui.Context, sel ui.SelectParts[string], b git.Branch, item ui.Element, busy bool) {
	checkedOut := a.gitBranchCheckedOut(b.Name)
	tip := "删除分支"
	if checkedOut {
		tip = "该分支已在 worktree 中检出"
	}
	actions := ui.Row(c).AlignItems(ui.Center).Gap(1).Shrink(0).Tooltip(tip)
	if !item.Hovered() && !busy {
		actions.Opacity(0)
	}
	actions.Children(func() {
		gitRowAction(c, iconTrash, "delete branch "+b.Name, tip, busy || checkedOut, func() {
			sel.SetOpen(false)
			a.requestGitBranchDelete(b.Name)
		})
	})
}

// gitBranchCheckedOut reports whether any worktree the panel knows has the
// branch checked out, which blocks its deletion.
func (a *App) gitBranchCheckedOut(name string) bool {
	if name == "" {
		return false
	}
	for _, w := range a.git.data.Worktrees {
		if w.Branch == name {
			return true
		}
	}
	return false
}

// gitWorktreeSelector switches the panel to another worktree of the same
// repository. It reads as a control, folder glyph, name and chevron in a
// bordered trigger, and shows whenever the worktree list loaded: its popup
// also hosts the new-worktree action, which a repository with one checkout
// still needs. A failed list hides it without touching the other sections.
func (a *App) gitWorktreeSelector(c *ui.Context) {
	worktrees := a.git.data.Worktrees
	if len(worktrees) == 0 {
		return
	}
	t := c.Theme()
	current, ok := a.currentWorktree()
	if !ok {
		return
	}
	busy := a.git.write.busy || a.git.branchSwitching
	choice := current.Path
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Height(26).Padding(0, 7).Radius(6).Gap(4).MinWidth(0).Shrink(1).
		Border(0.5, t.Border).Label("worktree").Tooltip("切换 worktree").
		Children(func() {
			ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			// The header shares its width with the branch and the actions;
			// a long directory name ellipsizes instead of crowding them out.
			ui.Text(c, worktreeName(current)).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(t.Text).SingleLine().MaxWidth(100).MinWidth(0)
			ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
		})
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, w := range worktrees {
			isCurrent := samePath(w.Path, current.Path)
			item := sel.Item(w.Path).Padding(4, 6).Radius(4).Tooltip(w.Path)
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				if isCurrent {
					ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent).
						Label("current worktree").Shrink(0)
				} else {
					ui.Box(c).Width(12).Shrink(0)
				}
				ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted).Shrink(0)
				nameColor := t.Text
				if isCurrent {
					nameColor = t.Accent
				}
				ui.Text(c, worktreeName(w)).Font("monospace").FontSize(textSize(textCode, 0)).
					TextColor(nameColor).SingleLine().Grow(1)
				if w.Branch != "" {
					// The branch each worktree has checked out, dim, so the
					// list says what a switch would land on.
					ui.Text(c, w.Branch).Font("monospace").FontSize(textSize(textCode, -1)).
						TextColor(t.TextMuted).SingleLine().MaxWidth(120)
				}
				if !w.Main && !isCurrent {
					a.gitWorktreeRemoveAction(c, sel, w, item, busy)
				}
			})
		}
		dialogRule(c)
		newBtn := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 6).Radius(4).Gap(6).
			Label("new worktree").Tooltip("新建一个 worktree 并切换过去").Disabled(busy)
		newBtn.Children(func() {
			ui.Icon(c, iconPlus).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "新建 worktree").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
		})
		switch {
		case busy:
			newBtn.Opacity(0.35)
		case newBtn.Hovered():
			newBtn.Background(t.SurfaceHover)
		}
		if newBtn.Clicked() && !busy {
			sel.SetOpen(false)
			a.openGitWorktreeCreate()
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
	if path == "" {
		return
	}
	if current, ok := a.currentWorktree(); ok && samePath(path, current.Path) {
		return
	}
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok {
			return
		}
		// A remote worktree's path is absolute on the host, so it becomes the
		// read's repository target; empty means the project's own checkout.
		if samePath(path, a.git.repositories.selected) || samePath(path, a.git.repositories.base.cwd) {
			path = ""
		}
		a.git.worktreePath = path
		a.git.worktreeID = remoteGitRunID(target)
		a.loadGit()
		return
	}
	base, ok := a.gitBaseTarget()
	if !ok {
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

// gitSyncControl is the header's one sync entry point: a compact trigger
// whose popup holds 获取, 拉取 and 推送 with what each does. The trigger is
// only the glyph and a chevron so the branch and worktree selectors keep
// their room at the panel's default width; the popup carries the names.
func (a *App) gitSyncControl(c *ui.Context) {
	t := c.Theme()
	_, targetOK := a.gitTarget()
	busy := a.git.write.busy || a.git.branchSwitching
	unavailable := busy || !targetOK || a.gitExec() == nil
	choice := ""
	sel := ui.SelectBaseOpen(c, &choice, &a.git.syncOpen)
	trigger := sel.Trigger.Height(26).Padding(0, 5).Radius(6).Gap(3).Shrink(0).
		Label("git sync").Tooltip("同步（获取 / 拉取 / 推送）").Disabled(unavailable)
	trigger.Children(func() {
		ui.Icon(c, iconGitSync).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	switch {
	case unavailable:
		trigger.Opacity(0.35)
	case trigger.Hovered():
		trigger.Background(t.SurfaceHover)
	}
	if a.git.syncBusy != "" {
		a.spinner(c, "git-sync-running", t.TextMuted)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, action := range gitSyncActions(a) {
			item := sel.Item(action.kind).Padding(5, 7).Radius(4).
				Label("git sync " + action.kind).Tooltip(action.hint).Disabled(busy)
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			if busy {
				item.Opacity(0.35)
			}
			item.Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, action.title).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
					ui.Text(c, action.hint).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
						SingleLine().MaxWidth(240)
				})
				if a.git.syncBusy == action.kind {
					a.spinner(c, "git-sync-"+action.kind, t.TextMuted)
				}
			})
		}
	})
	if sel.Trigger.Changed() {
		sel.SetOpen(false)
		switch choice {
		case gitSyncFetch:
			a.startGitFetch()
		case gitSyncPull:
			a.openGitPullConfirm()
		case gitSyncPush:
			a.openGitPushConfirm()
		}
	}
}

// gitSyncAction is one row of the sync popup: its kind, the name a person
// reads, and one line saying what it does to the working tree.
type gitSyncAction struct {
	kind, title, hint string
}

// gitSyncActions describes the popup's three rows. Push names the upstream
// the branch tracks, so the row says where the commits would go.
func gitSyncActions(a *App) []gitSyncAction {
	pushHint := "未配置 upstream 时 git 会拒绝"
	if up := a.gitUpstreamName(); up != "" {
		pushHint = "推送到 " + up
	}
	return []gitSyncAction{
		{kind: gitSyncFetch, title: "获取", hint: "更新远程分支引用，不改动工作区"},
		{kind: gitSyncPull, title: "拉取", hint: "仅快进；分叉时需手动处理"},
		{kind: gitSyncPush, title: "推送", hint: pushHint},
	}
}

// gitUpstreamName is the upstream the current branch tracks, from the
// status first and the loaded branch list when the status did not carry it.
func (a *App) gitUpstreamName() string {
	if up := a.git.data.Status.Upstream; up != "" {
		return up
	}
	for _, b := range a.git.data.Branches {
		if b.Current {
			return b.Upstream
		}
	}
	return ""
}

// startGitFetch runs git fetch directly: nothing in the working tree moves,
// so it needs no confirmation. Success reloads the panel, which is what
// updates ahead/behind and the branch list.
func (a *App) startGitFetch() {
	a.runGitSync(gitSyncFetch, host.WriteOp{Kind: host.WriteFetch}, func(ctx context.Context, repo *git.Repo) error {
		return repo.Fetch(ctx)
	})
}

// openGitPullConfirm asks before the working tree is updated from upstream.
func (a *App) openGitPullConfirm() {
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if _, ok := a.gitTarget(); !ok {
		return
	}
	a.git.pullConfirm = true
}

// openGitPushConfirm asks before the branch leaves for its upstream.
func (a *App) openGitPushConfirm() {
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if _, ok := a.gitTarget(); !ok {
		return
	}
	a.git.pushConfirm = true
}

// confirmGitPull runs git pull --ff-only, so a diverged branch is refused
// instead of leaving a merge in progress. git's stderr stays in the notice.
func (a *App) confirmGitPull() {
	if !a.git.pullConfirm || a.git.write.busy {
		return
	}
	a.git.pullConfirm = false
	a.runGitSync(gitSyncPull, host.WriteOp{Kind: host.WritePull}, func(ctx context.Context, repo *git.Repo) error {
		return repo.Pull(ctx)
	})
}

// confirmGitPush runs git push. A branch without an upstream is refused by
// git itself; its stderr is what the notice shows.
func (a *App) confirmGitPush() {
	if !a.git.pushConfirm || a.git.write.busy {
		return
	}
	a.git.pushConfirm = false
	a.runGitSync(gitSyncPush, host.WriteOp{Kind: host.WritePush}, func(ctx context.Context, repo *git.Repo) error {
		return repo.Push(ctx)
	})
}

// runGitSync runs one network write through the panel's write machine and
// marks which action is in flight, so its popup row can say so. The target
// and client are checked here because runGitWrite would refuse silently and
// never call done, leaving the marker set; a remote target needs the live
// link instead of a local client.
func (a *App) runGitSync(action string, op host.WriteOp, run func(context.Context, *git.Repo) error) {
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if _, ok := a.gitTarget(); !ok {
		return
	}
	if !a.chatIsRemote(a.active()) && a.gitExec() == nil {
		return
	}
	a.git.syncBusy = action
	a.runGitWrite(op, run, true, func(string) {
		if a.git.syncBusy == action {
			a.git.syncBusy = ""
		}
	})
}

// gitWorktreeRemoveAction is one worktree row's hover-revealed trash glyph.
// The main and the current worktree never offer it: neither can be removed
// while the panel lives in one of them.
func (a *App) gitWorktreeRemoveAction(c *ui.Context, sel ui.SelectParts[string], w git.Worktree, item ui.Element, busy bool) {
	actions := ui.Row(c).AlignItems(ui.Center).Gap(1).Shrink(0).Tooltip("移除 worktree")
	if !item.Hovered() && !busy {
		actions.Opacity(0)
	}
	actions.Children(func() {
		gitRowAction(c, iconTrash, "remove worktree "+w.Path, "移除 worktree", busy, func() {
			sel.SetOpen(false)
			a.requestGitWorktreeRemove(w.Path)
		})
	})
}

// gitNewBranchChoice is the worktree dialog's branch choice that means "type
// a new branch name"; no branch can be named with a leading NUL.
const gitNewBranchChoice = "\x00new"

// gitWorktreePathFor derives a new worktree's directory beside the base
// repository: its parent, the repository's name, and the branch with each
// slash turned into a dash. The path is never typed by hand.
func gitWorktreePathFor(base, branch string) string {
	base, branch = strings.TrimSpace(base), strings.TrimSpace(branch)
	if base == "" || branch == "" {
		return ""
	}
	clean := filepath.Clean(base)
	name := filepath.Base(clean) + "-" + strings.ReplaceAll(branch, "/", "-")
	return filepath.Join(filepath.Dir(clean), name)
}

// gitAvailableWorktreeBranches lists the local branches no existing
// worktree has checked out: the ones a new worktree can take without first
// detaching another checkout.
func (a *App) gitAvailableWorktreeBranches() []git.Branch {
	taken := make(map[string]bool, len(a.git.data.Worktrees))
	for _, w := range a.git.data.Worktrees {
		if w.Branch != "" {
			taken[w.Branch] = true
		}
	}
	var available []git.Branch
	for _, b := range a.git.data.Branches {
		if !taken[b.Name] {
			available = append(available, b)
		}
	}
	return available
}

// gitBranchName is the header's branch text: the status branch, or the
// current entry of the branch list when the status did not load.
func (a *App) gitBranchName() string {
	if st := a.git.data.Status; st.Branch != "" {
		return st.Branch
	}
	for _, b := range a.git.data.Branches {
		if b.Current {
			return b.Name
		}
	}
	return ""
}

// switchGitBranch runs git switch in the panel's current target, the
// worktree it shows, then reads the panel again so the header, the change
// list and the worktree list follow the new branch. A failure keeps every
// section as it was and puts git's stderr in the notice under the header. A
// remote target switches on its host through git.write.
func (a *App) switchGitBranch(name string) {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || name == "" || a.git.branchSwitching || a.git.write.busy {
		return
	}
	if name == a.gitBranchName() {
		return
	}
	target, ok := a.gitWriteTarget()
	if !ok {
		return
	}
	remote := a.chatIsRemote(a.active())
	var client execCaller
	if !remote {
		client = a.gitExec()
		if client == nil {
			return
		}
	}
	a.git.branchSeq++
	seq := a.git.branchSeq
	a.git.branchSwitching = true
	a.git.actionErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		msg := ""
		if remote {
			msg = a.runRemoteGitWrite(ctx, target, host.WriteOp{Kind: host.WriteSwitchBranch, Name: name})
		} else {
			repo := git.New(hcGitRunner{exec: client, timeout: gitExecTimeout}, target.on, target.cwd)
			if err := repo.SwitchBranch(ctx, name); err != nil {
				msg = err.Error()
			}
		}
		a.submit(func() {
			if seq != a.git.branchSeq {
				return
			}
			a.git.branchSwitching = false
			if msg != "" {
				a.git.actionErr = msg
				return
			}
			a.clearGitSelection()
			a.loadGit()
		})
	}()
}

// openGitBranchCreate opens the new branch dialog. It is reachable from the
// branch popup's foot while no other write runs.
func (a *App) openGitBranchCreate() {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	a.git.branchCreateOpen = true
	a.git.branchCreateName = ""
	a.git.branchCreateErr = ""
}

// submitGitBranchCreate creates the trimmed name from HEAD and switches to
// it with git switch -c in the working tree the panel shows. A failure keeps
// the dialog open with git's stderr inside it; a success closes it and lets
// the write's own reload carry the new branch into the header and the lists.
func (a *App) submitGitBranchCreate() {
	name := strings.TrimSpace(a.git.branchCreateName)
	if !a.git.branchCreateOpen || name == "" || a.git.write.busy {
		return
	}
	a.git.branchCreateErr = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteCreateBranch, Name: name},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.CreateBranch(ctx, name)
		}, false, func(errText string) {
			if errText != "" {
				a.git.branchCreateErr = errText
				a.git.branchCreateOpen = true
				return
			}
			a.git.branchCreateOpen = false
			a.git.branchCreateName = ""
		})
}

// requestGitBranchDelete asks before a local branch leaves. The current
// branch and one checked out in any worktree are never offered: neither can
// be deleted from here.
func (a *App) requestGitBranchDelete(name string) {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || name == "" || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if name == a.gitBranchName() || a.gitBranchCheckedOut(name) {
		return
	}
	a.git.branchDeleteOpen = true
	a.git.branchDeleteName = name
	a.git.branchDeleteErr = ""
	a.git.branchDeleteForce = false
	a.git.branchDeleteNoForce = false
}

// confirmGitBranchDelete runs git branch -d, or -D when force. A refusal
// keeps the dialog open with git's stderr; an unmerged branch then offers
// the forced question, while a branch checked out elsewhere never does,
// since -D cannot remove it either.
func (a *App) confirmGitBranchDelete(force bool) {
	name := strings.TrimSpace(a.git.branchDeleteName)
	if !a.git.branchDeleteOpen || name == "" || a.git.write.busy {
		return
	}
	if force && (!a.git.branchDeleteForce || a.git.branchDeleteNoForce) {
		return
	}
	a.git.branchDeleteErr = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteDeleteBranch, Name: name, Force: force},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.DeleteBranch(ctx, name, force)
		}, false, func(errText string) {
			if errText != "" {
				a.git.branchDeleteErr = errText
				a.git.branchDeleteOpen = true
				if !force && (a.gitBranchCheckedOut(name) ||
					strings.Contains(strings.ToLower(errText), "checked out")) {
					a.git.branchDeleteNoForce = true
					a.git.branchDeleteForce = false
				}
				return
			}
			a.git.branchDeleteOpen = false
			a.git.branchDeleteName = ""
			a.git.branchDeleteErr = ""
			a.git.branchDeleteForce = false
			a.git.branchDeleteNoForce = false
		})
}

// openGitWorktreeCreate opens the new worktree dialog on a fresh form: a new
// branch, whose name the person types, and a path derived from it.
func (a *App) openGitWorktreeCreate() {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	a.git.worktreeCreateOpen = true
	a.git.worktreeCreateChoice = gitNewBranchChoice
	a.git.worktreeCreateName = ""
	a.git.worktreeCreateErr = ""
}

// submitGitWorktreeCreate runs git worktree add for the chosen branch, or
// -b for a new one, at the derived path. A failure keeps the dialog open
// with git's stderr inside it; a success closes it, clears the patch
// selection and moves the panel onto the new worktree.
func (a *App) submitGitWorktreeCreate() {
	if !a.git.worktreeCreateOpen || a.git.write.busy {
		return
	}
	create := a.git.worktreeCreateChoice == gitNewBranchChoice
	branch := strings.TrimSpace(a.git.worktreeCreateName)
	if !create {
		branch = strings.TrimSpace(a.git.worktreeCreateChoice)
	}
	if branch == "" {
		return
	}
	base, ok := a.gitBaseTarget()
	if a.chatIsRemote(a.active()) {
		// A remote panel derives the path from the host's repository root;
		// the host then confines it to the project, as every write is.
		base, ok = a.gitWriteTarget()
	}
	if !ok {
		return
	}
	path := gitWorktreePathFor(base.cwd, branch)
	if path == "" {
		return
	}
	a.git.worktreeCreateErr = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteAddWorktree, Name: branch, Worktree: path, Create: create},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.AddWorktree(ctx, path, branch, create)
		}, false, func(errText string) {
			if errText != "" {
				a.git.worktreeCreateErr = errText
				a.git.worktreeCreateOpen = true
				return
			}
			a.git.worktreeCreateOpen = false
			a.clearGitSelection()
			a.selectGitWorktree(path)
		})
}

// requestGitWorktreeRemove asks before a linked worktree leaves. The main
// worktree and the one the panel shows are never offered.
func (a *App) requestGitWorktreeRemove(path string) {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || path == "" || a.git.write.busy || a.git.branchSwitching {
		return
	}
	current, _ := a.currentWorktree()
	for _, w := range a.git.data.Worktrees {
		if !samePath(w.Path, path) {
			continue
		}
		if w.Main || samePath(w.Path, current.Path) {
			return
		}
		a.git.worktreeRemoveOpen = true
		a.git.worktreeRemovePath = path
		a.git.worktreeRemoveErr = ""
		a.git.worktreeRemoveForce = false
		return
	}
}

// confirmGitWorktreeRemove runs git worktree remove, with --force in the
// second question. A refusal keeps the dialog open with git's stderr and
// offers the forced question, since uncommitted changes are the usual
// reason a removal is refused.
func (a *App) confirmGitWorktreeRemove(force bool) {
	path := strings.TrimSpace(a.git.worktreeRemovePath)
	if !a.git.worktreeRemoveOpen || path == "" || a.git.write.busy {
		return
	}
	if force && !a.git.worktreeRemoveForce {
		return
	}
	a.git.worktreeRemoveErr = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteRemoveWorktree, Worktree: path, Force: force},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.RemoveWorktree(ctx, path, force)
		}, false, func(errText string) {
			if errText != "" {
				a.git.worktreeRemoveErr = errText
				a.git.worktreeRemoveOpen = true
				return
			}
			a.git.worktreeRemoveOpen = false
			a.git.worktreeRemovePath = ""
			a.git.worktreeRemoveErr = ""
			a.git.worktreeRemoveForce = false
		})
}

// resetGitWrite drops a write reply still in flight and every write view
// that belongs to the target being left. A write already sent keeps
// running; its reply carries an older seq and is ignored.
func (a *App) resetGitWrite() {
	a.git.write.seq++
	a.git.write.busy = false
	a.git.write.err = ""
	a.git.syncOpen = false
	a.git.syncBusy = ""
	a.git.pullConfirm = false
	a.git.pushConfirm = false
	a.git.commitOpen = false
	a.git.commitMessage = ""
	a.git.commitErr = ""
	a.git.stashConfirm = false
	a.git.discardConfirm = false
	a.git.discardPath = ""
	a.git.branchCreateOpen = false
	a.git.branchCreateName = ""
	a.git.branchCreateErr = ""
	a.git.branchDeleteOpen = false
	a.git.branchDeleteName = ""
	a.git.branchDeleteErr = ""
	a.git.branchDeleteForce = false
	a.git.branchDeleteNoForce = false
	a.git.worktreeCreateOpen = false
	a.git.worktreeCreateChoice = ""
	a.git.worktreeCreateName = ""
	a.git.worktreeCreateErr = ""
	a.git.worktreeRemoveOpen = false
	a.git.worktreeRemovePath = ""
	a.git.worktreeRemoveErr = ""
	a.git.worktreeRemoveForce = false
}

// runGitWrite runs one write on the panel's current target, then reloads
// status, stat and log when it succeeds. A remote chat's write crosses the
// live link through host.Git.Write; a local one runs git on this machine
// exactly as the panel always has. One write runs at a time; a second call
// while busy is ignored, and a branch switch is not started over one either.
// The reply is dropped when another target, close or write superseded it. A
// failure keeps git's stderr in the notice when noticeErr is set; a dialog
// that owns its error passes false and shows the callback's text itself.
func (a *App) runGitWrite(op host.WriteOp, run func(context.Context, *git.Repo) error, noticeErr bool, done func(errText string)) {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	target, ok := a.gitWriteTarget()
	if !ok {
		return
	}
	remote := a.chatIsRemote(a.active())
	var client execCaller
	if !remote {
		client = a.gitExec()
		if client == nil {
			return
		}
	}
	a.git.write.seq++
	seq := a.git.write.seq
	a.git.write.busy = true
	a.git.write.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		msg := ""
		if remote {
			msg = a.runRemoteGitWrite(ctx, target, op)
		} else {
			repo := git.New(hcGitRunner{exec: client, timeout: gitExecTimeout}, target.on, target.cwd)
			if err := run(ctx, repo); err != nil {
				msg = err.Error()
			}
		}
		a.submit(func() {
			if seq != a.git.write.seq {
				return
			}
			a.git.write.busy = false
			if msg != "" {
				if noticeErr {
					a.git.write.err = msg
				}
			} else {
				a.loadGit()
			}
			if done != nil {
				done(msg)
			}
		})
	}()
}

// stagedGitEntries lists the status entries with an index change: what a
// commit would include and the paths its dialog names.
func (a *App) stagedGitEntries() []git.Entry {
	var staged []git.Entry
	for _, e := range a.git.data.Status.Entries {
		if gitEntryStaged(e) {
			staged = append(staged, e)
		}
	}
	return staged
}

// stageGitPath stages one file, or its deletion, in the worktree the panel
// shows. Staging is reversible, so it runs without a confirmation.
func (a *App) stageGitPath(path string) {
	if path == "" {
		return
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteStage, Path: path},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Stage(ctx, path)
		}, true, nil)
}

// unstageGitPath moves one file's changes back out of the index, with git's
// unborn-branch fallback handled by the data layer.
func (a *App) unstageGitPath(path string) {
	if path == "" {
		return
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteUnstage, Path: path},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Unstage(ctx, path)
		}, true, nil)
}

// stageAllGit stages the whole working tree, deletions included.
func (a *App) stageAllGit() {
	a.runGitWrite(host.WriteOp{Kind: host.WriteStageAll},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.StageAll(ctx)
		}, true, nil)
}

// unstageAllGit unstages everything that is staged.
func (a *App) unstageAllGit() {
	a.runGitWrite(host.WriteOp{Kind: host.WriteUnstageAll},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.UnstageAll(ctx)
		}, true, nil)
}

// openGitCommit opens the commit dialog only when something is staged; the
// header button is disabled in that case too, so 先暂存改动 is the answer.
func (a *App) openGitCommit() {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching || len(a.stagedGitEntries()) == 0 {
		return
	}
	a.git.commitOpen = true
	a.git.commitErr = ""
}

// submitGitCommit is the dialog's confirmation: a trimmed message, a
// non-empty index, and git commit -m in the current worktree. A failure
// keeps the dialog open with git's stderr inside it.
func (a *App) submitGitCommit() {
	message := strings.TrimSpace(a.git.commitMessage)
	if !a.git.commitOpen || message == "" || a.git.write.busy || len(a.stagedGitEntries()) == 0 {
		return
	}
	a.git.commitErr = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteCommit, Message: message},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Commit(ctx, message)
		}, false, func(errText string) {
			if errText != "" {
				// The dialog stays the failure's home, even if a cancel closed
				// it while the commit ran.
				a.git.commitErr = errText
				a.git.commitOpen = true
				return
			}
			a.git.commitOpen = false
			a.git.commitMessage = ""
		})
}

// openGitStashConfirm asks before the tracked working-tree changes leave
// for the stash.
func (a *App) openGitStashConfirm() {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	a.git.stashConfirm = true
}

// confirmGitStash runs the safe stash, named with the local time so the
// entry says where it came from. Untracked files stay in the worktree.
func (a *App) confirmGitStash() {
	if !a.git.stashConfirm || a.git.write.busy {
		return
	}
	message := "jijm: " + time.Now().Format("2006-01-02 15:04:05")
	a.git.stashConfirm = false
	a.runGitWrite(host.WriteOp{Kind: host.WriteStash, Message: message},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Stash(ctx, message)
		}, true, nil)
}

// requestGitDiscard asks before one tracked file's working-tree content is
// restored. Untracked files have no such content to restore, so they never
// reach the question.
func (a *App) requestGitDiscard(path string) {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || path == "" || a.git.write.busy || a.git.branchSwitching {
		return
	}
	for _, e := range a.git.data.Status.Entries {
		if e.Path == path && gitEntryDiscardable(e) {
			a.git.discardPath = path
			a.git.discardConfirm = true
			return
		}
	}
}

// confirmGitDiscard restores one path from the index, leaving staged
// content alone. When the file was the open selection its patch is cleared
// after the reload, since the content it showed is gone.
func (a *App) confirmGitDiscard() {
	path := a.git.discardPath
	if !a.git.discardConfirm || path == "" || a.git.write.busy {
		return
	}
	a.git.discardConfirm = false
	a.git.discardPath = ""
	a.runGitWrite(host.WriteOp{Kind: host.WriteDiscard, Path: path},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Discard(ctx, path)
		}, true, func(errText string) {
			if errText != "" || a.git.selectedPath != path {
				return
			}
			a.git.selectedPath = ""
			a.git.selectedRow = -1
			a.clearGitDiff()
		})
}

// gitCommitDialog is the commit's compact native dialog: the staged paths,
// the message, and the one confirmation that runs git commit. Its failure
// stays here, in git's own words, so the message and the list stay in view.
func (a *App) gitCommitDialog(c *ui.Context) {
	if !a.git.commitOpen {
		return
	}
	t := c.Theme()
	staged := a.stagedGitEntries()
	ui.DialogBase(c, &a.git.commitOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(400), w-32)).MaxHeight(min(float32(440), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git commit dialog")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconGit).FontSize(15).TextColor(t.TextMuted)
				ui.Text(c, "提交已暂存的改动").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
				iconButton(c, iconEsc, "close commit dialog", "关闭", false, func() {
					a.git.commitOpen = false
				})
			})
			dialogRule(c)
			ui.Text(c, strconv.Itoa(len(staged))+" 个已暂存文件").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).SingleLine()
			ui.Scroll(c).FillWidth().MaxHeight(120).Shrink(0).Label("git commit files").
				Children(func() {
					ui.Column(c).FillWidth().Gap(1).Children(func() {
						for _, e := range staged {
							ui.Text(c, e.Path).Font("monospace").FontSize(textSize(textCode, -0.5)).
								TextColor(t.Text).SingleLine().FillWidth().Tooltip(e.Path)
						}
					})
				})
			ui.Text(c, "提交信息").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Radius(6).
				Background(raisedSurface(t)).Label("git commit message field").Children(func() {
				in := ui.TextInputBase(c, &a.git.commitMessage).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, 0)).TextColor(t.Text).Label("commit message").
					Placeholder("提交信息").AutoFocus()
				if in.Changed() && a.git.commitErr != "" {
					a.git.commitErr = ""
				}
				if in.Submitted() {
					a.submitGitCommit()
				}
			})
			if a.git.commitErr != "" {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					for _, line := range strings.Split(strings.TrimRight(a.git.commitErr, "\n"), "\n") {
						ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
							TextColor(t.Danger).Selectable().FillWidth()
					}
				})
			}
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git commit", "关闭并保留信息",
					false, func() { a.git.commitOpen = false })
				actionButton(c, actionPrimary, "提交", "confirm git commit", "提交已暂存的改动",
					strings.TrimSpace(a.git.commitMessage) == "" || a.git.write.busy,
					a.submitGitCommit)
			})
		})
	})
}

// gitStashConfirmDialog asks before the tracked changes leave the worktree.
// The question says which files it does not take, so the answer is never a
// surprise about an untracked file.
func (a *App) gitStashConfirmDialog(c *ui.Context) {
	if !a.git.stashConfirm {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &a.git.stashConfirm, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(380), w-32)).MaxHeight(min(float32(260), h-32)).
			Padding(18).Gap(12).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git stash confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
				ui.Text(c, "收进 stash？").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			ui.Text(c, "把当前未提交的已跟踪改动收进 stash？未跟踪文件不会包含在内。").
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git stash", "保留工作区",
					false, func() { a.git.stashConfirm = false }).AutoFocus()
				actionButton(c, actionPrimary, "收进 stash", "confirm git stash",
					"git stash push，不含未跟踪文件", a.git.write.busy, a.confirmGitStash)
			})
		})
	})
}

// gitDiscardConfirmDialog names the one file whose working-tree changes
// would be restored away, and says plainly that nothing brings them back.
func (a *App) gitDiscardConfirmDialog(c *ui.Context) {
	if !a.git.discardConfirm {
		return
	}
	path := a.git.discardPath
	t := c.Theme()
	ui.DialogBase(c, &a.git.discardConfirm, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(400), w-32)).MaxHeight(min(float32(280), h-32)).
			Padding(18).Gap(12).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git discard confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
				ui.Text(c, "丢弃未暂存的修改？").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			ui.Text(c, path).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
				Selectable().FillWidth().Tooltip(path)
			ui.Text(c, "将丢弃该文件在工作区中的修改，已暂存的内容不受影响。此操作无法撤销。").
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git discard", "保留修改",
					false, func() {
						a.git.discardConfirm = false
						a.git.discardPath = ""
					}).AutoFocus()
				actionButton(c, actionDanger, "丢弃", "confirm git discard",
					"丢弃该文件未暂存的修改", a.git.write.busy, a.confirmGitDiscard)
			})
		})
	})
}

// gitPullConfirmDialog asks before the branch's working tree is updated
// from upstream. The copy says the fast-forward-only rule, so a diverged
// branch's refusal is not a surprise.
func (a *App) gitPullConfirmDialog(c *ui.Context) {
	if !a.git.pullConfirm {
		return
	}
	t := c.Theme()
	branch := a.gitBranchName()
	ui.DialogBase(c, &a.git.pullConfirm, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(420), w-32)).MaxHeight(min(float32(280), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git pull confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconGitSync).FontSize(14).TextColor(t.TextMuted)
				ui.Text(c, "拉取当前分支？").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			if branch != "" {
				ui.Text(c, branch).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
					Selectable().FillWidth().Tooltip(branch)
			}
			ui.Text(c, "拉取会更新当前分支的工作区。").FontSize(textSize(textInterface, 0)).
				TextColor(t.TextMuted).FillWidth()
			ui.Text(c, "仅快进，分叉时需手动处理。").FontSize(textSize(textInterface, 0)).
				TextColor(t.TextMuted).FillWidth().Tooltip("git pull --ff-only")
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git pull", "保留工作区",
					false, func() { a.git.pullConfirm = false }).AutoFocus()
				actionButton(c, actionPrimary, "拉取", "confirm git pull",
					"git pull --ff-only，仅快进", a.git.write.busy, a.confirmGitPull)
			})
		})
	})
}

// gitPushConfirmDialog names the branch and the upstream it would publish
// to. A branch with no upstream keeps the action enabled: git refuses it
// and its own stderr is the answer.
func (a *App) gitPushConfirmDialog(c *ui.Context) {
	if !a.git.pushConfirm {
		return
	}
	t := c.Theme()
	branch, upstream := a.gitBranchName(), a.gitUpstreamName()
	ui.DialogBase(c, &a.git.pushConfirm, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(420), w-32)).MaxHeight(min(float32(280), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git push confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconGitSync).FontSize(14).TextColor(t.TextMuted)
				ui.Text(c, "推送当前分支？").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			if branch != "" {
				ui.Text(c, branch).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
					Selectable().FillWidth().Tooltip(branch)
			}
			if upstream != "" {
				ui.Text(c, "推送到 "+upstream).Font("monospace").FontSize(textSize(textCode, 0)).
					TextColor(t.Text).Selectable().FillWidth().Tooltip(upstream)
			} else {
				ui.Text(c, "当前分支没有 upstream，git 会拒绝并给出提示。").FontSize(textSize(textInterface, 0)).
					TextColor(t.TextMuted).FillWidth()
			}
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git push", "不推送",
					false, func() { a.git.pushConfirm = false }).AutoFocus()
				actionButton(c, actionPrimary, "推送", "confirm git push",
					"git push 到该分支的 upstream", a.git.write.busy, a.confirmGitPush)
			})
		})
	})
}

// gitWriteErrorLines shows a failed dialog write's git stderr verbatim,
// one selectable mono line each, as the notice does.
func gitWriteErrorLines(c *ui.Context, text string) {
	if text == "" {
		return
	}
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(1).Children(func() {
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(t.Danger).Selectable().FillWidth()
		}
	})
}

// gitBranchCreateDialog is the new branch form: one name, and the one
// confirmation that creates it from HEAD and switches to it. git's refusal
// stays here, so the name stays in view for the fix.
func (a *App) gitBranchCreateDialog(c *ui.Context) {
	if !a.git.branchCreateOpen {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &a.git.branchCreateOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(400), w-32)).MaxHeight(min(float32(320), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git branch create dialog")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconGit).FontSize(15).TextColor(t.TextMuted)
				ui.Text(c, "新建分支").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
				iconButton(c, iconEsc, "close branch dialog", "关闭", false, func() {
					a.git.branchCreateOpen = false
				})
			})
			dialogRule(c)
			ui.Text(c, "从当前 HEAD 创建并切换。").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).SingleLine()
			ui.Text(c, "分支名称").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Radius(6).
				Background(raisedSurface(t)).Label("git branch name field").Children(func() {
				in := ui.TextInputBase(c, &a.git.branchCreateName).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, 0)).TextColor(t.Text).Label("branch name").
					Placeholder("例如 feat/relay-go").AutoFocus()
				if in.Changed() && a.git.branchCreateErr != "" {
					a.git.branchCreateErr = ""
				}
				if in.Submitted() {
					a.submitGitBranchCreate()
				}
			})
			gitWriteErrorLines(c, a.git.branchCreateErr)
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git branch create",
					"关闭并保留当前分支", false, func() {
						a.git.branchCreateOpen = false
					})
				actionButton(c, actionPrimary, "创建并切换", "confirm git branch create",
					"git switch -c <name>",
					strings.TrimSpace(a.git.branchCreateName) == "" || a.git.write.busy,
					a.submitGitBranchCreate)
			})
		})
	})
}

// gitBranchDeleteDialog names the one branch whose deletion it confirms.
// A refusal is git's own words; an unmerged branch then offers the forced
// question once more, and a branch checked out elsewhere offers no force.
func (a *App) gitBranchDeleteDialog(c *ui.Context) {
	if !a.git.branchDeleteOpen {
		return
	}
	t := c.Theme()
	name := a.git.branchDeleteName
	force := a.git.branchDeleteForce
	ui.DialogBase(c, &a.git.branchDeleteOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(400), w-32)).MaxHeight(min(float32(400), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git branch delete confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
				title := "删除分支？"
				if force {
					title = "强制删除分支？"
				}
				ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			ui.Text(c, name).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
				Selectable().FillWidth().Tooltip(name)
			if force {
				ui.Text(c, "未合并的提交会丢失，此操作无法撤销。").FontSize(textSize(textInterface, 0)).
					TextColor(t.Danger).FillWidth()
			} else {
				ui.Text(c, "git branch -d 只删除已合并的分支。").FontSize(textSize(textInterface, 0)).
					TextColor(t.TextMuted).FillWidth()
			}
			gitWriteErrorLines(c, a.git.branchDeleteErr)
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git branch delete",
					"保留分支", false, func() {
						a.git.branchDeleteOpen = false
						a.git.branchDeleteName = ""
						a.git.branchDeleteErr = ""
						a.git.branchDeleteForce = false
						a.git.branchDeleteNoForce = false
					}).AutoFocus()
				switch {
				case force:
					actionButton(c, actionDanger, "强制删除", "confirm force delete branch",
						"git branch -D，未合并的提交会丢失", a.git.write.busy,
						func() { a.confirmGitBranchDelete(true) })
				case a.git.branchDeleteErr != "" && !a.git.branchDeleteNoForce:
					actionButton(c, actionDanger, "强制删除", "force delete branch",
						"再确认一次后运行 git branch -D", a.git.write.busy, func() {
							a.git.branchDeleteForce = true
						})
				case a.git.branchDeleteErr != "":
					// Force cannot remove a branch checked out elsewhere.
				default:
					actionButton(c, actionDanger, "删除", "confirm delete branch",
						"git branch -d", a.git.write.busy,
						func() { a.confirmGitBranchDelete(false) })
				}
			})
		})
	})
}

// gitWorktreeCreateDialog builds a new worktree from an existing branch or a
// new one, with the path derived from the base repository and the branch and
// shown read-only, never typed.
func (a *App) gitWorktreeCreateDialog(c *ui.Context) {
	if !a.git.worktreeCreateOpen {
		return
	}
	t := c.Theme()
	create := a.git.worktreeCreateChoice == gitNewBranchChoice
	branch := strings.TrimSpace(a.git.worktreeCreateName)
	if !create {
		branch = strings.TrimSpace(a.git.worktreeCreateChoice)
	}
	base, _ := a.gitBaseTarget()
	path := gitWorktreePathFor(base.cwd, branch)
	ui.DialogBase(c, &a.git.worktreeCreateOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(460), w-32)).MaxHeight(min(float32(460), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git worktree create dialog")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconFolder).FontSize(14).TextColor(t.TextMuted)
				ui.Text(c, "新建 worktree").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
				iconButton(c, iconEsc, "close worktree dialog", "关闭", false, func() {
					a.git.worktreeCreateOpen = false
				})
			})
			dialogRule(c)
			ui.Text(c, "分支").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			sel := ui.SelectBase(c, &a.git.worktreeCreateChoice)
			trigger := sel.Trigger.FillWidth().Height(30).Padding(0, 8).Gap(6).
				AlignItems(ui.Center).BorderWidth(0.5).BorderColor(t.Border).Radius(6).
				Background(raisedSurface(t)).Label("worktree branch").
				Tooltip("选择已有分支，或新建一个分支")
			trigger.Children(func() {
				choice := a.git.worktreeCreateChoice
				text, mono := "新建分支", false
				if choice != gitNewBranchChoice {
					text, mono = choice, true
				}
				label := ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
				if mono {
					label.Font("monospace")
				}
				ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
			})
			if trigger.Hovered() {
				trigger.Background(t.SurfaceHover)
			}
			sel.Popup(func(popup ui.Element) {
				popup.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
				newItem := sel.Item(gitNewBranchChoice).Padding(4, 6).Radius(4).
					Label("worktree branch option new").Tooltip("输入一个新分支名称")
				if newItem.Highlighted() {
					newItem.Background(t.SurfaceHover)
				}
				newItem.Children(func() {
					ui.Icon(c, iconPlus).FontSize(10).TextColor(t.TextMuted).Shrink(0)
					ui.Text(c, "新建分支").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
				})
				for _, b := range a.gitAvailableWorktreeBranches() {
					item := sel.Item(b.Name).Padding(4, 6).Radius(4).
						Label("worktree branch option " + b.Name).Tooltip(branchTip(b))
					if item.Highlighted() {
						item.Background(t.SurfaceHover)
					}
					item.Children(func() {
						ui.Icon(c, iconGit).FontSize(10).TextColor(t.TextMuted).Shrink(0)
						ui.Text(c, b.Name).Font("monospace").FontSize(textSize(textCode, 0)).
							TextColor(t.Text).SingleLine().Grow(1)
						if b.Upstream != "" {
							ui.Text(c, b.Upstream).Font("monospace").FontSize(textSize(textCode, -1)).
								TextColor(t.TextMuted).SingleLine().MaxWidth(120)
						}
					})
				}
			})
			if create {
				ui.Text(c, "新分支名称").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
				ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).
					BorderWidth(0.5).BorderColor(t.Border).Radius(6).
					Background(raisedSurface(t)).Label("worktree branch name field").Children(func() {
					in := ui.TextInputBase(c, &a.git.worktreeCreateName).Grow(1).MinWidth(0).
						FontSize(textSize(textInterface, 0)).TextColor(t.Text).Label("worktree branch name").
						Placeholder("例如 feat/relay-go").AutoFocus()
					if in.Changed() && a.git.worktreeCreateErr != "" {
						a.git.worktreeCreateErr = ""
					}
					if in.Submitted() {
						a.submitGitWorktreeCreate()
					}
				})
			}
			ui.Text(c, "路径").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			pathText, pathColor := path, t.Text
			if pathText == "" {
				pathText, pathColor = "输入分支名称后自动生成", t.TextMuted
			}
			ui.Text(c, pathText).Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(pathColor).
				Selectable().FillWidth().Tooltip("路径由仓库目录与分支名自动生成，不可编辑")
			gitWriteErrorLines(c, a.git.worktreeCreateErr)
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git worktree create",
					"关闭并保留仓库选择", false, func() {
						a.git.worktreeCreateOpen = false
					})
				actionButton(c, actionPrimary, "创建", "confirm git worktree create",
					"git worktree add", branch == "" || a.git.write.busy,
					a.submitGitWorktreeCreate)
			})
		})
	})
}

// gitWorktreeRemoveDialog names the worktree and its path, then confirms
// with git worktree remove. A refusal is git's own words, and the forced
// question warns that uncommitted changes will be lost.
func (a *App) gitWorktreeRemoveDialog(c *ui.Context) {
	if !a.git.worktreeRemoveOpen {
		return
	}
	t := c.Theme()
	path := a.git.worktreeRemovePath
	force := a.git.worktreeRemoveForce
	name := filepath.Base(filepath.Clean(path))
	ui.DialogBase(c, &a.git.worktreeRemoveOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(dialogScrim(t))
		panel.Width(min(float32(420), w-32)).MaxHeight(min(float32(400), h-32)).
			Padding(18).Gap(10).Radius(12).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("git worktree remove confirm")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
				title := "移除 worktree？"
				if force {
					title = "强制移除 worktree？"
				}
				ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, name).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
					SingleLine().Shrink(0).Tooltip(path)
			})
			ui.Text(c, path).Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(t.TextMuted).
				Selectable().FillWidth().Tooltip(path)
			if force {
				ui.Text(c, "未提交的改动会丢失，此操作无法撤销。").FontSize(textSize(textInterface, 0)).
					TextColor(t.Danger).FillWidth()
			} else {
				ui.Text(c, "该目录会被删除；未提交的改动会阻止移除。").FontSize(textSize(textInterface, 0)).
					TextColor(t.TextMuted).FillWidth()
			}
			gitWriteErrorLines(c, a.git.worktreeRemoveErr)
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel git worktree remove",
					"保留 worktree", false, func() {
						a.git.worktreeRemoveOpen = false
						a.git.worktreeRemovePath = ""
						a.git.worktreeRemoveErr = ""
						a.git.worktreeRemoveForce = false
					}).AutoFocus()
				switch {
				case force:
					actionButton(c, actionDanger, "强制移除", "confirm force remove worktree",
						"git worktree remove --force，未提交的改动会丢失", a.git.write.busy,
						func() { a.confirmGitWorktreeRemove(true) })
				case a.git.worktreeRemoveErr != "":
					actionButton(c, actionDanger, "强制移除", "force remove worktree",
						"再确认一次后运行 git worktree remove --force", a.git.write.busy,
						func() { a.git.worktreeRemoveForce = true })
				default:
					actionButton(c, actionDanger, "移除", "confirm remove worktree",
						"git worktree remove", a.git.write.busy,
						func() { a.confirmGitWorktreeRemove(false) })
				}
			})
		})
	})
}

// gitActionErr is the one failure the notice speaks for: a branch switch's,
// or a write's when no dialog keeps its own error.
func (a *App) gitActionErr() string {
	if a.git.actionErr != "" {
		return a.git.actionErr
	}
	return a.git.write.err
}

// gitActionNotice is the dismissible, full-width row under the header that
// keeps a failed branch switch's or write's git stderr verbatim. Dismissing
// it leaves the branch, the sections and the write state as they were.
func (a *App) gitActionNotice(c *ui.Context) {
	msg := a.gitActionErr()
	if msg == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Start).
		Background(t.Danger.Alpha(0.08)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label("git action error").Children(func() {
		ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger).Shrink(0)
		ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
			for _, line := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
				ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
					TextColor(t.Danger).Selectable().FillWidth()
			}
		})
		iconButton(c, iconEsc, "dismiss git action error", "关闭提示", false, func() {
			a.git.actionErr = ""
			a.git.write.err = ""
		}).Width(22).Height(22)
	})
}

func (a *App) gitPanelBody(c *ui.Context) {
	// The board's panel face is the window's background, not the softer
	// surface the shared inspector column paints behind its tabs. One
	// full-width page serves every inspector width: the change list and the
	// log open their patches in place instead of splitting the column.
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Background(inspectorSurface(c.Theme())).
		Label("git workspace").
		Children(func() {
			a.gitActionNotice(c)
			a.gitRepositorySelector(c)
			a.gitCommitDialog(c)
			a.gitStashConfirmDialog(c)
			a.gitDiscardConfirmDialog(c)
			a.gitPullConfirmDialog(c)
			a.gitPushConfirmDialog(c)
			a.gitBranchCreateDialog(c)
			a.gitBranchDeleteDialog(c)
			a.gitWorktreeCreateDialog(c)
			a.gitWorktreeRemoveDialog(c)
			a.syncGitReview()
			if a.git.review.open {
				a.gitReviewView(c)
				return
			}
			if a.gitHostNeedsUpgrade() {
				// One prompt for the whole panel: an older host is not probed
				// feature by feature.
				a.gitEmptyState(c, "host 版本过旧",
					"对方主机的 jijm 版本过旧，升级后才能使用 Git 面板")
				return
			}
			if a.gitHostMissingDomain() {
				// A same-version host that does not serve Git disables this
				// panel as a whole, with the reason, instead of degrading each
				// control separately.
				a.gitEmptyState(c, "该主机未提供 Git", "对方主机没有提供 Git 面板")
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
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text).Tooltip(hint)
		if hint != "" {
			ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Tooltip(hint)
		}
	})
}

func (a *App) gitLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
		a.spinner(c, "git loading", t.TextMuted)
		ui.Text(c, "正在读取 Git…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

// gitNarrowBody is the inspector's one body at every width: a full-width
// tab bar over the change list or the history page. The name is kept from
// the single-column body the panel used to fold into; no width splits it.
func (a *App) gitNarrowBody(c *ui.Context) {
	a.gitErrorText(c)
	if a.git.historyTab {
		a.gitLogView(c)
		return
	}
	a.gitChangesView(c)
}

// gitChangesActions is the changes page's header: the commit that moves the
// work forward, then the bulk staging controls and the stash. Bulk staging
// and stash are immediate or confirmed in their own dialog; only a commit
// needs a message.
func (a *App) gitChangesActions(c *ui.Context) {
	t := c.Theme()
	if !a.gitCanWrite() {
		// The host's hello is older than the write methods, so the whole
		// action band becomes one quiet read-only sentence.
		ui.Row(c).FillWidth().Height(32).Padding(0, 12).Gap(6).AlignItems(ui.Center).
			Background(t.Background).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
			Label("git remote read-only").
			Tooltip("远端 host 只提供读取；暂存、提交、stash 与同步在这里不可用").Children(func() {
			ui.Icon(c, iconLock).FontSize(11).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "远端 host 只读").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Grow(1)
		})
		return
	}
	staged := len(a.stagedGitEntries())
	busy := a.git.write.busy || a.git.branchSwitching
	commitTip := "提交已暂存的改动"
	if staged == 0 {
		commitTip = "先暂存改动"
	}
	// The inspector narrows to 280 DIP. The controls keep their names and
	// scroll sideways there instead of clipping the last one away.
	ui.ScrollHorizontal(c).FillWidth().Height(32).Label("git changes actions").
		Background(t.Background).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			ui.Row(c).Height(32).Padding(0, 10).Gap(2).AlignItems(ui.Center).Children(func() {
				a.gitHeaderButton(c, "提交", "commit staged changes", commitTip,
					staged == 0 || busy, true, a.openGitCommit)
				a.gitHeaderButton(c, "全部暂存", "stage all changes", "暂存工作区的全部改动",
					busy, false, a.stageAllGit)
				a.gitHeaderButton(c, "全部取消暂存", "unstage all changes", "取消暂存全部已暂存改动",
					busy, false, a.unstageAllGit)
				a.gitHeaderButton(c, "全部 stash", "stash changes",
					"把未提交的已跟踪改动收进 stash（不含未跟踪文件）", busy, false, a.openGitStashConfirm)
			})
		})
}

// gitHeaderButton is one text control in the changes header. A disabled
// button keeps its tip on an enabled wrapper, so 先暂存改动 is still readable
// while the commit is unavailable.
func (a *App) gitHeaderButton(c *ui.Context, text, label, tip string, disabled, bordered bool, fn func()) ui.Element {
	t := c.Theme()
	var row ui.Element
	row = ui.Row(c).AlignItems(ui.Center).Shrink(0).Tooltip(tip).Children(func() {
		b := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(6).Label(label).Children(func() {
			ui.Text(c, text).FontSize(textSize(textInterface, 0)).SingleLine().TextColor(t.Text)
		})
		if bordered {
			b.BorderWidth(0.5).BorderColor(t.Border)
		}
		if disabled {
			b.Disabled(true).Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !disabled {
			fn()
		}
	})
	return row
}

// gitTabBar is the page's full-width head: the 变更 view with its count,
// then 历史. Both are the panel's one page, so they switch in place rather
// than beside each other.
func (a *App) gitTabBar(c *ui.Context) {
	t := c.Theme()
	entries := len(a.git.data.Status.Entries)
	ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(2).AlignItems(ui.Center).
		Background(t.Background).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label("git tabs").Children(func() {
		changes := gitNavButton(c, iconFile, "git changes", "变更", entries, !a.git.historyTab)
		if changes {
			a.git.historyTab = false
		}
		history := gitNavButton(c, iconGit, "git history", "历史", 0, a.git.historyTab)
		if history {
			a.git.historyTab = true
		}
		ui.Spacer(c)
	})
}

// gitChangesView is the 变更 page: one full-width scroll with 全部改动 first
// and one row per status entry after it. The chosen patch opens inline
// directly under its row, so the list and the diff share the whole column.
func (a *App) gitChangesView(c *ui.Context) {
	t := c.Theme()
	entries := a.git.data.Status.Entries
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
	if len(entries) == 0 {
		ui.Text(c, "没有变更").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Padding(10, 12)
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Label("git change list").Children(func() {
		ui.Column(c).FillWidth().Padding(6, 10, 10, 10).Gap(2).Children(func() {
			a.gitAllChangesRow(c, entries)
			if a.git.allChanges {
				a.gitChangeInlinePatch(c, "全部改动", "")
			}
			for _, e := range entries {
				a.gitChangeRow(c, e, !a.git.allChanges && e.Path == a.git.selectedPath)
				if !a.git.allChanges && e.Path == a.git.selectedPath {
					a.gitChangeInlinePatch(c, e.Path, e.Path)
				}
			}
		})
	})
}

// gitAllChangesRow is the whole working tree's row: a quiet, always soft
// row above the files, with the count its data text. Its label keeps the
// count for assistive technology while the row itself reads 全部改动.
func (a *App) gitAllChangesRow(c *ui.Context, entries []git.Entry) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Height(rowHeightList).Padding(0, 8).Radius(6).Gap(7).
		Label(gitAllChangesText(entries)).Tooltip("全部改动").Children(func() {
		gitChevron(c, a.git.allChanges, t.TextMuted)
		ui.Text(c, "全部改动").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().Grow(1).MinWidth(0)
	})
	switch {
	case a.git.allChanges:
		// Chosen is one step of paper, never a hue: the row is where the
		// eye already is, so it needs no second marker.
		row.Background(t.SurfacePressed)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.selectGitAll()
	}
}

// gitChangeRow is one status entry: its disclosure chevron, porcelain mark,
// and the path in one line, the directory dim and the file name in primary
// mono text. The whole row toggles the patch under it. The row's write
// actions sit at its end and show on hover: unstage when the index changed,
// stage when the working tree did, and discard for a tracked working-tree
// change, which is never offered for an untracked file.
func (a *App) gitChangeRow(c *ui.Context, e git.Entry, selected bool) {
	t := c.Theme()
	dir, name := gitEntryPathParts(e)
	tip := e.Path
	if e.Orig != "" {
		tip = e.Orig + " → " + e.Path
	}
	busy := a.git.write.busy || a.git.branchSwitching
	row := ui.ButtonBase(c).FillWidth().Height(rowHeightList).Padding(0, 8).Radius(6).Gap(6).
		Label("git change row " + e.Path).Tooltip(tip)
	row.Children(func() {
		gitChevron(c, selected, t.TextMuted)
		// The marker column is a quiet index: the filename carries the
		// change, and the status letter stays the same muted ink for every
		// kind so the list reads as one surface.
		ui.Text(c, gitEntryMark(e)).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.TextMuted).Width(16).Shrink(0)
		spans := make([]ui.Span, 0, 2)
		if dir != "" {
			spans = append(spans, ui.Span{
				Text: dir, Font: "monospace", Size: textSize(textCode, -1), Color: t.TextMuted,
			})
		}
		spans = append(spans, ui.Span{
			Text: name, Font: "monospace", Size: textSize(textCode, -0.5), Color: t.Text,
		})
		ui.RichText(c, spans...).SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
		if !a.gitCanWrite() {
			// An old host's row is a reading row: its actions would all run
			// against a local path or a local repository.
			return
		}
		actions := ui.Row(c).AlignItems(ui.Center).Gap(1).Shrink(0)
		if !row.Hovered() && !busy {
			actions.Opacity(0)
		}
		actions.Children(func() {
			if gitEntryStaged(e) {
				gitRowAction(c, iconMinus, "unstage "+e.Path, "取消暂存", busy,
					func() { a.unstageGitPath(e.Path) })
			}
			if gitEntryWorktree(e) {
				gitRowAction(c, iconPlus, "stage "+e.Path, "暂存", busy,
					func() { a.stageGitPath(e.Path) })
			}
			if gitEntryDiscardable(e) {
				gitRowAction(c, iconTrash, "discard "+e.Path, "丢弃未暂存的修改", busy,
					func() { a.requestGitDiscard(e.Path) })
			}
			if e.Y != "D" && !a.chatIsRemote(a.active()) {
				// A deleted file has nothing to open; every other local
				// change opens its path in the Files panel. A paired host's
				// entry names the host's path, which this machine cannot open.
				gitRowAction(c, iconFile, "open file "+e.Path, "在文件面板中打开", false,
					func() { a.openGitFileInFiles(e) })
			}
		})
	})
	switch {
	case selected:
		row.Background(t.SurfacePressed)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.selectGitEntry(e.Path)
	}
}

// gitRowAction is one quiet glyph at the end of a change row: a 20 DIP
// target around an 11px icon, with the row's own hover wash.
func gitRowAction(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(20).Height(20).Radius(4).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && !disabled {
		fn()
	}
	return b
}

// gitEntryStaged reports whether the porcelain pair has an index change,
// which is what a row can unstage. ?? is untracked, not staged.
func gitEntryStaged(e git.Entry) bool {
	return e.X != " " && e.X != "?"
}

// gitEntryWorktree reports whether the pair has a working-tree change,
// which is what a row can stage. An untracked entry is a working-tree
// change even though git writes both sides as ?.
func gitEntryWorktree(e git.Entry) bool {
	return e.Y != " " || (e.X == "?" && e.Y == "?")
}

// gitEntryDiscardable reports whether the row is a tracked file with a
// working-tree change. Untracked files are never offered discard: there is
// no index version to restore them to.
func gitEntryDiscardable(e git.Entry) bool {
	if e.X == "?" && e.Y == "?" {
		return false
	}
	return gitEntryWorktree(e)
}

// gitEntryPathParts splits a status path for the row: the directory keeps
// its trailing slash and is drawn dim, the file name is the row's primary
// text. A rename keeps both names in the file half, so the directory stays
// one quiet prefix. An untracked directory stays whole.
func gitEntryPathParts(e git.Entry) (dir, name string) {
	path := e.Path
	if strings.HasSuffix(path, "/") {
		return "", path
	}
	name = path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir, name = path[:i+1], path[i+1:]
	}
	if e.Orig != "" {
		orig := e.Orig
		if i := strings.LastIndex(orig, "/"); i >= 0 {
			orig = orig[i+1:]
		}
		name = orig + " → " + name
	}
	return dir, name
}

// gitChangeInlinePatch is one change's patch, opened under its row on a
// quiet surface. label names the row in the page, its path or 全部改动;
// title is the file the sections belong to, empty when every section names
// its own file, as the whole-tree patch does.
func (a *App) gitChangeInlinePatch(c *ui.Context, label, title string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Background(gitSubsurface(t)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label("git change diff " + label).Children(func() {
		a.gitPatchSections(c, title)
	})
}

// gitPatchSections draws the sections of the selected patch inline: one
// band naming each part and file, then the unified, wrapping viewer, or the
// raw text or note a file with no parsable hunk leaves. A load in flight
// shows one small spinner row; a failed one keeps git's stderr and a retry.
func (a *App) gitPatchSections(c *ui.Context, title string) {
	t := c.Theme()
	if a.git.diffErr != "" {
		ui.Column(c).FillWidth().Gap(2).Padding(6, 12, 6, 12).Children(func() {
			for _, line := range strings.Split(a.git.diffErr, "\n") {
				ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
					TextColor(t.Danger).Selectable().FillWidth()
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				iconButton(c, iconRefresh, "retry diff", "重试 diff", false, a.loadGitDiff).
					Width(24).Height(24)
				ui.Text(c, "重试").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
		})
		return
	}
	if a.git.diffLoading {
		ui.Row(c).FillWidth().Height(28).Padding(0, 12).Gap(7).
			AlignItems(ui.Center).Children(func() {
			a.spinner(c, "git-diff", t.TextMuted)
			ui.Text(c, "正在读取 diff…").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		})
		return
	}
	contextPlaced := false
	for i := range a.git.sections {
		section := &a.git.sections[i]
		if section.label != "" || section.truncated {
			firstBand := !contextPlaced
			contextPlaced = true
			ui.Row(c).FillWidth().Height(26).Padding(0, 12).Gap(6).AlignItems(ui.Center).
				Background(gitSubsurface(t)).BorderWidth(0, 0, 0.5, 0).
				BorderColor(t.Border).Children(func() {
				label, mono := gitSectionLabel(section, title)
				text := ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
					SingleLine().Grow(1).MinWidth(0)
				if mono {
					text.Font("monospace").FontSize(textSize(textCode, -0.5))
				}
				if section.truncated {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("diff 输出已截断")
				}
				if firstBand {
					a.gitDiffContextSelector(c)
				}
			})
		}
		if section.state != nil {
			// FitContent makes the viewer as high as its file, so the page's
			// one scroll carries the patch, not a viewer inside a viewer.
			editor.DiffView(c, section.state).FillWidth()
			continue
		}
		if section.raw != "" {
			// Nothing in this file could be parsed, which is what a cut
			// inside its first hunk leaves. Keep the text readable rather
			// than dropping it.
			ui.TextArea(c, &section.raw).ReadOnly(true).FillWidth().
				Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(t.Text).
				BorderWidth(0).Background(ui.Transparent).Padding(4, 12)
			continue
		}
		ui.Text(c, section.note).Font("monospace").FontSize(textSize(textCode, -0.5)).
			TextColor(t.TextMuted).Selectable().FillWidth().Padding(6, 12)
	}
}

// gitDiffContextSelector is the inline patch's context height choice. It
// sits on the patch's first band, so a file's, the whole tree's and a
// commit's diff share one control. Three lines is git's default and stores
// zero; a wider choice reloads the same selection.
func (a *App) gitDiffContextSelector(c *ui.Context) {
	t := c.Theme()
	choice := a.git.contextLines
	if choice <= 0 {
		choice = gitDiffContextDefault
	}
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Height(22).Padding(0, 6).Radius(5).Gap(4).MinWidth(0).Shrink(0).
		Label("git diff context").
		Tooltip("显示更多上下文（当前 " + strconv.Itoa(choice) + " 行）")
	sel.Trigger.Children(func() {
		ui.Text(c, "上下文 "+strconv.Itoa(choice)).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
			SingleLine().Shrink(0)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, n := range gitDiffContextOptions {
			item := sel.Item(n).Padding(4, 6).Radius(4).
				Label("git diff context option " + strconv.Itoa(n)).
				Tooltip(strconv.Itoa(n) + " 行上下文")
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				if n == choice {
					ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent).
						Label("current context").Shrink(0)
				} else {
					ui.Box(c).Width(12).Shrink(0)
				}
				color := t.Text
				if n == choice {
					color = t.Accent
				}
				ui.Text(c, strconv.Itoa(n)+" 行").FontSize(textSize(textInterface, -0.5)).TextColor(color).
					SingleLine().Grow(1)
			})
		}
	})
	if sel.Trigger.Changed() {
		a.git.contextLines = 0
		if choice != gitDiffContextDefault {
			a.git.contextLines = choice
		}
		a.loadGitDiff()
	}
}

// gitSectionLabel names one part of a patch: its part alone when the
// section's title already names the file, its part and file otherwise, and
// how many hunks it holds. A label naming a file is mono, as every path in
// this panel is.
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

// gitSubsurface is the quiet band of an inline patch, a step up from the
// panel face.
// gitSubsurface is the card a patch or a commit's band sits on: one step of
// paper above the inspector's page, so an opened commit reads as a sheet
// laid on the page rather than a tinted band across it.
func gitSubsurface(t *ui.Theme) ui.Color {
	return raisedSurface(t)
}

// clearGitSelection closes the inline patch and returns the page to its
// list. It clears all three selections, which are exclusive.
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

// gitTrackTailParts is the branch line after its name: where it tracks
// and how far it moved. The name itself may already be the header's
// drop-down trigger, so it is not repeated as text.
func gitTrackTailParts(st git.Status) []gitTrackPart {
	parts := gitTrackParts(st)
	if len(parts) <= 1 {
		return nil
	}
	return parts[1:]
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
	return gitTrackSpansFor(t, gitTrackParts(st))
}

// gitTrackSpansFor colors one run of the branch line's parts.
func gitTrackSpansFor(t *ui.Theme, parts []gitTrackPart) []ui.Span {
	spans := make([]ui.Span, 0, len(parts))
	for _, p := range parts {
		color := t.TextMuted
		weight := 0
		switch p.tone {
		case gitTrackBranch:
			color, weight = t.Text, 500
		case gitTrackAhead:
			color = t.Success
		}
		spans = append(spans, ui.Span{
			Text: p.text, Font: "monospace", Size: textSize(textCode, -0.5), Weight: weight, Color: color,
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

// gitStatView is the total diffstat's one line under the tab bar, full
// width with the page: the counts are data, not a second file list.
func (a *App) gitStatView(c *ui.Context) {
	text := strings.TrimRight(a.git.data.Stat.Text, "\n")
	summary := gitStatSummary(text)
	if summary == "" {
		return
	}
	t := c.Theme()
	// The row keeps git's own summary as its label, so assistive
	// technology hears the counts the compact line shows.
	row := ui.Row(c).FillWidth().Height(28).Padding(0, 12).Gap(7).AlignItems(ui.Center).
		Background(gitSubsurface(t)).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label(summary).Tooltip(text)
	row.Children(func() {
		if a.git.data.Stat.Truncated {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Shrink(0).Tooltip("diff 输出已截断")
		}
		ui.Text(c, "合计").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
		if m := gitStatLine.FindStringSubmatch(summary); m != nil {
			ui.Text(c, m[1]+" 个文件").Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(t.TextMuted).SingleLine().Shrink(0)
			if m[2] != "" {
				ui.Text(c, "+"+m[2]).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.Success).SingleLine().Shrink(0)
			}
			if m[3] != "" {
				ui.Text(c, "−"+m[3]).Font("monospace").FontSize(textSize(textCode, -1)).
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
				Text: text, Font: "monospace", Size: textSize(textCode, -1), Color: color,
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

// gitLogView is the 历史 page: one full-width scroll of commits, a selected
// commit opening its patch under its own row. The next page's control stays
// at the page's foot, as it did under the list.
func (a *App) gitLogView(c *ui.Context) {
	t := c.Theme()
	commits := a.git.data.Log.Commits
	a.git.selectedCommitRow = -1
	for i, commit := range commits {
		if commit.Hash == a.git.selectedCommit.Hash {
			a.git.selectedCommitRow = i
			break
		}
	}
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if a.git.data.Log.Truncated {
			ui.Row(c).FillWidth().Padding(4, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Shrink(0)
				ui.Text(c, "log 输出已截断").FontSize(textSize(textInterface, -1)).TextColor(t.Warning)
			})
		}
		if a.git.logErr != "" {
			ui.Text(c, a.git.logErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
				FillWidth().Selectable().Padding(4, 12)
		}
		if a.git.commitNote != "" {
			ui.Text(c, a.git.commitNote).FontSize(11).TextColor(t.TextMuted).
				FillWidth().Padding(4, 12)
		}
		if len(commits) == 0 {
			ui.Text(c, "没有历史").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Padding(10, 12)
			a.gitLogMore(c, 0)
			return
		}
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Label("git commit list").Children(func() {
			ui.Column(c).FillWidth().Padding(6, 10, 4, 10).Children(func() {
				a.gitHistoryRows(c)
			})
		})
		a.gitLogMore(c, len(commits))
	})
}

// gitLogMore draws the next page's button under the log. It is there
// while the last page filled the limit and the cap has not been reached;
// while the read runs it turns into a spinner. A remote page is the
// git.status read itself, so its panel load flag is the one that spins.
func (a *App) gitLogMore(c *ui.Context, loaded int) {
	limit := a.currentLogLimit()
	loading := a.git.logLoading
	if a.chatIsRemote(a.active()) {
		loading = a.git.loading
	}
	if !loading && a.git.logErr == "" &&
		(limit >= gitLogMax || loaded < limit) {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(2, 12, 4, 12).AlignItems(ui.Center).Children(func() {
		if loading {
			a.spinner(c, "git-log", t.TextMuted)
			ui.Text(c, strconv.Itoa(loaded)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.TextMuted).SingleLine().Grow(1)
			return
		}
		ui.Spacer(c)
		iconButton(c, iconDownload, "load more commits", "加载更多 log", false,
			a.loadMoreGitLog)
	})
}

// commitDayLabel names the day a log row belongs to, so the list can read
// as dated groups without a caption row between commits: the first commit
// of a day prints the day where the others print their age. It is data.
func commitDayLabel(unix int64, now time.Time) string {
	if unix <= 0 {
		return ""
	}
	at := time.Unix(unix, 0).In(now.Location())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case day.Equal(today):
		return "今天"
	case day.Equal(today.AddDate(0, 0, -1)):
		return "昨天"
	case at.Year() == today.Year():
		return strconv.Itoa(int(at.Month())) + "月" + strconv.Itoa(at.Day()) + "日"
	}
	return at.Format("2006-1-2")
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
// absolute time the row itself does not carry.
func commitTimeTip(commit git.Commit) string {
	at := time.Unix(commit.Time, 0).Format("2006-01-02 15:04")
	if commit.Author == "" {
		return at
	}
	return gitAuthor(commit) + "\n" + at
}

// gitErrorText keeps stderr as it arrived; each line is its own glyph row,
// wrapped to the page so it never clips at any inspector width.
func (a *App) gitErrorText(c *ui.Context) {
	if a.git.data.Err == "" {
		return
	}
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(2).Padding(6, 12, 4, 12).Children(func() {
		for _, line := range strings.Split(a.git.data.Err, "\n") {
			ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Danger).
				Selectable().FillWidth()
		}
	})
}
