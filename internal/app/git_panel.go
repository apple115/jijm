package app

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/host"

	"jijm/internal/i18n"
)

const (
	gitPanelWidth  = 380
	gitExecTimeout = 20 * time.Second
	gitLoadTimeout = 45 * time.Second

	gitLogLimit = 20
	gitLogMax   = 200

	gitDiffContextDefault = 3
)

var gitDiffContextOptions = []int{3, 10, 30, 100}

const (
	gitSyncFetch = "fetch"
	gitSyncPull  = "pull"
	gitSyncPush  = "push"
)

type gitRequest struct {
	seq   int
	runID string
	on    string
	cwd   string

	repo string
}

type gitData struct {
	Status git.Status
	Stat   git.Diff
	Log    git.Log

	Worktrees []git.Worktree

	Branches []git.Branch
	Err      string
}

type gitWriteState struct {
	busy bool
	seq  int
	err  string
}

type gitLogRequest struct {
	seq   int
	runID string
	on    string
	cwd   string
	repo  string
	limit int
}

type gitDiffRequest struct {
	seq    int
	runID  string
	on     string
	cwd    string
	repo   string
	entry  git.Entry
	commit string

	context int

	allChanges bool
}

type gitDiffSection struct {
	label string

	path string

	fold      string
	note      string
	raw       string
	hunks     int
	truncated bool
	gitDiffSectionViewState
}

