package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	"jijm/internal/host"
)

type whiteboardGitTool struct {
	target whiteboardGitTarget
	submit func(func())
	ctx    context.Context
	cancel context.CancelFunc
	closed bool

	seq     int
	loading bool
	err     string
	branch  string
	ahead   int
	behind  int
	entries []git.Entry
	commits []git.Commit

	historyTab     bool
	selectedCommit string
	selectedEntry  string

	diffSeq     int
	diffLoading bool
	diffErr     string
	sections    []gitDiffSection
}

func (g *whiteboardGitTool) open(target whiteboardGitTarget, submit func(func())) {
	if g.cancel != nil {
		g.cancel()
	}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.closed = false
	g.target = target
	g.submit = submit
	g.load()
}

func (g *whiteboardGitTool) close() {
	g.closed = true
	if g.cancel != nil {
		g.cancel()
		g.cancel = nil
	}
}

func (g *whiteboardGitTool) load() {
	if g.closed || g.target.Host == nil {
		return
	}
	g.seq++
	seq := g.seq
	g.loading = true
	g.err = ""
	target, ctx, submit := g.target, g.ctx, g.submit
	whiteboardToolRun(submit, func() {
		runCtx, cancel := context.WithTimeout(ctx, gitLoadTimeout)
		defer cancel()
		data := fetchGitHost(runCtx, target.Host, target.Ref, target.Repo, gitLogLimit)
		whiteboardToolSubmit(submit, func() { g.applyLoad(seq, data) })
	})
}

func (g *whiteboardGitTool) applyLoad(seq int, data gitData) {
	if g.closed || seq != g.seq {
		return
	}
	g.loading = false
	g.err = data.Err
	g.branch = data.Status.Branch
	g.ahead, g.behind = data.Status.Ahead, data.Status.Behind
	g.entries = data.Status.Entries
	g.commits = data.Log.Commits

	if g.selectedCommit != "" && !g.hasCommit(g.selectedCommit) {
		g.selectedCommit = ""
	}
	if g.selectedEntry != "" && !g.hasEntry(g.selectedEntry) {
		g.selectedEntry = ""
	}
	if g.selectedCommit == "" && g.selectedEntry == "" {
		switch {
		case len(g.commits) > 0:
			g.historyTab = true
			g.selectCommit(g.commits[0].Hash)
		case len(g.entries) > 0:
			g.historyTab = false
			g.selectEntry(g.entries[0].Path)
		}
	}
}

func (g *whiteboardGitTool) hasCommit(hash string) bool {
	for _, commit := range g.commits {
		if commit.Hash == hash {
			return true
		}
	}
	return false
}

func (g *whiteboardGitTool) hasEntry(path string) bool {
	_, ok := g.entryByPath(path)
	return ok
}

func (g *whiteboardGitTool) entryByPath(path string) (git.Entry, bool) {
	for _, entry := range g.entries {
		if entry.Path == path {
			return entry, true
		}
	}
	return git.Entry{}, false
}

func (g *whiteboardGitTool) selectCommit(hash string) {
	if g.closed || hash == "" {
		return
	}
	g.selectedCommit, g.selectedEntry, g.historyTab = hash, "", true
	g.loadCommitDiff(hash)
}

func (g *whiteboardGitTool) loadCommitDiff(hash string) {
	g.diffSeq++
	seq := g.diffSeq
	g.diffLoading = true
	g.diffErr = ""
	g.sections = nil
	target, ctx, submit := g.target, g.ctx, g.submit
	whiteboardToolRun(submit, func() {
		runCtx, cancel := context.WithTimeout(ctx, gitLoadTimeout)
		defer cancel()
		res, err := target.Host.CommitDiff(runCtx, target.Ref, target.Repo, hash, 0)
		d, msg := gitCommitDiffFromHost(res, err)
		var sections []gitDiffSection
		if msg == "" {
			sections, err = buildGitCommitSections(d)
			if err != nil && msg == "" {
				msg = err.Error()
			}
		}
		whiteboardToolSubmit(submit, func() {
			if g.closed || seq != g.diffSeq || g.selectedCommit != hash {
				return
			}
			g.diffLoading = false
			g.diffErr = msg
			g.sections = sections
		})
	})
}

func (g *whiteboardGitTool) selectEntry(path string) {
	entry, ok := g.entryByPath(path)
	if g.closed || !ok {
		return
	}
	g.selectedEntry, g.selectedCommit, g.historyTab = path, "", false
	g.loadFileDiff(entry)
}

