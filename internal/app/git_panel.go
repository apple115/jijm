package app

import (
	"context"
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
	gitLogLimit    = 20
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
	Err    string
}

// gitDiffRequest names the entry one patch load reads. Its seq is separate
// from the panel load's so a file switch only invalidates the patch.
type gitDiffRequest struct {
	seq   int
	runID string
	on    string
	cwd   string
	entry git.Entry
}

// gitDiffSection is one part of a selected file's patch: its staged
// changes, its working-tree changes, or an untracked file's addition.
// state is nil for a binary patch or output no parser understood, whose
// note says what happened.
type gitDiffSection struct {
	label     string
	note      string
	truncated bool
	state     *editor.DiffState
}

// gitPanelState is the right column's plain data. It lives on the UI
// thread only; background loads hand results back through submit.
type gitPanelState struct {
	open    bool
	loading bool
	pending bool // a newer request waited while one was in flight
	busy    bool // a background load is running
	seq     int
	req     gitRequest
	data    gitData

	statusList ui.ListState
	logList    ui.ListState

	// selectedPath is the status entry whose patch the list shows, and
	// selectedRow its index for statusList.Selected (-1 for none). The
	// path survives a refresh; a changed run or a closed panel clears it.
	selectedPath string
	selectedRow  int

	// diff is the selected file's load. Its seq is independent of the
	// panel load's, so a file switch replaces just the patch.
	diffSeq     int
	diffReq     gitDiffRequest
	diffBusy    bool
	diffPending bool
	diffLoading bool
	diff        git.FileDiff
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
	a.git.seq++
	a.git.pending = false
	a.git.loading = false
	a.git.selectedPath = ""
	a.clearGitDiff()
	a.resetFiles()
	a.stopTerminal()
}

// gitTarget binds the panel to the active project first, because a project
// is itself a directory; without one it follows the selected run.
func (a *App) gitTarget() (gitRequest, bool) {
	if p, ok := a.selectedProject(); ok {
		return gitRequest{runID: "project:" + p.ID, on: p.Machine, cwd: p.Path}, true
	}
	if r, ok := a.selected(); ok {
		return gitRequest{runID: r.ID, on: r.Host, cwd: r.Cwd}, true
	}
	return gitRequest{}, false
}

// syncGitPanel reloads when the panel follows a different project, run,
// host or cwd. refresh calls it after selection settles.
func (a *App) syncGitPanel() {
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
	a.git.seq++
	a.git.data = gitData{}
	a.git.loading = true

	target, ok := a.gitTarget()
	prev := a.git.req
	if !ok || prev.runID != target.runID || prev.on != target.on || prev.cwd != target.cwd {
		// A refresh of the same target keeps the selected file; another
		// target must not show its patch.
		a.git.selectedPath = ""
		a.clearGitDiff()
	}
	if !ok || a.hc == nil {
		a.git.req = gitRequest{seq: a.git.seq}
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

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		data := fetchGit(ctx, repo)
		a.submit(func() {
			a.git.busy = false
			a.applyGitResult(req.seq, data)
			if a.git.pending {
				a.git.pending = false
				a.startGitLoad()
			}
		})
	}()
}

