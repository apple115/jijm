package app

import (
	"context"
	"strconv"
	"strings"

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
	changesFirst   bool
	selectedCommit string
	selectedEntry  string
	selectedFile   int
	filePicker     bool

	diffSeq     int
	diffLoading bool
	diffErr     string
	sections    []gitDiffSection
	stats       map[string]whiteboardGitStat
	totalStat   whiteboardGitStat
}

type whiteboardGitStat struct {
	add int
	del int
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
		if g.changesFirst {
			g.historyTab = false
			if len(g.entries) > 0 {
				g.selectEntry(g.entries[0].Path)
			}
		} else {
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
		total, byFile := whiteboardPatchStats(d.Text)
		whiteboardToolSubmit(submit, func() {
			if g.closed || seq != g.diffSeq || g.selectedCommit != hash {
				return
			}
			g.diffLoading = false
			g.diffErr = msg
			g.sections = sections
			g.stats, g.totalStat = byFile, total
			g.selectedFile = 0
			g.filePicker = false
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
		total, byFile := whiteboardPatchStats(fd.Staged.Text + fd.Work.Text)
		whiteboardToolSubmit(submit, func() {
			if g.closed || seq != g.diffSeq || g.selectedEntry != entry.Path {
				return
			}
			g.diffLoading = false
			g.diffErr = msg
			g.sections = sections
			g.stats, g.totalStat = byFile, total
			g.selectedFile = 0
			g.filePicker = false
		})
	})
}

func (g *whiteboardGitTool) view(c *ui.Context) {
	if g.err != "" && len(g.commits) == 0 && len(g.entries) == 0 {
		g.viewState(c, g.err, true, g.load)
		return
	}
	if g.loading && len(g.commits) == 0 && len(g.entries) == 0 {
		g.viewState(c, "正在读取 Git…", false, nil)
		return
	}
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Padding(4, 14, 14, 14).Gap(14).Children(func() {
		ui.Column(c).Label("whiteboard git list").Width(208).Shrink(0).FillHeight().
			Children(func() {
				ui.Scroll(c).FillWidth().FillHeight().MinHeight(0).Label("whiteboard git commit list").
					Children(func() {
						g.viewList(c)
					})
			})
		ui.Column(c).Label("whiteboard git detail").Grow(1).MinWidth(0).FillHeight().
			Children(func() {
				g.viewSummary(c)
				g.viewDiff(c)
			})
	})
}

func (g *whiteboardGitTool) viewList(c *ui.Context) {
	t := c.Theme()
	branch := g.branch
	if branch == "" {
		branch = "…"
	}
	ui.Row(c).FillWidth().Height(26).Shrink(0).Padding(0, 6).Gap(6).AlignItems(ui.Center).
		Label("whiteboard git branch").Children(func() {
		ui.Icon(c, iconBranch).FontSize(10).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, branch).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0).Tooltip(g.target.display())
		if g.ahead > 0 {
			ui.Text(c, "↑"+strconv.Itoa(g.ahead)).Font("monospace").
				FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).Shrink(0)
		}
		if g.behind > 0 {
			ui.Text(c, "↓"+strconv.Itoa(g.behind)).Font("monospace").
				FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).Shrink(0)
		}
		if g.loading {
			ui.Icon(c, iconLoader).FontSize(10).TextColor(t.TextMuted)
		}
	})
	if len(g.entries) > 0 {
		selected := !g.historyTab
		b := ui.ButtonBase(c).FillWidth().Height(30).Radius(6).Padding(4, 8).Gap(7).
			AlignItems(ui.Center).Label("whiteboard git changes").Tooltip("工作区改动")
		b.Children(func() {
			ui.Text(c, "工作区改动").FontSize(textSize(textInterface, -1)).TextColor(t.Text).
				Grow(1).MinWidth(0).SingleLine()
			ui.Text(c, strconv.Itoa(len(g.entries))).Font("monospace").
				FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).SingleLine()
		})
		if selected {
			b.Background(t.SurfaceHover)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !selected {
			g.historyTab = false
			g.selectedCommit = ""
			g.selectedEntry = ""
			if len(g.entries) > 0 {
				g.selectEntry(g.entries[0].Path)
			}
		}
	}
	if !g.historyTab {
		if len(g.entries) == 0 {
			ui.Text(c, "工作区没有改动").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).Padding(8, 6)
		} else {
			for _, entry := range g.entries {
				g.entryRow(c, entry)
			}
		}
	}
	if len(g.commits) == 0 {
		if g.historyTab {
			ui.Text(c, "没有提交").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).Padding(8, 6)
		}
		return
	}
	for _, commit := range g.commits {
		g.commitRow(c, commit)
	}
}