type gitPanelState struct {
	review       gitReviewState
	repositories gitRepositories
	historyTab   bool

	chatTree      bool
	treeSearch    string
	treeLocate    string
	treeLocateSeq int
	split         bool
	moreOpen      bool
	open          bool
	loading       bool
	pending       bool
	busy          bool
	seq           int
	req           gitRequest
	data          gitData

	remote remoteGitPanel

	folds           map[string]bool
	railFolded      map[string]bool
	worktreesFolded map[string]bool

	gitPanelViewState

	selectedPath string
	selectedRow  int

	selectedCommit    git.Commit
	selectedCommitRow int

	selectedCommitFile int

	allChanges bool
	diffLoaded bool

	contextLines int

	worktreePath string
	worktreeID   string

	branchSwitching bool
	branchSeq       int
	actionErr       string

	write gitWriteState

	syncOpen    bool
	syncBusy    string
	pullConfirm bool
	pushConfirm bool

	commitOpen    bool
	commitMessage string
	commitErr     string

	stashConfirm   bool
	discardConfirm bool
	discardPath    string

	branchCreateOpen bool
	branchCreateName string
	branchCreateErr  string

	branchDeleteOpen    bool
	branchDeleteName    string
	branchDeleteErr     string
	branchDeleteForce   bool
	branchDeleteNoForce bool

	worktreeCreateOpen   bool
	worktreeCreateChoice string
	worktreeCreateName   string
	worktreeCreateErr    string

	worktreeRemoveOpen  bool
	worktreeRemovePath  string
	worktreeRemoveErr   string
	worktreeRemoveForce bool

	logLimit   int
	logSeq     int
	logReq     gitLogRequest
	logBusy    bool
	logPending bool
	logLoading bool
	logErr     string

	diffSeq     int
	diffReq     gitDiffRequest
	diffBusy    bool
	diffPending bool
	diffLoading bool
	diff        git.FileDiff
	commitDiff  git.Diff
	diffErr     string
	sections    []gitDiffSection

	commitNote string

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

func (a *App) gitToolsShown() bool {
	return a.workbenchPage == pageGit && a.git.open
}

func (a *App) toggleGitPanel() {
	a.git.open = !a.git.open
	if a.git.open {
		a.inspector.tab = inspectorGit
		a.loadGit()
		a.loadFiles()
		return
	}
	a.closeGitReview()
	a.resetGitRepositories()
	a.git.seq++
	a.git.pending = false
	a.git.loading = false
	if a.git.chatTree {
		a.clearChatGitTreeSearch()
	}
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
}

func (a *App) gitBaseTarget() (gitRequest, bool) {
	if p, ok := a.selectedProject(); ok {
		return gitRequest{runID: "project:" + p.ID, on: p.Machine, cwd: p.Path}, true
	}
	if r, ok := a.selected(); ok {
		return gitRequest{runID: r.ID, on: r.Host, cwd: r.Cwd}, true
	}

	if c := a.active(); c != nil && strings.TrimSpace(c.meta.ProjectID) == "" && ChatRoleOf(c.meta) != ChatRoleBot {
		if r, ok := a.agentHarnessRun(c); ok && strings.TrimSpace(r.Cwd) != "" {
			return gitRequest{runID: r.ID, on: r.Host, cwd: filepath.Clean(r.Cwd)}, true
		}
	}
	return gitRequest{}, false
}

func gitTargetID(t gitRequest) string { return t.runID + "\x00" + t.on + "\x00" + t.cwd }

func (a *App) gitTarget() (gitRequest, bool) {
	target, ok := a.gitBaseTarget()
	if !ok {
		return target, false
	}
	baseID := gitTargetID(target)

	if c := a.active(); c != nil && !a.chatIsRemote(c) && ChatRoleOf(c.meta) != ChatRoleBot {
		repo, worktree := a.chatEffectiveWorkspace(c)
		if repo != "" {
			cwd := repo
			if worktree != "" {
				cwd = worktree
			}
			if pathWithin(target.cwd, cwd) || a.observedWorkspaceActive() {
				target.cwd = filepath.Clean(cwd)
				return target, true
			}
		}
	}
	if r := a.git.repositories; sameGitBase(r.base, target) && r.selected != "" {
		target.cwd = r.selected
	}
	if a.git.worktreePath != "" && a.git.worktreeID == baseID {
		target.cwd = a.git.worktreePath
	}
	return target, true
}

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

func (a *App) loadGit() {
	if !a.gitReadsActive() {
		return
	}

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

	if current, currentOK := a.gitTarget(); !currentOK || current.runID != a.git.req.runID ||
		current.on != a.git.req.on || current.cwd != a.git.req.cwd {
		a.git.data = gitData{}
	}
	a.git.loading = true

	if base, ok := a.gitBaseTarget(); ok &&
		a.git.worktreeID != "" && a.git.worktreeID != gitTargetID(base) {
		a.git.worktreePath = ""
		a.git.worktreeID = ""
	}

	target, ok := a.gitTarget()
	prev := a.git.req
	if !ok || prev.runID != target.runID || prev.on != target.on || prev.cwd != target.cwd {

		a.git.branchSeq++
		a.git.branchSwitching = false
		a.git.actionErr = ""
		a.resetGitWrite()

		a.files.gitFile = nil
	}
	if !ok || prev.runID != target.runID || prev.on != target.on {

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

			a.git.data = gitData{Err: i18n.T("hc not connected", "hc 未连接")}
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

func (a *App) startGitLoad() {
	if !a.gitReadsActive() || a.git.busy {
		return
	}
	req := a.git.req
	a.syncLiveGit()
	if a.liveGitPanel() {
		a.applyLiveGit(true, true, "")
		return
	}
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

			if a.git.logPending && !a.git.busy {
				a.git.logPending = false
				a.startGitLogLoad()
			}
		})
	}()
}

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
		if !a.gitSelectedCommitDiffLoaded() {
			a.loadGitCommitDiff()
		}
		return
	}
	if a.git.allChanges {
		a.loadGitDiff()
		return
	}
	if a.git.selectedPath == "" {
		if a.git.split || a.gitToolsShown() {
			a.ensureWorkbenchGitDefaultDiff()
		}
		return
	}
	if _, ok := a.selectedGitEntry(); ok {

		a.loadGitDiff()
		return
	}
	a.git.selectedPath = ""
	a.clearGitDiff()
}

func (a *App) selectedGitEntry() (git.Entry, bool) {
	for _, e := range a.git.data.Status.Entries {
		if e.Path == a.git.selectedPath {
			return e, true
		}
	}
	return git.Entry{}, false
}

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
	a.git.selectedCommitFile = 0
	a.git.allChanges = false
	a.git.selectedPath = path
	a.git.commitNote = ""
	a.loadGitDiff()
}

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
	a.git.selectedCommitFile = 0
	a.git.allChanges = true
	a.git.commitNote = ""
	a.loadGitDiff()
}

