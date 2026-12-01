package app

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/host"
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

// The three sync actions the header's popup offers. They are the popup
// items' values and the names syncBusy keeps while one runs.
const (
	gitSyncFetch = "fetch"
	gitSyncPull  = "pull"
	gitSyncPush  = "push"
)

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
	label string
	// path is the file the section shows, as the patch header named it.
	path string
	// fold is the .gitattributes mark that starts this section closed.
	fold      string
	note      string
	raw       string
	hunks     int
	truncated bool
	gitDiffSectionViewState
}

// gitPanelState is the inspector's plain data. It lives on the UI thread
// only; background loads hand results back through submit.
type gitPanelState struct {
	review       gitReviewState
	repositories gitRepositories
	historyTab   bool
	split        bool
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
	// folds is the whole-tree diff's unfolded sections, keyed by section
	// label. A marked section starts closed, so opening one is the only
	// state worth remembering.
	folds           map[string]bool
	railFolded      map[string]bool
	worktreesFolded map[string]bool

	gitPanelViewState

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

	// Godiff-style viewer preferences, filtering, viewed tracking, inline
	// review comments, and sidebar commit composer.
	diffSplit           bool
	diffNoWrap          bool
	viewed              map[string]bool
	fileFilter          string
	fileFilterOpen      bool
	historyFilter       string
	historyFilterOpen   bool
	diffFindOpen        bool
	diffFindQuery       string
	comments            []gitReviewComment
	commentDraft        *gitCommentDraft
	activeHunk          int
	inlineCommitSubject string
}

// toggleGitPanel opens or closes the inspector. Opening returns to the
// Git tab and reads both Git and the Files root; closing invalidates
// in-flight results from either tab.
func (a *App) toggleGitPanel() {
	a.leaveTerminalPanel()
	a.git.open = !a.git.open
	if a.git.open {
		a.inspector.tab = inspectorGit
		a.stopTerminal()
		a.loadGit()
		a.loadFiles()
		return
	}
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
}

// gitBaseTarget binds the panel to the active project first, because a
// project is itself a directory; without one it follows the selected run.
func (a *App) gitBaseTarget() (gitRequest, bool) {
	if c := a.active(); c != nil && c.meta.LayerFSProject != "" && !a.chatIsRemote(c) {
		return gitRequest{runID: "chat:" + c.meta.ID, cwd: c.layerFSCwd}, c.layerFSCwd != ""
	}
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
	if !a.git.open && !a.workbenchShell {
		return
	}
	// A remote chat's repository lives on its host; this machine must not
	// read a local path under the same project id.
	if a.chatIsRemote(a.active()) {
		a.loadRemoteGit()
		return
	}
	a.ensureGitRepositories(false)
	if a.git.open {
		a.syncGitReview()
		a.checkGitReview()
	}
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
	if (!a.git.open && !a.workbenchShell) || a.git.busy {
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
	if !a.git.open {
		return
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
		repoDir := strings.TrimSpace(req.repo)
		if repoDir == "" {
			repoDir = strings.TrimSpace(req.cwd)
		}
		if req.commit != "" {
			res, err := gitHost.CommitDiff(ctx, ref, req.repo, req.commit, req.context)
			d, msg := gitCommitDiffFromHost(res, err)
			unsupported := remoteUnsupported(err)
			var fullTexts map[string]gitSectionFullText
			if !unsupported && msg == "" {
				fullTexts = loadGitFullSectionTexts(ctx, repoDir, req, git.FileDiff{}, d)
			}
			a.submit(func() {
				a.git.diffBusy = false
				if unsupported {
					a.applyGitCommitUnsupported(req.seq)
				} else {
					a.applyGitCommitResult(req.seq, d, msg)
					if req.seq == a.git.diffSeq && a.gitTargetCurrent(req.runID) {
						applyGitFullSectionTexts(a.git.sections, fullTexts)
					}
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
		var fullTexts map[string]gitSectionFullText
		if msg == "" {
			fullTexts = loadGitFullSectionTexts(ctx, repoDir, req, fd, git.Diff{})
		}
		a.submit(func() {
			a.git.diffBusy = false
			a.applyGitDiffResult(req.seq, fd, msg)
			if req.seq == a.git.diffSeq && a.gitTargetCurrent(req.runID) {
				applyGitFullSectionTexts(a.git.sections, fullTexts)
			}
			if a.git.diffPending {
				a.git.diffPending = false
				a.startGitDiffLoad()
			}
		})
	}()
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
	// Only a whole-tree read has file sections to fold. A file the person
	// opened, or a commit they chose, is exactly what they asked to read.
	if a.git.allChanges {
		fd.Folds = a.gitFoldMarks()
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

// gitPushHint names the upstream a push would land on.
func gitPushHint(a *App) string {
	if up := a.gitUpstreamName(); up != "" {
		return "推送到 " + up
	}
	return "未配置 upstream 时 git 会拒绝"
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

// branchTip is one branch's tooltip: its name, and where it tracks.
func branchTip(b git.Branch) string {
	if b.Upstream == "" {
		return b.Name
	}
	return b.Name + " → " + b.Upstream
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
	if !a.git.open || name == "" || a.git.branchSwitching || a.git.write.busy {
		return
	}
	if name == a.gitBranchName() {
		return
	}
	for _, w := range a.git.data.Worktrees {
		if w.Branch == name && w.Path != "" {
			a.selectGitWorktree(w.Path)
			return
		}
	}
	if !a.gitCanWrite() {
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

// gitActionErr is the one failure the notice speaks for: a branch switch's,
// or a write's when no dialog keeps its own error.
func (a *App) gitActionErr() string {
	if a.git.actionErr != "" {
		return a.git.actionErr
	}
	return a.git.write.err
}

// gitDataEmpty reports whether a load has nothing worth drawing. It is used
// only while a read is in flight, when a blank body would otherwise say
// nothing at all.
func gitDataEmpty(d gitData) bool {
	return d.Err == "" && d.Status.Branch == "" && len(d.Status.Entries) == 0 &&
		d.Stat.Text == "" && d.Stat.Note == "" && len(d.Log.Commits) == 0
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

// gitFoldMarks maps the status page's changed paths to the attribute that
// keeps a patch folded. The host put the mark on each row; the whole-tree
// diff joins its sections to those rows here.
func (a *App) gitFoldMarks() map[string]string {
	var marks map[string]string
	for _, entry := range a.git.data.Status.Entries {
		if entry.Fold == "" {
			continue
		}
		if marks == nil {
			marks = make(map[string]string)
		}
		marks[entry.Path] = entry.Fold
		if entry.Orig != "" {
			marks[entry.Orig] = entry.Fold
		}
	}
	return marks
}

// gitDiffFoldLabel is one folded section's control id, stable across a
// reload so the opened state survives a refresh.
func gitDiffFoldLabel(section *gitDiffSection) string {
	return "git diff fold " + section.label
}

// gitDiffFoldText names the attribute behind a folded section.
func gitDiffFoldText(fold string) string {
	switch fold {
	case git.FoldVendored:
		return "依赖文件"
	case git.FoldGenerated:
		return "生成文件"
	case git.FoldBinary:
		return "二进制"
	default:
		return fold
	}
}

// clearGitSelection closes the inline patch and returns the page to its
// list. It clears all three selections, which are exclusive.
func (a *App) clearGitSelection() {
	a.git.selectedPath = ""
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.clearGitDiff()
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