func (g *whiteboardGitTool) commitRow(c *ui.Context, commit git.Commit) {
	t := c.Theme()
	selected := commit.Hash == g.selectedCommit
	b := ui.ButtonBase(c).FillWidth().Height(32).Padding(4, 8).Radius(6).Gap(8).
		AlignItems(ui.Center).Label("whiteboard git commit " + commit.Hash)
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
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			subject := commit.Subject
			if subject == "" {
				subject = "(无提交说明)"
			}
			ui.Text(c, subject).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				Grow(1).MinWidth(0).SingleLine()
			ui.Text(c, short).Font("monospace").FontSize(textSize(textCode, -2)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		})
	})
	if b.Clicked() && !selected {
		g.selectCommit(commit.Hash)
	}
}

func (g *whiteboardGitTool) entryRow(c *ui.Context, entry git.Entry) {
	t := c.Theme()
	selected := entry.Path == g.selectedEntry
	b := ui.ButtonBase(c).FillWidth().Height(28).Padding(4, 8).Radius(6).Gap(7).
		AlignItems(ui.Center).Label("whiteboard git change " + entry.Path).Tooltip(entry.Path)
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
		ui.Text(c, status).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(gitEntryColor(t, status)).Width(16).Shrink(0).SingleLine()
		ui.Text(c, entry.Path).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine()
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

// viewSummary is the one line above the Diff: file picker, delta summary and
// refresh.
func (g *whiteboardGitTool) viewSummary(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(30).Shrink(0).Padding(0, 2).Gap(8).AlignItems(ui.Center).
		Children(func() {
			section := g.currentSection()
			label := "全部改动"
			if section != nil {
				label = firstNonEmpty(section.path, section.label)
			}
			if len(g.sections) > 1 {
				b := ui.ButtonBase(c).Key("whiteboard git file picker").Height(24).Radius(5).
					Padding(1, 5).Gap(4).AlignItems(ui.Center).Label("whiteboard git file picker").
					Tooltip("选择改动文件")
				b.Children(func() {
					ui.Text(c, label).Font("monospace").FontSize(textSize(textCode, -1)).
						TextColor(t.Text).SingleLine().MaxWidth(240)
					ui.Icon(c, iconChevronDown).FontSize(8).TextColor(t.TextMuted).Shrink(0)
				})
				if b.Hovered() || g.filePicker {
					b.Background(t.SurfaceHover)
				}
				if b.Clicked() {
					g.filePicker = !g.filePicker
				}
				workbenchPopover(c, b, &g.filePicker, func() { g.viewFilePicker(c) })
			} else {
				ui.Text(c, label).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0).MaxWidth(260)
			}
			stat := g.totalStat
			if section != nil {
				stat = g.sectionStat(*section)
			}
			if stat.add > 0 || stat.del > 0 || section != nil {
				ui.Text(c, "+"+strconv.Itoa(stat.add)).Font("monospace").
					FontSize(textSize(textCode, -1.5)).TextColor(t.Success).Shrink(0)
				ui.Text(c, "−"+strconv.Itoa(stat.del)).Font("monospace").
					FontSize(textSize(textCode, -1.5)).TextColor(t.Danger).Shrink(0)
			}
			ui.Spacer(c)
			whiteboardToolAction(c, iconRefresh, "whiteboard git refresh", "刷新", g.load)
		})
}

func (g *whiteboardGitTool) viewFilePicker(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(360).MaxHeight(300).Padding(6).Gap(1).
		Label("whiteboard git file picker panel").Children(func() {
		for i := range g.sections {
			section := &g.sections[i]
			selected := i == g.selectedFile
			b := ui.ButtonBase(c).Key("whiteboard git file "+strconv.Itoa(i)).
				FillWidth().Height(28).Radius(5).Padding(3, 7).Gap(6).
				Label("whiteboard git file " + strconv.Itoa(i))
			b.Children(func() {
				ui.Text(c, firstNonEmpty(section.path, section.label)).Font("monospace").
					FontSize(textSize(textCode, -1)).TextColor(t.Text).Grow(1).MinWidth(0).SingleLine()
				stat := g.sectionStat(*section)
				ui.Text(c, "+"+strconv.Itoa(stat.add)).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(t.Success).Shrink(0)
				ui.Text(c, "−"+strconv.Itoa(stat.del)).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(t.Danger).Shrink(0)
			})
			if selected {
				b.Background(t.SurfaceHover)
			} else if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				g.selectedFile = i
				g.filePicker = false
			}
		}
	})
}