func (a *App) selectGitCommit(commit git.Commit) {
	if commit.Hash == "" {
		return
	}
	if commit.Hash == a.git.selectedCommit.Hash {
		if a.git.split || a.gitToolsShown() {
			if !a.git.diffLoading && a.git.commitDiff.Text == "" && a.git.diffErr == "" && len(a.git.sections) == 0 {
				a.loadGitCommitDiff()
			}
			return
		}
		a.git.selectedCommit = git.Commit{}
		a.git.selectedCommitRow = -1
		a.git.selectedCommitFile = 0
		a.clearGitDiff()
		return
	}
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.selectedCommitFile = 0
	a.git.allChanges = false
	a.git.selectedCommit = commit
	a.git.commitNote = ""
	a.loadGitCommitDiff()
}

func (a *App) ensureWorkbenchGitDefaultDiff() {
	if !a.git.open {
		return
	}
	if a.git.historyTab {

		if !a.gitToolsShown() {
			return
		}
		if a.git.selectedCommit.Hash == "" && len(a.git.data.Log.Commits) > 0 {
			a.git.selectedCommit = a.git.data.Log.Commits[0]
			a.git.selectedCommitFile = 0
		}
		if a.git.selectedCommit.Hash != "" {
			a.loadGitCommitDiff()
		}
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.selectedCommitFile = 0
	if a.git.allChanges {
		a.loadGitWorktreeDiff()
		return
	}
	if a.git.selectedPath != "" {
		a.loadGitDiff()
		return
	}
	if len(a.git.data.Status.Entries) > 0 {
		a.git.selectedPath = a.git.data.Status.Entries[0].Path
		a.loadGitDiff()
	}
}

func (a *App) switchGitHistoryTab(history bool) {
	wasHistory := a.git.historyTab
	a.closeGitReview()
	if a.git.chatTree {
		a.git.chatTree = false
		a.clearChatGitTreeSearch()
	}
	a.git.historyTab = history
	if history && !wasHistory && !a.gitToolsShown() {

		a.git.selectedCommit = git.Commit{}
		a.git.selectedCommitRow = -1
		a.git.selectedCommitFile = 0
		a.clearGitDiff()
	}
	if history && a.liveGitPanel() {
		a.loadLiveGitDetails()
		return
	}
	a.ensureWorkbenchGitDefaultDiff()
}

func (a *App) loadMoreGitLog() {
	if !a.git.open || a.git.logLoading || !a.git.data.Log.Truncated {
		return
	}
	limit := min(a.currentLogLimit()+gitLogLimit, gitLogMax)
	if limit <= a.currentLogLimit() {
		return
	}
	a.git.logLimit = limit
	if a.liveGitPanel() {
		a.loadLiveGitDetails()
		return
	}
	a.git.logSeq++
	a.git.logLoading = true
	a.git.logErr = ""
	a.git.logReq = gitLogRequest{
		seq:   a.git.logSeq,
		runID: a.git.req.runID,
		on:    a.git.req.on,
		cwd:   a.git.req.cwd,
		repo:  a.git.req.repo,
		limit: a.git.logLimit,
	}
	if a.git.busy {
		a.git.logPending = true
		return
	}
	a.startGitLogLoad()
}

func (a *App) openGitFileInFiles(e git.Entry) {
	if a.chatIsRemote(a.active()) {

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
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.beginFilesNavigation(filesRequest{target: binding.filesTarget(), file: path, git: binding})
}

func (a *App) gitSelectedCommitDiffLoaded() bool {
	if a.git.selectedCommit.Hash == "" {
		return false
	}
	if a.git.diffReq.commit != "" && a.git.diffReq.commit != a.git.selectedCommit.Hash {
		return false
	}
	if a.git.diffLoading {
		return true
	}
	if a.git.diffErr != "" {
		return false
	}
	if a.git.diffLoaded {
		return true
	}
	return len(a.git.sections) > 0 || strings.TrimSpace(a.git.commitDiff.Text) != ""
}

func sameGitDiffTarget(x, y gitDiffRequest) bool {
	return x.runID == y.runID && x.on == y.on && x.cwd == y.cwd && x.repo == y.repo &&
		x.entry == y.entry && x.commit == y.commit && x.context == y.context && x.allChanges == y.allChanges
}

// reuseGitDiffSections keeps the previously built sections (and their editor
// states) when a refreshed diff has the same content, so a background git
// refresh does not remount the diff view or reset its scroll/expansion state.
func reuseGitDiffSections(old, next []gitDiffSection) []gitDiffSection {
	if len(old) != len(next) {
		return next
	}
	out := make([]gitDiffSection, len(next))
	for i := range next {
		if old[i].label == next[i].label && old[i].path == next[i].path &&
			old[i].fold == next[i].fold && old[i].note == next[i].note &&
			old[i].raw == next[i].raw && old[i].hunks == next[i].hunks &&
			old[i].truncated == next[i].truncated {
			out[i] = old[i]
			continue
		}
		out[i] = next[i]
	}
	return out
}

func (a *App) beginGitDiffLoad(req gitDiffRequest) {
	same := sameGitDiffTarget(a.git.diffReq, req)
	if same && a.git.diffBusy {
		// A request for this exact target is already in flight; refresh once
		// more after it settles instead of cancelling a visible diff.
		a.git.diffPending = true
		return
	}
	preserve := same && (a.git.diffLoading || a.git.diffErr == "" || len(a.git.sections) > 0)
	a.git.diffSeq++
	req.seq = a.git.diffSeq
	if !preserve {
		a.git.diff = git.FileDiff{}
		a.git.commitDiff = git.Diff{}
		a.git.diffErr = ""
		a.git.sections = nil
		a.git.diffLoading = true
		a.git.diffLoaded = false
	} else {
		// Keep the currently displayed diff and its loading state intact while
		// the refreshed snapshot is fetched; swap in place when it arrives.
		a.git.diffLoading = false
	}
	a.git.diffReq = req
	if _, _, ok := a.gitReadSource(req.runID, req.on, req.cwd, req.repo); !ok || req.runID == "" {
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

func (a *App) clearGitDiff() {
	a.git.selectedCommitFile = 0
	a.git.diffSeq++
	a.git.diffReq = gitDiffRequest{}
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.diffLoading = false
	a.git.diffPending = false
	a.git.diffLoaded = false
	a.git.sections = nil
}

func (a *App) loadGitDiff() {
	if !a.git.open {
		return
	}
	if a.git.selectedCommit.Hash != "" {
		a.loadGitCommitDiff()
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.selectedCommitFile = 0
	if a.git.allChanges {
		a.loadGitWorktreeDiff()
		return
	}
	entry, ok := a.selectedGitEntry()
	if !ok {
		a.clearGitDiff()
		return
	}
	a.beginGitDiffLoad(gitDiffRequest{
		runID:   a.git.req.runID,
		on:      a.git.req.on,
		cwd:     a.git.req.cwd,
		repo:    a.git.req.repo,
		entry:   entry,
		context: a.git.contextLines,
	})
}

func (a *App) loadGitCommitDiff() {
	commit := a.git.selectedCommit
	if !a.git.open || commit.Hash == "" {
		return
	}
	a.beginGitDiffLoad(gitDiffRequest{
		runID:   a.git.req.runID,
		on:      a.git.req.on,
		cwd:     a.git.req.cwd,
		repo:    a.git.req.repo,
		commit:  commit.Hash,
		context: a.git.contextLines,
	})
}

func (a *App) loadGitWorktreeDiff() {
	if !a.git.open || !a.git.allChanges {
		return
	}
	a.beginGitDiffLoad(gitDiffRequest{
		runID:      a.git.req.runID,
		on:         a.git.req.on,
		cwd:        a.git.req.cwd,
		repo:       a.git.req.repo,
		allChanges: true,
		context:    a.git.contextLines,
	})
}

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
	var foldEntries []git.Entry
	if req.allChanges && a.liveGitPanel() {
		foldEntries = slices.Clone(a.git.data.Status.Entries)
	}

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
				if gitDiffUsesHostFullText(req) {
					fullTexts = loadHostGitFullSectionTexts(ctx, gitHost, ref, req, git.FileDiff{}, d)
				} else {
					fullTexts = loadGitFullSectionTexts(ctx, repoDir, req, git.FileDiff{}, d)
				}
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
		if msg == "" && len(foldEntries) > 0 {
			host.FoldStatusEntries(ctx, git.New(desktopGitReader{}, "", repoDir), foldEntries)
			fd.Folds = gitFoldMarks(foldEntries)
		}
		var fullTexts map[string]gitSectionFullText
		if msg == "" {
			if gitDiffUsesHostFullText(req) {
				fullTexts = loadHostGitFullSectionTexts(ctx, gitHost, ref, req, fd, git.Diff{})
			} else {
				fullTexts = loadGitFullSectionTexts(ctx, repoDir, req, fd, git.Diff{})
			}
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

func (a *App) applyGitCommitUnsupported(seq int) {
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
		return
	}
	a.git.selectedCommit = git.Commit{}
	a.git.selectedCommitRow = -1
	a.git.selectedCommitFile = 0
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.diffLoading = false
	a.git.diffLoaded = false
	a.git.sections = nil
	a.git.commitNote = remoteCommitUnsupportedNote(a.git.remote.target.host)
}

func (a *App) applyGitDiffResult(seq int, fd git.FileDiff, errText string) {
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
		return
	}

	if a.git.allChanges && fd.Folds == nil {
		fd.Folds = gitFoldMarks(a.git.data.Status.Entries)
	}
	old := a.git.sections
	if errText != "" && len(old) > 0 {
		// Keep the diff the user is reading when a background refresh fails.
		a.git.diffLoading = false
		return
	}
	a.git.diff = fd
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = errText
	a.git.diffLoading = false
	sections, err := buildGitDiffSections(fd)
	if err != nil && a.git.diffErr == "" {
		a.git.diffErr = err.Error()
	}
	a.git.diffLoaded = a.git.diffErr == ""
	a.git.sections = reuseGitDiffSections(old, sections)
}

func (a *App) applyGitCommitResult(seq int, d git.Diff, errText string) {
	if seq != a.git.diffSeq || !a.gitTargetCurrent(a.git.diffReq.runID) {
		return
	}
	old := a.git.sections
	a.git.commitDiff = d
	a.git.diffErr = errText
	a.git.diffLoading = false
	sections, err := buildGitCommitSections(d)
	if err != nil && a.git.diffErr == "" {
		a.git.diffErr = err.Error()
	}
	a.git.diffLoaded = a.git.diffErr == ""
	a.git.sections = reuseGitDiffSections(old, sections)
}

func (a *App) currentLogLimit() int {
	if a.git.logLimit <= 0 {
		return gitLogLimit
	}
	return a.git.logLimit
}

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
					Email:   commit.Email,
					Parents: commit.Parents,
					Refs:    commit.Refs,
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

func gitPushHint(a *App) string {
	if up := a.gitUpstreamName(); up != "" {
		return i18n.T("Push to ", "推送到 ") + up
	}
	return i18n.T("git refuses without an upstream", "未配置 upstream 时 git 会拒绝")
}

func (a *App) refreshGitPanel() {
	if a.liveGit != nil {
		a.restartLiveGit()
	}
	if a.chatIsRemote(a.active()) {

		a.resetRemoteGitRepositories()
		a.loadGit()
		return
	}
	a.refreshGitRepositories()
}

func branchTip(b git.Branch) string {
	if b.Upstream == "" {
		return b.Name
	}
	return b.Name + " → " + b.Upstream
}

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

func worktreeName(w git.Worktree) string {
	if w.Path == "" {
		return ""
	}
	return filepath.Base(filepath.Clean(w.Path))
}

func (a *App) selectGitWorktree(path string) {
	if path == "" {
		return
	}
	if current, ok := a.currentWorktree(); ok && samePath(path, current.Path) {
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
	worktreePath := path
	if samePath(path, repoPath) || samePath(path, base.cwd) {
		worktreePath = ""
	}
	if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot && c.meta.ProjectID != "" {
		if a.setActiveChatWorkspace(repoPath, worktreePath) {
			return
		}
	}
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok {
			return
		}

		if worktreePath == "" {
			path = ""
		}
		a.git.worktreePath = path
		a.git.worktreeID = remoteGitRunID(target)
		a.loadGit()
		return
	}
	a.git.worktreePath = worktreePath
	a.git.worktreeID = gitTargetID(base)
	if a.gitReadsActive() {
		a.loadGit()
	}
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

type gitSyncAction struct {
	kind, title, hint string
}

func gitSyncActions(a *App) []gitSyncAction {
	pushHint := i18n.T("git refuses without an upstream", "未配置 upstream 时 git 会拒绝")
	if up := a.gitUpstreamName(); up != "" {
		pushHint = i18n.T("Push to ", "推送到 ") + up
	}
	return []gitSyncAction{
		{kind: gitSyncFetch, title: i18n.T("Fetch", "获取"), hint: i18n.T("Update remote refs without touching the working tree", "更新远程分支引用，不改动工作区")},
		{kind: gitSyncPull, title: i18n.T("Pull", "拉取"), hint: i18n.T("Fast-forward only; diverged branches need manual handling", "仅快进；分叉时需手动处理")},
		{kind: gitSyncPush, title: i18n.T("Push", "推送"), hint: pushHint},
	}
}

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

func (a *App) startGitFetch() {
	a.runGitSync(gitSyncFetch, host.WriteOp{Kind: host.WriteFetch}, func(ctx context.Context, repo *git.Repo) error {
		return repo.Fetch(ctx)
	})
}

func (a *App) openGitPullConfirm() {
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if _, ok := a.gitTarget(); !ok {
		return
	}
	a.git.pullConfirm = true
}

func (a *App) openGitPushConfirm() {
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	if _, ok := a.gitTarget(); !ok {
		return
	}
	a.git.pushConfirm = true
}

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

const gitNewBranchChoice = "\x00new"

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

func (a *App) switchGitBranch(name string) { a.gitBranchAction(name, false) }

func (a *App) createGitBranch(name string) { a.gitBranchAction(name, true) }

func (a *App) gitBranchError(msg string) {
	a.git.actionErr = msg
	if a.workspace.open {
		a.workspace.err = msg
		a.publishUI()
	}
}

func (a *App) repoMainPath() string {
	if len(a.git.data.Worktrees) > 0 && a.git.data.Worktrees[0].Path != "" {
		return a.git.data.Worktrees[0].Path
	}
	if a.git.repositories.selected != "" {
		return a.git.repositories.selected
	}
	if base, ok := a.gitBaseTarget(); ok {
		return base.cwd
	}
	return ""
}

func (a *App) gitBranchAction(name string, create bool) {
	name = strings.TrimSpace(name)
	if !a.gitReadsActive() || name == "" || a.git.branchSwitching || a.git.write.busy {
		return
	}
	if !create && name == a.gitBranchName() {
		return
	}
	if !create {
		currentWT, hasCurrentWT := a.currentWorktree()
		for _, w := range a.git.data.Worktrees {
			if w.Branch == name && w.Path != "" && (!hasCurrentWT || !samePath(w.Path, currentWT.Path)) {
				repo := a.repoMainPath()
				worktree := w.Path
				if w.Main || samePath(worktree, repo) {
					worktree = ""
				}
				if a.setActiveChatWorkspace(repo, worktree) {
					a.setWorkspaceOpen(false)
					a.publishUI()
					return
				}
				a.selectGitWorktree(w.Path)
				return
			}
		}
	}
	if !a.gitCanWrite() {
		a.gitBranchError(i18n.T("The remote host does not support switching branches; upgrade the host first", "当前远端 host 不支持切换分支，请先升级 host"))
		return
	}
	target, ok := a.gitWriteTarget()
	if !ok {
		a.gitBranchError(i18n.T("Cannot connect to the Git repository right now", "当前无法连接到 Git 仓库"))
		return
	}
	remote := a.chatIsRemote(a.active())
	var client execCaller
	if !remote {
		client = a.gitExec()
		if client == nil {
			a.gitBranchError(i18n.T("hc not connected", "hc 未连接"))
			return
		}
	}
	a.git.branchSeq++
	seq := a.git.branchSeq
	a.git.branchSwitching = true
	a.git.actionErr = ""
	if a.workspace.open {
		a.workspace.err = ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		msg := ""
		kind := host.WriteSwitchBranch
		if create {
			kind = host.WriteCreateBranch
		}
		if remote {
			msg = a.runRemoteGitWrite(ctx, target, host.WriteOp{Kind: kind, Name: name})
		} else {
			repo := git.New(hcGitRunner{exec: client, timeout: gitExecTimeout}, target.on, target.cwd)
			var err error
			if create {
				err = repo.CreateBranch(ctx, name)
			} else {
				err = repo.SwitchBranch(ctx, name)
			}
			if err != nil {
				msg = err.Error()
			}
		}
		a.submit(func() {
			if seq != a.git.branchSeq {
				return
			}
			a.git.branchSwitching = false
			if msg != "" {
				a.gitBranchError(msg)
				return
			}
			a.clearGitSelection()
			if a.workspace.open {
				a.setWorkspaceOpen(false)
				a.publishUI()
			}
			if !a.liveGitPanel() {
				a.loadGit()
			}
		})
	}()
}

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
			} else if !a.liveGitPanel() {
				a.loadGit()
			}
			if done != nil {
				done(msg)
			}
		})
	}()
}

