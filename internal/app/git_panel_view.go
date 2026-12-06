package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/model"
	jui "jijm/internal/ui"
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
		language := limnEditorLanguage(path)
		section.state.Old.SetLanguage(language)
		section.state.New.SetLanguage(language)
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
				a.gitMoreRow(c, jui.IconCheck, "commit staged changes", "提交", commitTip,
					staged == 0 || busy, a.openGitCommit)
				a.gitMoreRow(c, jui.IconPlus, "stage all changes", "全部暂存", "暂存工作区的全部改动",
					busy, a.stageAllGit)
				a.gitMoreRow(c, jui.IconMinus, "unstage all changes", "全部取消暂存", "取消暂存全部已暂存改动",
					busy, a.unstageAllGit)
				a.gitMoreRow(c, jui.IconDownload, "stash changes", "全部 stash",
					"把未提交的已跟踪改动收进 stash（不含未跟踪文件）", busy, a.openGitStashConfirm)
				jui.Hairline(c, t.Border, false)
			}
			a.gitMoreRow(c, jui.IconClock, "git history", "历史", "查看提交历史", false, func() {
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
			jui.Hairline(c, t.Border, false)
			a.gitMoreRow(c, jui.IconRefresh, "refresh git", "刷新", "刷新 Git", a.git.loading,
				a.refreshGitPanel)
			a.gitMoreRow(c, jui.IconEsc, "close git", "关闭检查器", "收起检查器", false,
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
	tr := a.listExitTransition(c, "git-worktrees", keys, jui.ListRowExitTransition)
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
					ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.Accent).
						Label("current worktree").Shrink(0)
				} else {
					ui.Box(c).Width(10).Shrink(0)
				}
				ui.Icon(c, jui.IconFolder).FontSize(11).TextColor(t.TextMuted).Shrink(0)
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
				gitRowAction(c, jui.IconTrash, "remove worktree "+w.Path, "移除 worktree", busy, func() {
					a.git.moreOpen = false
					a.requestGitWorktreeRemove(w.Path)
				})
			}
		})
	}
	a.gitMoreRow(c, jui.IconPlus, "new worktree", "新建 worktree",
		"新建一个 worktree 并切换过去", busy, a.openGitWorktreeCreate)
}

// gitMoreRow is one quiet row in the Git overflow. Choosing one closes the
// menu before the action runs so a dialog never opens under the popover.
func (a *App) gitMoreRow(c *ui.Context, ic *ui.SVG, label, text, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).FillWidth().Height(jui.RowHeightList).Padding(0, 8).Radius(6).Gap(8).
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
		ui.Icon(c, jui.IconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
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
					ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.Accent).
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
		jui.DialogRule(c)
		newBtn := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 6).Radius(4).Gap(6).
			Label("new branch").Tooltip("从当前 HEAD 新建分支并切换").Disabled(branchBusy)
		newBtn.Children(func() {
			ui.Icon(c, jui.IconPlus).FontSize(10).TextColor(t.TextMuted).Shrink(0)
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
		gitRowAction(c, jui.IconTrash, "delete branch "+b.Name, tip, busy || checkedOut, func() {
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
			ui.Icon(c, jui.IconFolder).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			// The header shares its width with the branch and the actions;
			// a long directory name ellipsizes instead of crowding them out.
			ui.Text(c, worktreeName(current)).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(t.Text).SingleLine().MaxWidth(100).MinWidth(0)
			ui.Icon(c, jui.IconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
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
					ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.Accent).
						Label("current worktree").Shrink(0)
				} else {
					ui.Box(c).Width(12).Shrink(0)
				}
				ui.Icon(c, jui.IconFolder).FontSize(10).TextColor(t.TextMuted).Shrink(0)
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
		jui.DialogRule(c)
		newBtn := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 6).Radius(4).Gap(6).
			Label("new worktree").Tooltip("新建一个 worktree 并切换过去").Disabled(busy)
		newBtn.Children(func() {
			ui.Icon(c, jui.IconPlus).FontSize(10).TextColor(t.TextMuted).Shrink(0)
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
		ui.Icon(c, jui.IconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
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
		gitRowAction(c, jui.IconTrash, "remove worktree "+w.Path, "移除 worktree", busy, func() {
			sel.SetOpen(false)
			a.requestGitWorktreeRemove(w.Path)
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
		ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Danger).Shrink(0)
		ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
			for _, line := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
				ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
					TextColor(t.Danger).Selectable().FillWidth()
			}
		})
		jui.IconButton(c, jui.IconEsc, "dismiss git action error", "关闭提示", false, func() {
			a.git.actionErr = ""
			a.git.write.err = ""
		}).Width(22).Height(22)
	})
}

// gitAllChangesRow is the whole working tree's row: a quiet, always soft
// row above the files, with the count its data text. Its label keeps the
// count for assistive technology while the row itself reads 全部改动.
func (a *App) gitAllChangesRow(c *ui.Context, entries []model.Entry) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Height(jui.RowHeightList).Padding(0, 8).Radius(6).Gap(7).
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
	row := ui.ButtonBase(c).FillWidth().Height(jui.RowHeightList).Padding(0, 8).Radius(6).Gap(6).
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
			ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Success).Shrink(0).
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
				gitRowAction(c, jui.IconMinus, "unstage "+e.Path, "取消暂存", busy,
					func() { a.unstageGitPath(e.Path) })
			}
			if gitEntryWorktree(e) {
				gitRowAction(c, jui.IconPlus, "stage "+e.Path, "暂存", busy,
					func() { a.stageGitPath(e.Path) })
			}
			if gitEntryDiscardable(e) {
				gitRowAction(c, jui.IconTrash, "discard "+e.Path, "丢弃未暂存的修改", busy,
					func() { a.requestGitDiscard(e.Path) })
			}
			if e.Y != "D" && !a.chatIsRemote(a.active()) {
				// A deleted file has nothing to open; every other local
				// change opens its path in the Files panel. A paired host's
				// entry names the host's path, which this machine cannot open.
				gitRowAction(c, jui.IconFile, "open file "+e.Path, "在文件面板中打开", false,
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
				jui.IconButton(c, jui.IconRefresh, "retry diff", "重试 diff", false, a.loadGitDiff).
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
					ui.Icon(c, jui.IconAlert).FontSize(10).TextColor(t.Warning).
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
						ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(fg)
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
			ui.Icon(c, jui.IconDown).FontSize(11).TextColor(t.TextMuted).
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
		ui.Icon(c, jui.IconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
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
					ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.Accent).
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
	return jui.RaisedSurface(t)
}