func (g *whiteboardGitTool) loadFileDiff(entry git.Entry) {
	g.diffSeq++
	seq := g.diffSeq
	g.diffLoading = true
	g.diffErr = ""
	g.sections = nil
	target, ctx, submit := g.target, g.ctx, g.submit
	whiteboardToolRun(submit, func() {
		runCtx, cancel := context.WithTimeout(ctx, gitLoadTimeout)
		defer cancel()
		res, err := target.Host.FileDiff(runCtx, target.Ref, target.Repo, host.Entry(entry), 0)
		fd, msg := gitFileDiffFromHost(res, entry, err)
		var sections []gitDiffSection
		if msg == "" {
			sections, err = buildGitDiffSections(fd)
			if err != nil {
				msg = err.Error()
			}
		}
		whiteboardToolSubmit(submit, func() {
			if g.closed || seq != g.diffSeq || g.selectedEntry != entry.Path {
				return
			}
			g.diffLoading = false
			g.diffErr = msg
			g.sections = sections
		})
	})
}

func (g *whiteboardGitTool) view(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		g.viewStatus(c)
		g.viewTabs(c)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("whiteboard git list").Children(func() {
			g.viewList(c)
		})
		hairline(c, t.Border, false)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("whiteboard git diff").Children(func() {
			g.viewDiff(c)
		})
	})
}

func (g *whiteboardGitTool) viewStatus(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(26).Shrink(0).Padding(0, 10).Gap(6).
		AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconBranch).FontSize(11).TextColor(t.TextMuted).Shrink(0)
		branch := g.branch
		if branch == "" {
			branch = "…"
		}
		ui.Text(c, branch).Font("monospace").FontSize(textSize(textCode, 0)).
			TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0).Tooltip(g.target.display())
		if g.ahead > 0 {
			ui.Text(c, "↑"+strconv.Itoa(g.ahead)).Font("monospace").
				FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).Shrink(0)
		}
		if g.behind > 0 {
			ui.Text(c, "↓"+strconv.Itoa(g.behind)).Font("monospace").
				FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).Shrink(0)
		}
		if g.loading {
			ui.Text(c, "读取中…").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Spacer(c)
		whiteboardToolAction(c, iconRefresh, "whiteboard git refresh", "刷新", g.load)
	})
}

func (g *whiteboardGitTool) viewTabs(c *ui.Context) {
	ui.Row(c).FillWidth().Height(26).Shrink(0).Padding(0, 8).Gap(4).Children(func() {
		g.tab(c, "历史", len(g.commits), g.historyTab, func() { g.historyTab = true })
		g.tab(c, "改动", len(g.entries), !g.historyTab, func() { g.historyTab = false })
	})
}

func (g *whiteboardGitTool) tab(c *ui.Context, text string, count int, active bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Height(22).Padding(0, 8).Radius(5).Gap(5).
		Label("whiteboard git tab " + text)
	color := t.TextMuted
	if active {
		b.Background(t.SurfacePressed)
		color = t.Text
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -0.5)).TextColor(color).SingleLine()
		ui.Text(c, strconv.Itoa(count)).Font("monospace").
			FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).SingleLine()
	})
	if b.Clicked() && !active {
		fn()
	}
}

func (g *whiteboardGitTool) viewList(c *ui.Context) {
	t := c.Theme()
	if g.err != "" && len(g.commits) == 0 && len(g.entries) == 0 {
		g.viewError(c, g.err, g.load)
		return
	}
	if g.loading && len(g.commits) == 0 && len(g.entries) == 0 {
		ui.Row(c).Padding(10, 12).Children(func() {
			ui.Text(c, "正在读取 Git…").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		})
		return
	}
	if g.historyTab {
		if len(g.commits) == 0 {
			g.viewEmpty(c, "没有提交")
			return
		}
		for _, commit := range g.commits {
			g.commitRow(c, commit)
		}
		return
	}
	if len(g.entries) == 0 {
		g.viewEmpty(c, "工作区没有改动")
		return
	}
	for _, entry := range g.entries {
		g.entryRow(c, entry)
	}
}

func (g *whiteboardGitTool) commitRow(c *ui.Context, commit git.Commit) {
	t := c.Theme()
	selected := commit.Hash == g.selectedCommit
	b := ui.ButtonBase(c).FillWidth().Height(30).Padding(4, 10).Radius(5).Gap(8).
		Label("whiteboard git commit " + commit.Hash)
	if selected {
		b.Background(t.SurfaceHover)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.Children(func() {
		short := commit.Short
		if short == "" && len(commit.Hash) > 7 {
			short = commit.Hash[:7]
		}
		ui.Text(c, short).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.TextMuted).Width(52).Shrink(0).SingleLine()
		subject := commit.Subject
		if subject == "" {
			subject = "(无提交说明)"
		}
		ui.Text(c, subject).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
			Grow(1).MinWidth(0).SingleLine()
		meta := commit.Author
		if commit.Time > 0 {
			stamp := time.Unix(commit.Time, 0).Format("01-02 15:04")
			if meta != "" {
				meta += " · " + stamp
			} else {
				meta = stamp
			}
		}
		if meta != "" {
			ui.Text(c, meta).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
				Shrink(0).SingleLine()
		}
	})
	if b.Clicked() && !selected {
		g.selectCommit(commit.Hash)
	}
}