func (a *App) stagedGitEntries() []git.Entry {
	var staged []git.Entry
	for _, e := range a.git.data.Status.Entries {
		if gitEntryStaged(e) {
			staged = append(staged, e)
		}
	}
	return staged
}

func (a *App) stageGitPath(path string) {
	if path == "" {
		return
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteStage, Path: path},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Stage(ctx, path)
		}, true, nil)
}

func (a *App) unstageGitPath(path string) {
	if path == "" {
		return
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteUnstage, Path: path},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Unstage(ctx, path)
		}, true, nil)
}

func (a *App) stageAllGit() {
	a.runGitWrite(host.WriteOp{Kind: host.WriteStageAll},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.StageAll(ctx)
		}, true, nil)
}

func (a *App) unstageAllGit() {
	a.runGitWrite(host.WriteOp{Kind: host.WriteUnstageAll},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.UnstageAll(ctx)
		}, true, nil)
}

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

func (a *App) openGitStashConfirm() {
	if !a.gitCanWrite() {
		return
	}
	if !a.git.open || a.git.write.busy || a.git.branchSwitching {
		return
	}
	a.git.stashConfirm = true
}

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

func (a *App) gitActionErr() string {
	if a.git.actionErr != "" {
		return a.git.actionErr
	}
	return a.git.write.err
}

