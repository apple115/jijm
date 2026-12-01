package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/model"
)

type gitDiffSectionViewState struct {
	state *editor.DiffState
}

type gitPanelViewState struct {
	statusList ui.ListState
	logList    ui.ListState
}

// iconGitSync is the header's sync glyph: two arrows turning around each
// other, distinct from the refresh action beside it.
var iconGitSync = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 0 1-15.4 6.3L3 16"/><path d="M3 12a9 9 0 0 1 15.4-6.3L21 8"/><path d="M3 21v-5h5"/><path d="M21 3v5h-5"/></svg>`)

// buildGitDiffSections turns each part of a working-tree patch into one
// section per file, so a whole-tree read shows every file under its own
// name. A binary file, a pure rename or mode change, or a directory git
// cannot diff becomes a note instead of an empty viewer.
func buildGitDiffSections(fd model.FileDiff) ([]gitDiffSection, error) {
	var sections []gitDiffSection
	if fd.Untracked {
		return appendGitDiffSections(sections, "new file", fd.Path, fd.Staged, fd.Folds), nil
	}
	sections = appendGitDiffSections(sections, "staged", "", fd.Staged, fd.Folds)
	sections = appendGitDiffSections(sections, "working tree", "", fd.Work, fd.Folds)
	for _, u := range fd.UntrackedEntries {
		sections = appendGitDiffSections(sections, "untracked", u.Path, u.Diff, fd.Folds)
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
func buildGitCommitSections(d model.Diff) ([]gitDiffSection, error) {
	return appendGitDiffSections(nil, "", "", d, nil), nil
}

// appendGitDiffSections splits one diff text at its diff --git boundaries
// and parses each file on its own. When the output was cut inside a hunk,
// the hunks that did parse still show and the incomplete tail is dropped;
// a file nothing could be parsed from keeps its raw text, so a truncated
// patch never turns into nothing but an error.
func appendGitDiffSections(sections []gitDiffSection, label, fallbackPath string, d model.Diff, folds map[string]string) []gitDiffSection {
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
				partLabel(label, patchTitle(p)), p, cut || err != nil, folds))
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
			path := fallbackPath
			if path == "" && len(patches) > 0 {
				path = patches[0].NewName
				if path == "" {
					path = patches[0].OldName
				}
			}
			sections = append(sections, gitDiffSection{
				label: partLabel(label, name), path: path, fold: foldMark(folds, path),
				raw: segment, truncated: d.Truncated,
			})
		}
	}
	return sections
}