func (g *whiteboardGitTool) entryRow(c *ui.Context, entry git.Entry) {
	t := c.Theme()
	selected := entry.Path == g.selectedEntry
	b := ui.ButtonBase(c).FillWidth().Height(28).Padding(4, 10).Radius(5).Gap(8).
		Label("whiteboard git change " + entry.Path).Tooltip(entry.Path)
	if selected {
		b.Background(t.SurfaceHover)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.Children(func() {
		status := strings.TrimSpace(entry.X + entry.Y)
		if status == "" {
			status = "·"
		}
		ui.Text(c, status).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(gitEntryColor(t, status)).Width(22).Shrink(0).SingleLine()
		ui.Text(c, entry.Path).Font("monospace").FontSize(textSize(textCode, -0.5)).
			TextColor(t.Text).Grow(1).MinWidth(0).SingleLine()
	})
	if b.Clicked() && !selected {
		g.selectEntry(entry.Path)
	}
}

func gitEntryColor(t *ui.Theme, status string) ui.Color {
	switch {
	case strings.ContainsAny(status, "D"):
		return t.Danger
	case strings.ContainsAny(status, "A?"):
		return t.Success
	case strings.ContainsAny(status, "M R"):
		return t.Warning
	default:
		return t.TextMuted
	}
}

func (g *whiteboardGitTool) viewDiff(c *ui.Context) {
	t := c.Theme()
	if g.diffLoading {
		ui.Row(c).Padding(10, 12).Children(func() {
			ui.Text(c, "正在读取 diff…").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		})
		return
	}
	if g.diffErr != "" {
		g.viewError(c, g.diffErr, g.retryDiff)
		return
	}
	if g.selectedCommit == "" && g.selectedEntry == "" {
		g.viewEmpty(c, "选择提交或改动查看 diff")
		return
	}
	if len(g.sections) == 0 {
		g.viewEmpty(c, "没有可显示的 diff")
		return
	}
	for i := range g.sections {
		section := &g.sections[i]
		if section.label != "" || section.truncated {
			label, mono := gitSectionLabel(section, "")
			ui.Row(c).FillWidth().Height(24).Shrink(0).Padding(0, 10).
				AlignItems(ui.Center).Children(func() {
				text := ui.Text(c, label).FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine()
				if mono {
					text.Font("monospace").FontSize(textSize(textCode, -1))
				}
				if section.truncated {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("diff 输出已截断")
				}
			})
		}
		if section.state != nil {
			section.state.Theme = gitDiffTheme(t)
			section.state.Font = ui.Font{Family: "monospace", Size: textSize(textCode, -0.5)}
			section.state.Layout = editor.DiffUnified
			section.state.Wrap = true
			editor.DiffView(c, section.state).FillWidth()
			continue
		}
		if section.raw != "" {
			ui.TextArea(c, &section.raw).ReadOnly(true).FillWidth().
				Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(t.Text).
				BorderWidth(0).Background(ui.Transparent).Padding(4, 10)
			continue
		}
		ui.Text(c, section.note).Font("monospace").FontSize(textSize(textCode, -0.5)).
			TextColor(t.TextMuted).Selectable().FillWidth().Padding(6, 10)
	}
}

func (g *whiteboardGitTool) retryDiff() {
	switch {
	case g.selectedCommit != "":
		g.loadCommitDiff(g.selectedCommit)
	case g.selectedEntry != "":
		if entry, ok := g.entryByPath(g.selectedEntry); ok {
			g.loadFileDiff(entry)
		}
	}
}

func (g *whiteboardGitTool) viewError(c *ui.Context, text string, retry func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.Danger).Selectable().FillWidth()
		whiteboardToolAction(c, iconRefresh, "whiteboard git retry", "重试", retry)
	})
}

func (g *whiteboardGitTool) viewEmpty(c *ui.Context, text string) {
	ui.Row(c).FillWidth().Padding(10, 12).Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).
			TextColor(c.Theme().TextMuted).SingleLine()
	})
}