func gitEntryStaged(e git.Entry) bool {
	return e.X != " " && e.X != "?"
}

func gitEntryWorktree(e git.Entry) bool {
	return e.Y != " " || (e.X == "?" && e.Y == "?")
}

func gitEntryDiscardable(e git.Entry) bool {
	if e.X == "?" && e.Y == "?" {
		return false
	}
	return gitEntryWorktree(e)
}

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

func gitFoldMarks(entries []git.Entry) map[string]string {
	var marks map[string]string
	for _, entry := range entries {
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

func gitDiffFoldLabel(section *gitDiffSection) string {
	return "git diff fold " + section.label
}

func gitDiffFoldText(fold string) string {
	switch fold {
	case git.FoldVendored:
		return i18n.T("Vendored", "依赖文件")
	case git.FoldGenerated:
		return i18n.T("Generated", "生成文件")
	case git.FoldBinary:
		return i18n.T("Binary", "二进制")
	default:
		return fold
	}
}

func (a *App) clearGitSelection() {
	a.git.selectedPath = ""
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.clearGitDiff()
}

func gitEntryMark(e git.Entry) string {
	return strings.TrimSpace(e.X + e.Y)
}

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

var gitStatLine = regexp.MustCompile(
	`^(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?$`)

var gitStatChanges = regexp.MustCompile(`\d+ insertions?\(\+\)|\d+ deletions?\(-\)`)

func commitDayLabel(unix int64, now time.Time) string {
	if unix <= 0 {
		return ""
	}
	at := time.Unix(unix, 0).In(now.Location())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case day.Equal(today):
		return i18n.T("Today", "今天")
	case day.Equal(today.AddDate(0, 0, -1)):
		return i18n.T("Yesterday", "昨天")
	case at.Year() == today.Year():
		return strconv.Itoa(int(at.Month())) + i18n.T("/", "月") + strconv.Itoa(at.Day()) + i18n.T("", "日")
	}
	return at.Format("2006-1-2")
}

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

func commitTimeTip(commit git.Commit) string {
	at := time.Unix(commit.Time, 0).Format("2006-01-02 15:04")
	if commit.Author == "" {
		return at
	}
	return gitAuthor(commit) + "\n" + at
}
