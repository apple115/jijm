package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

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

	if n := len(a.git.data.Status.Entries); n > 0 {
		cols := []ui.TableColumn{
			{Title: "", ID: "xy", Width: 26, Fixed: true},
			{Title: "", ID: "path"},
		}
		ui.Table(c, &a.git.statusList, cols, n, func(row, col int) {
			e := a.git.data.Status.Entries[row]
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
	}

	a.gitStatView(c)
	a.gitLogView(c)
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