// fetchGit reads the three sections in order, so one machine.exec is in
// flight at a time. The first error wins and keeps git's stderr text; the
// other sections still load.
func fetchGit(ctx context.Context, repo *git.Repo) gitData {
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
	if log, err := repo.Log(ctx, gitLogLimit); err != nil {
		if data.Err == "" {
			data.Err = err.Error()
		}
	} else {
		data.Log = log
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
// is already selected changes nothing.
func (a *App) selectGitEntry(path string) {
	if path == "" || path == a.git.selectedPath {
		return
	}
	a.git.selectedPath = path
	a.loadGitDiff()
}

// clearGitDiff drops the selected file's patch and invalidates any load in
// flight. A later result carries an older seq and is ignored.
func (a *App) clearGitDiff() {
	a.git.diffSeq++
	a.git.diffReq = gitDiffRequest{}
	a.git.diff = git.FileDiff{}
	a.git.diffErr = ""
	a.git.diffLoading = false
	a.git.diffPending = false
	a.git.sections = nil
}

// loadGitDiff starts or queues one patch load for the selected entry.
// Only one is in flight; a newer selection replaces the queued one, as
// the panel load does.
func (a *App) loadGitDiff() {
	if !a.git.open {
		return
	}
	entry, ok := a.selectedGitEntry()
	if !ok {
		a.clearGitDiff()
		return
	}
	a.git.diffSeq++
	a.git.diff = git.FileDiff{}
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

// startGitDiffLoad reads the selected file's patch in one goroutine. It
// never holds a ui.Element; the result comes back as plain data through
// submit.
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
		fd, err := repo.FileDiff(ctx, req.entry)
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
	a.git.diffErr = errText
	a.git.diffLoading = false
	a.git.sections = nil
	sections, err := buildGitDiffSections(fd)
	if err != nil && a.git.diffErr == "" {
		a.git.diffErr = err.Error()
	}
	a.git.sections = sections
}

// buildGitDiffSections turns each part of a file's patch into a DiffView
// state. A binary patch, or output with no hunk to show, becomes a note
// instead of an empty viewer.
func buildGitDiffSections(fd git.FileDiff) ([]gitDiffSection, error) {
	var sections []gitDiffSection
	add := func(label string, d git.Diff) error {
		if d.Text == "" {
			return nil
		}
		patches, err := editor.ParsePatch(d.Text)
		if err != nil {
			return err
		}
		if len(patches) == 0 || patches[0].Binary {
			note := "binary"
			if len(patches) == 0 {
				note = d.Text
			}
			sections = append(sections, gitDiffSection{
				label: label, note: note, truncated: d.Truncated,
			})
			return nil
		}
		state := newGitDiffState()
		state.SetPatch(patches[0])
		sections = append(sections, gitDiffSection{
			label: label, truncated: d.Truncated, state: state,
		})
		return nil
	}
	if fd.Untracked {
		return sections, add("new file", fd.Staged)
	}
	if err := add("staged", fd.Staged); err != nil {
		return sections, err
	}
	return sections, add("working tree", fd.Work)
}

// newGitDiffState is one unified, wrapping viewer: at the panel's 380 DIPs
// a split view would leave each side unreadable.
func newGitDiffState() *editor.DiffState {
	return &editor.DiffState{
		Layout: editor.DiffUnified,
		Wrap:   true,
		Font:   ui.Font{Family: "monospace", Size: 11},
	}
}

func (a *App) gitPanelHeader(c *ui.Context) {
	t := c.Theme()
	st := a.git.data.Status
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGit).FontSize(13).TextColor(t.TextMuted)
		branch := st.Branch
		if branch == "" {
			branch = "git"
		}
		ui.Text(c, branch).Font("monospace").FontSize(11).SingleLine().Grow(1)
		if a.git.loading {
			a.spinner(c, "git", t.TextMuted)
		}
		iconButton(c, iconRefresh, "refresh git", "刷新 Git", a.git.loading, a.loadGit)
		iconButton(c, iconEsc, "close git", "收起 Git", false, a.toggleGitPanel)
	})
}

func (a *App) gitPanelBody(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(6, 12).Children(func() {
		ui.Icon(c, iconGit).FontSize(10).TextColor(t.TextMuted)
		ui.Text(c, gitTrackText(a.git.data.Status)).Font("monospace").
			FontSize(10).TextColor(t.TextMuted).SingleLine().Grow(1)
		if a.git.data.Status.Truncated {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Tooltip("状态输出已截断")
		}
	})
	a.gitErrorText(c)

	entries := a.git.data.Status.Entries
	if n := len(entries); n > 0 {
		cols := []ui.TableColumn{
			{Title: "", ID: "xy", Width: 26, Fixed: true},
			{Title: "", ID: "path"},
		}
		a.git.selectedRow = -1
		for i, e := range entries {
			if e.Path == a.git.selectedPath {
				a.git.selectedRow = i
				break
			}
		}
		a.git.statusList.Selected = &a.git.selectedRow
		table := ui.Table(c, &a.git.statusList, cols, n, func(row, col int) {
			e := entries[row]
			switch col {
			case 0:
				ui.Text(c, e.X+e.Y).Font("monospace").FontSize(10).
					TextColor(gitEntryColor(t, e)).SingleLine()
			case 1:
				path := e.Path
				if e.Orig != "" {
					path = e.Orig + " → " + e.Path
				}
				ui.Text(c, path).Font("monospace").FontSize(10).
					TextColor(t.Text).SingleLine()
			}
		}).Grow(1)
		if table.Changed() && a.git.selectedRow >= 0 && a.git.selectedRow < n {
			a.selectGitEntry(entries[a.git.selectedRow].Path)
		}
	}

	a.gitDiffView(c)
	a.gitStatView(c)
	a.gitLogView(c)
}