func (g *whiteboardGitTool) currentSection() *gitDiffSection {
	if len(g.sections) == 0 {
		return nil
	}
	if g.selectedFile < 0 || g.selectedFile >= len(g.sections) {
		g.selectedFile = 0
	}
	return &g.sections[g.selectedFile]
}

func (g *whiteboardGitTool) sectionStat(section gitDiffSection) whiteboardGitStat {
	if g.stats != nil {
		for _, key := range []string{section.path, section.label} {
			if key == "" {
				continue
			}
			if stat, ok := g.stats[key]; ok {
				return stat
			}
		}
	}
	return g.totalStat
}

func (g *whiteboardGitTool) viewDiff(c *ui.Context) {
	t := c.Theme()
	if g.diffLoading {
		g.viewState(c, "正在读取 diff…", false, nil)
		return
	}
	if g.diffErr != "" {
		g.viewState(c, g.diffErr, true, g.retryDiff)
		return
	}
	section := g.currentSection()
	if section == nil {
		if g.selectedCommit == "" && g.selectedEntry == "" {
			g.viewState(c, "选择提交或改动查看 diff", false, nil)
			return
		}
		g.viewState(c, "没有可显示的 diff", false, nil)
		return
	}
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(0, 2, 2, 2).Children(func() {
		panel := ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(8, 10).Radius(10).
			Background(t.SurfaceHover)
		panel.Children(func() {
			if section.state != nil {
				section.state.Theme = gitDiffTheme(t)
				section.state.Font = ui.Font{Family: "monospace", Size: textSize(textCode, -0.5)}
				section.state.Layout = editor.DiffUnified
				section.state.Wrap = true
				ui.Scroll(c).FillWidth().FillHeight().MinHeight(0).
					Label("whiteboard git diff scroll").Children(func() {
					editor.DiffView(c, section.state).FillWidth()
				})
				return
			}
			if section.raw != "" {
				ui.Scroll(c).FillWidth().FillHeight().MinHeight(0).
					Label("whiteboard git raw scroll").Children(func() {
					ui.TextArea(c, &section.raw).ReadOnly(true).FillWidth().
						Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(t.Text).
						BorderWidth(0).Background(ui.Transparent).Padding(0)
				})
				return
			}
			ui.Text(c, section.note).Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(t.TextMuted).Selectable().FillWidth()
		})
	})
}

func (g *whiteboardGitTool) viewState(c *ui.Context, text string, isErr bool, retry func()) {
	t := c.Theme()
	color := t.TextMuted
	if isErr {
		color = t.Danger
	}
	ui.Column(c).FillWidth().FillHeight().Center().Gap(6).Padding(10, 12).Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(color).Selectable().MaxWidth(480)
		if retry != nil {
			whiteboardTextAction(c, "whiteboard git retry", "重试", "重新读取", retry)
		}
	})
}

// whiteboardPatchStats counts added and removed lines per file in one patch.
func whiteboardPatchStats(text string) (whiteboardGitStat, map[string]whiteboardGitStat) {
	byFile := make(map[string]whiteboardGitStat)
	var total whiteboardGitStat
	current := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			fields := strings.Fields(line)
			current = ""
			if len(fields) >= 4 {
				current = strings.TrimPrefix(fields[3], "b/")
			}
			if current != "" {
				byFile[current] = whiteboardGitStat{}
			}
			continue
		}
		if strings.HasPrefix(line, "+++ ") {
			if current == "" {
				current = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(line, "+++ ")), "b/")
			}
			continue
		}
		if strings.HasPrefix(line, "--- ") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			total.add++
			if current != "" {
				stat := byFile[current]
				stat.add++
				byFile[current] = stat
			}
		case strings.HasPrefix(line, "-"):
			total.del++
			if current != "" {
				stat := byFile[current]
				stat.del++
				byFile[current] = stat
			}
		}
	}
	return total, byFile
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