// foldMark resolves one section's mark from the paths its patch names. A
// rename keeps the mark either side carries.
func foldMark(folds map[string]string, paths ...string) string {
	for _, path := range paths {
		if path == "" {
			continue
		}
		if mark := folds[path]; mark != "" {
			return mark
		}
	}
	return ""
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
func sectionForPatch(label string, p editor.FilePatch, truncated bool, folds map[string]string) gitDiffSection {
	path := p.NewName
	if path == "" {
		path = p.OldName
	}
	section := gitDiffSection{
		label: label, path: path, fold: foldMark(folds, p.NewName, p.OldName),
		hunks: len(p.Hunks), truncated: truncated,
	}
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
					"远端 host 未开放写入；暂存、提交与推送在这里不可用")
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
	keys := make([]string, len(a.git.data.Worktrees))
	for i, w := range a.git.data.Worktrees {
		keys[i] = "git-wt:" + w.Path
	}
	tr := a.listExitTransition(c, "git-worktrees", keys, listRowExitTransition)
	for _, w := range a.git.data.Worktrees {
		w := w
		selected := samePath(w.Path, current.Path)
		label := "worktree " + w.Path
		ui.Row(c).Key("git-wt:" + w.Path).Transition(tr).
			FillWidth().Gap(1).AlignItems(ui.Center).Children(func() {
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

// gitBranchDeleteAction is one branch row's hover-revealed trash glyph. A
// branch checked out in any worktree cannot be deleted there, so its glyph
// stays disabled and the tooltip says why.
func (a *App) gitBranchDeleteAction(c *ui.Context, sel ui.SelectParts[string], b model.Branch, item ui.Element, busy bool) {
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

// gitWorktreeRemoveAction is one worktree row's hover-revealed trash glyph.
// The main and the current worktree never offer it: neither can be removed
// while the panel lives in one of them.
func (a *App) gitWorktreeRemoveAction(c *ui.Context, sel ui.SelectParts[string], w model.Worktree, item ui.Element, busy bool) {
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
	count := len(entries) + 1
	ui.List(c.Key("git-changes"), &a.git.statusList, count, func(i int) {
		top, bottom := float32(0), float32(2)
		if i == 0 {
			top = 6
		}
		if i == count-1 {
			bottom = 10
		}
		ui.Column(c).FillWidth().Padding(top, 10, bottom, 10).Gap(2).Children(func() {
			if i == 0 {
				a.gitAllChangesRow(c, entries)
				if a.git.allChanges {
					a.gitChangeInlinePatch(c, "全部改动", "")
				}
				return
			}
			e := entries[i-1]
			selected := !a.git.allChanges && e.Path == a.git.selectedPath
			a.gitChangeRow(c, e, selected)
			if selected && !a.git.split {
				a.gitChangeInlinePatch(c, e.Path, e.Path)
			}
		})
	}).Grow(1).MinHeight(0).FillWidth().Label("git change list")
}

// gitAllChangesRow is the whole working tree's row: a quiet, always soft
// row above the files, with the count its data text. Its label keeps the
// count for assistive technology while the row itself reads 全部改动.
func (a *App) gitAllChangesRow(c *ui.Context, entries []model.Entry) {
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
func (a *App) gitChangeRow(c *ui.Context, e model.Entry, selected bool) {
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
		if a.isGitViewed(e.Path) {
			ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Success).Shrink(0).
				Label("git viewed " + e.Path).Tooltip("已读")
		}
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
		// A marked section starts closed; anything without a body to hide
		// stays a one-line note and needs no disclosure.
		foldKind := section.fold
		if foldKind == "" && a.workbenchPage == pageGit && isGeneratedGitFile(section.path) {
			foldKind = "generated"
		}
		folded := foldKind != "" && (section.state != nil || section.raw != "")
		open := true
		if folded {
			open = a.git.folds[gitDiffFoldLabel(section)]
		}
		viewed := section.path != "" && a.isGitViewed(section.path)
		if viewed {
			open = false
		}
		if section.label != "" || section.truncated {
			firstBand := !contextPlaced
			contextPlaced = true
			ui.Row(c).FillWidth().Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center).
				Background(gitSubsurface(t)).BorderWidth(0, 0, 0.5, 0).
				BorderColor(t.Border).Children(func() {
				if folded {
					a.gitDiffFoldControl(c, section, open)
				}
				label, mono := gitSectionLabel(section, title)
				if a.workbenchPage == pageGit {
					if title != "" && len(a.git.sections) == 1 && !section.truncated {
						label = ""
					} else if idx := strings.Index(label, " · "); idx >= 0 {
						label = label[:idx]
					}
				}
				text := ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
					SingleLine().Grow(1).MinWidth(0)
				if mono {
					text.Font("monospace").FontSize(textSize(textCode, -0.5))
				}
				if folded && !open {
					foldText := gitDiffFoldText(section.fold)
					if foldKind == "generated" && section.fold == "" {
						foldText = "生成文件"
					}
					ui.Text(c, foldText).FontSize(textSize(textInterface, -1)).
						TextColor(t.TextMuted).Shrink(0)
				}
				if section.truncated {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("diff 输出已截断")
				}
				if section.path != "" && a.workbenchPage == pageGit {
					vBtn := ui.ButtonBase(c).Height(20).Padding(0, 6).Radius(4).Gap(3).
						AlignItems(ui.Center).Label("toggle viewed " + section.path).
						Tooltip("标记为已读并折叠")
					if viewed {
						vBtn.Background(t.SurfacePressed)
					} else if vBtn.Hovered() {
						vBtn.Background(t.SurfaceHover)
					}
					vBtn.Children(func() {
						fg := t.TextMuted
						if viewed {
							fg = t.Success
						}
						ui.Icon(c, iconCheck).FontSize(10).TextColor(fg)
						ui.Text(c, "已读").FontSize(textSize(textInterface, -2)).TextColor(fg).SingleLine()
					})
					if vBtn.Clicked() {
						a.toggleGitViewed(section.path)
					}
				}
				if firstBand && a.workbenchPage != pageGit {
					a.gitDiffContextSelector(c)
				}
			})
		}
		if (folded || viewed) && !open {
			continue
		}
		if section.state != nil {
			a.applyGitDiffPrefs(c, section)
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

// gitDiffFoldControl is a folded section's disclosure: the same leading
// chevron the chat folds draw, opening and closing the patch below it. It is
// a CollapsibleBase, so Enter and Space toggle it while focused and assistive
// technology sees the expanded state.
func (a *App) gitDiffFoldControl(c *ui.Context, section *gitDiffSection, open bool) {
	t := c.Theme()
	key := gitDiffFoldLabel(section)
	tip := "展开" + gitDiffFoldText(section.fold)
	if open {
		tip = "收起" + gitDiffFoldText(section.fold)
	}
	parts := ui.CollapsibleBase(c.Key(key), &open)
	trigger := parts.Trigger.Padding(3).Radius(4).Label(key).Tooltip(tip).Shrink(0).
		Children(func() {
			ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).
				Rotate(chatDisclosureAngle(open))
		})
	if trigger.Hovered() {
		trigger.Background(t.SurfaceHover)
	}
	if trigger.Changed() {
		if a.git.folds == nil {
			a.git.folds = make(map[string]bool)
		}
		a.git.folds[key] = open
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

// gitSubsurface is the quiet band of an inline patch, a step up from the
// panel face.
// gitSubsurface is the card a patch or a commit's band sits on: one step of
// paper above the inspector's page, so an opened commit reads as a sheet
// laid on the page rather than a tinted band across it.
func gitSubsurface(t *ui.Theme) ui.Color {
	return raisedSurface(t)
}

// gitEntryColor reads the porcelain pair as the artboard's marks do:
// added is the success color, modified and renamed warning, deleted
// danger, an untracked entry quiet, and the rest plain text.
func gitEntryColor(t *ui.Theme, e model.Entry) ui.Color {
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

// gitTrackSpans colors the branch line: the branch is the header's one
// piece of text, where it tracks is muted, and commits ahead are the
// success color, as the artboard's head does.
func gitTrackSpans(t *ui.Theme, st model.Status) []ui.Span {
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
		a.gitHistoryList(c)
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