// gitDiffView is the selected file's patch. Each part is a mygo DiffView
// that scrolls itself; at 380 DIPs a unified, wrapping layout stays
// readable where a split one would not.
func (a *App) gitDiffView(c *ui.Context) {
	if a.git.selectedPath == "" {
		return
	}
	t := c.Theme()
	ui.Column(c).Grow(2).MinHeight(120).FillWidth().Children(func() {
		ui.Row(c).Gap(6).Padding(6, 12, 2, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFile).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, a.git.selectedPath).Font("monospace").FontSize(10).
				TextColor(t.Text).SingleLine().Grow(1).Tooltip(a.git.selectedPath)
			if a.git.diffLoading {
				a.spinner(c, "git-diff", t.TextMuted)
			}
			if a.git.diffErr != "" {
				iconButton(c, iconRefresh, "retry diff", "重试 diff", false, a.loadGitDiff)
			}
			iconButton(c, iconEsc, "clear diff", "收起 diff", false, a.clearGitSelection)
		})
		if a.git.diffErr != "" {
			ui.Column(c).Gap(2).Padding(0, 12, 4, 12).Children(func() {
				for _, line := range strings.Split(a.git.diffErr, "\n") {
					ui.Text(c, line).Font("monospace").FontSize(10).
						TextColor(t.Danger).Selectable().MaxWidth(gitPanelWidth - 24)
				}
			})
		}
		for i := range a.git.sections {
			section := &a.git.sections[i]
			ui.Row(c).Gap(6).Padding(2, 12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, section.label).FontSize(9).TextColor(t.TextMuted).
					SingleLine().Grow(1)
				if section.truncated {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("diff 输出已截断")
				}
			})
			if section.state != nil {
				editor.DiffView(c, section.state).Grow(1).FillWidth()
				continue
			}
			ui.Text(c, section.note).Font("monospace").FontSize(10).
				TextColor(t.TextMuted).Selectable().MaxWidth(gitPanelWidth - 24)
		}
	})
}

// clearGitSelection closes the patch and returns the panel to status,
// stat and log.
func (a *App) clearGitSelection() {
	a.git.selectedPath = ""
	a.clearGitDiff()
}

func gitEntryColor(t *ui.Theme, e git.Entry) ui.Color {
	if e.X == "?" || e.Y == "?" {
		return t.Warning
	}
	return t.Text
}

func gitTrackText(st git.Status) string {
	line := st.Branch
	if st.Detached {
		line = "HEAD"
	}
	if st.Upstream != "" {
		line += " → " + st.Upstream
	}
	if st.Ahead > 0 {
		line += " ↑" + strconv.Itoa(st.Ahead)
	}
	if st.Behind > 0 {
		line += " ↓" + strconv.Itoa(st.Behind)
	}
	if st.UpstreamGone {
		line += " gone"
	}
	if st.NoCommits {
		line += " (no commits)"
	}
	return line
}

func (a *App) gitStatView(c *ui.Context) {
	text := strings.TrimRight(a.git.data.Stat.Text, "\n")
	if text == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(4, 12, 0, 12).Children(func() {
		ui.Icon(c, iconGit).FontSize(10).TextColor(t.TextMuted)
		if a.git.data.Stat.Truncated {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Tooltip("diff 输出已截断")
		}
	})
	lines := strings.Split(text, "\n")
	height := float32(len(lines))*14 + 4
	if height > 120 {
		height = 120
	}
	ui.Scroll(c).Height(height).Children(func() {
		ui.Column(c).Gap(1).Children(func() {
			for _, line := range lines {
				ui.Text(c, line).Font("monospace").FontSize(10).
					TextColor(t.TextMuted).SingleLine()
			}
		})
	})
}

func (a *App) gitLogView(c *ui.Context) {
	commits := a.git.data.Log.Commits
	if len(commits) == 0 {
		return
	}
	t := c.Theme()
	cols := []ui.TableColumn{
		{Title: "", ID: "hash", Width: 58, Fixed: true},
		{Title: "", ID: "subject"},
	}
	if a.git.data.Log.Truncated {
		ui.Row(c).Gap(6).Padding(4, 12, 0, 12).Children(func() {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Tooltip("log 输出已截断")
		})
	}
	ui.Table(c, &a.git.logList, cols, len(commits), func(row, col int) {
		commit := commits[row]
		switch col {
		case 0:
			ui.Text(c, commit.Short).Font("monospace").FontSize(10).
				TextColor(t.TextMuted).SingleLine()
		case 1:
			ui.Text(c, commit.Subject).FontSize(10).SingleLine().
				Tooltip(commit.Hash)
		}
	}).Grow(1)
}

// gitErrorText keeps stderr as it arrived; each line is its own glyph row.
func (a *App) gitErrorText(c *ui.Context) {
	if a.git.data.Err == "" {
		return
	}
	t := c.Theme()
	ui.Column(c).Gap(2).Padding(6, 12, 4, 12).Children(func() {
		for _, line := range strings.Split(a.git.data.Err, "\n") {
			ui.Text(c, line).Font("monospace").FontSize(10).TextColor(t.Danger).
				Selectable().MaxWidth(gitPanelWidth - 24)
		}
	})
}
