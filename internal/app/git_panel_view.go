package app

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

type gitDiffSectionViewState struct {
	state *editor.DiffState
}

type gitPanelViewState struct {
}

// iconGitSync is the header's sync glyph: two arrows turning around each
// other, distinct from the refresh action beside it.
var iconGitSync = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none"><path d="M4.03 11.303A8 8 0 0 1 16.589 5.447" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M15.457 2.135L16.589 5.447L13.277 6.578" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M19.97 12.697A8 8 0 0 1 7.411 18.553" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M8.543 21.865L7.411 18.553L10.723 17.422" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)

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
			note:      i18n.T("Too many changes; showing only part of the content", "改动过多，部分内容未显示"),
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
		Font:   editor.Font{Family: "monospace", Size: textSize(textCode, -0.5)},
		// The artboard's 20 DIP diff rhythm at this size.
		LineHeight: 1.74,
	}
}

// gitMorePanel is the header's overflow list. The first group is the old
// action row (now including commit, which had no other home), then history,
// sync and worktree, then refresh and close.
func (a *App) gitMorePanel() {
	busy := a.git.write.busy || a.git.branchSwitching
	staged := len(a.stagedGitEntries())
	ui.ScrollView().Style(s.MaxHeight(460)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
		ui.Column().Style(s.Width(230), s.Gap(jui.SpaceTight)).Children(func() {
			if a.gitCanWrite() {
				commitTip := i18n.T("Commit staged changes", "提交已暂存的改动")
				if staged == 0 {
					commitTip = i18n.T("Stage changes first", "先暂存改动")
				}
				a.gitMoreRow(jui.IconCheck, "commit staged changes", i18n.T("Commit", "提交"), commitTip,
					staged == 0 || busy, a.openGitCommit)
				a.gitMoreRow(jui.IconPlus, "stage all changes", i18n.T("Stage all", "全部暂存"), i18n.T("Stage all working-tree changes", "暂存工作区的全部改动"),
					busy, a.stageAllGit)
				a.gitMoreRow(jui.IconMinus, "unstage all changes", i18n.T("Unstage all", "全部取消暂存"), i18n.T("Unstage all staged changes", "取消暂存全部已暂存改动"),
					busy, a.unstageAllGit)
				a.gitMoreRow(jui.IconDownload, "stash changes", i18n.T("Stash all", "全部 stash"),
					i18n.T("Stash uncommitted tracked changes (untracked files excluded)", "把未提交的已跟踪改动收进 stash（不含未跟踪文件）"), busy, a.openGitStashConfirm)
				jui.Hairline(s.Palette.Border, false)
			}
			a.gitMoreRow(jui.IconClock, "git history", i18n.T("History", "历史"), i18n.T("View commit history", "查看提交历史"), false, func() {
				a.git.historyTab = true
			})
			if a.gitCanWrite() {
				a.gitMoreRow(iconGitSync, "git sync fetch", i18n.T("Fetch", "获取"),
					i18n.T("Update remote refs without touching the working tree", "更新远程分支引用，不改动工作区"), busy, a.startGitFetch)
				a.gitMoreRow(iconGitSync, "git sync pull", i18n.T("Pull", "拉取"),
					i18n.T("Fast-forward only; diverged branches need manual handling", "仅快进；分叉时需手动处理"), busy, a.openGitPullConfirm)
				a.gitMoreRow(iconGitSync, "git sync push", i18n.T("Push", "推送"),
					gitPushHint(a), busy, a.openGitPushConfirm)
				a.gitMoreWorktrees(busy)
			}
			jui.Hairline(s.Palette.Border, false)
			a.gitMoreRow(jui.IconRefresh, "refresh git", i18n.T("Refresh", "刷新"), i18n.T("Refresh Git", "刷新 Git"), a.git.loading,
				a.refreshGitPanel)
			a.gitMoreRow(jui.IconEsc, "close git", i18n.T("Close inspector", "关闭检查器"), i18n.T("Collapse inspector", "收起检查器"), false,
				a.toggleGitPanel)
		})
	})
}

// gitMoreWorktrees lists the repository's worktrees in the overflow, with
// the current one checked, and the one way to create another.
func (a *App) gitMoreWorktrees(busy bool) {
	if len(a.git.data.Worktrees) == 0 {
		return
	}
	current, ok := a.currentWorktree()
	if !ok {
		return
	}

	keys := make([]string, len(a.git.data.Worktrees))
	for i, w := range a.git.data.Worktrees {
		keys[i] = "git-wt:" + w.Path
	}
	tr := a.listExitTransition("git-worktrees", keys, jui.ListRowExitMotion())
	ui.For(a.git.data.Worktrees, func(w model.Worktree) string { return w.Path }, func(w model.Worktree) {
		selected := samePath(w.Path, current.Path)
		label := "worktree " + w.Path
		ui.Row().Style(tr, s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Align(s.Center)).Children(func() {
			b := ui.ButtonBase().Style(s.Grow(1), s.MinWidth(0), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space8),
				s.When(selected || busy, s.Opacity(0.5)),
				s.When(!selected && !busy, s.Hover(s.Background(s.Palette.SurfaceHover)))).
				Label(label).Tooltip(w.Path).Disabled(selected || busy)
			b.Children(func() {
				if selected {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.Accent), s.NoShrink(true)).Label("current worktree")
				} else {
					ui.Box().Style(s.Width(10), s.NoShrink(true))
				}
				ui.Icon(jui.IconFolder).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(worktreeName(w)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
					Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if w.Branch != "" {
					ui.Text(w.Branch).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.MaxWidth(90), s.NoShrink(true))
				}
			})
			b.OnClick(func() {
				if selected || busy {
					return
				}
				a.git.moreOpen = false
				a.selectGitWorktree(w.Path)
				a.publishUI()
			})
			// A linked, non-current worktree keeps its removal here, where the
			// old header selector used to hide it behind a hover.
			if !w.Main && !selected {
				gitRowAction(jui.IconTrash, "remove worktree "+w.Path, i18n.T("Remove worktree", "移除 worktree"), busy, func() {
					a.git.moreOpen = false
					a.requestGitWorktreeRemove(w.Path)
					a.publishUI()
				})
			}
		})
	})
	a.gitMoreRow(jui.IconPlus, "new worktree", i18n.T("New worktree", "新建 worktree"),
		i18n.T("Create a worktree and switch to it", "新建一个 worktree 并切换过去"), busy, a.openGitWorktreeCreate)
}

// gitMoreRow is one quiet row in the Git overflow. Choosing one closes the
// menu before the action runs so a dialog never opens under the popover.
func (a *App) gitMoreRow(ic *ui.SVG, label, text, tip string, disabled bool, fn func()) {
	b := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
		s.When(!disabled, s.Hover(s.Background(s.Palette.SurfaceHover))),
		s.Disabled(s.Opacity(0.35))).
		Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
	})
	b.OnClick(func() {
		if disabled {
			return
		}
		a.git.moreOpen = false
		fn()
		a.publishUI()
	})
}

// gitBranchSelector makes the branch name a drop-down of the local
// branches, the current one checked and in the accent. Choosing one runs
// git switch in the worktree the panel shows; while it runs the trigger is
// disabled and one small spinner stands beside it.
func (a *App) gitBranchSelector(currentBranch string) {
	choice := ui.NewSignal(currentBranch)
	branchBusy := a.git.branchSwitching || a.git.write.busy
	sel := ui.SelectBase(choice)
	trigger := sel.Trigger.Style(s.Height(24), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.MinWidth(0), s.Shrink(1),
		s.When(!branchBusy, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label("git branch").Tooltip(i18n.T("Switch branch", "切换分支")).Disabled(branchBusy)
	trigger.Children(func() {
		ui.Text(currentBranch).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
			Text), s.SingleLine(true), s.MaxWidth(110), s.MinWidth(0))
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		row := 0
		ui.For(a.git.data.Branches, func(b model.Branch) string { return b.Name }, func(b model.Branch) {
			i := row
			row++
			isCurrent := b.Name == currentBranch || (currentBranch == "" && b.Current)
			item := sel.Item(b.Name).Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.Focused(s.Background(s.Palette.SurfaceHover)), jui.ItemStagger(i), jui.ItemColorMotion()).
				Label("git branch option " + b.Name).Tooltip(branchTip(b))
			item.Group()
			item.Children(func() {
				if isCurrent {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.Accent), s.NoShrink(true)).Label("current branch")
				} else {
					ui.Box().Style(s.Width(12), s.NoShrink(true))
				}
				nameColor := s.Palette.Text
				if isCurrent {
					nameColor = s.Palette.Accent
				}
				ui.Text(b.Name).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(nameColor), s.SingleLine(true), s.Grow(1))
				if b.Upstream != "" {
					ui.Text(b.Upstream).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.MaxWidth(120))
				}
				if !isCurrent {
					a.gitBranchDeleteAction(sel, b, item, branchBusy)
				}
			})
		})
		jui.DialogRule()
		newBtn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space8),
			s.When(branchBusy, s.Opacity(0.35)),
			s.When(!branchBusy, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Label("new branch").Tooltip(i18n.T("Create a branch from HEAD and switch to it", "从当前 HEAD 新建分支并切换")).Disabled(branchBusy)
		newBtn.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("New branch", "新建分支")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
		})
		newBtn.OnClick(func() {
			if branchBusy {
				return
			}
			sel.Close()
			a.openGitBranchCreate()
			a.publishUI()
		})
	})
	sel.Trigger.OnChange(func() {
		a.switchGitBranch(choice.Peek())
		a.publishUI()
	})
	if a.git.branchSwitching {
		a.spinner("git-branch", s.Palette.TextMuted)
	}
}

// gitBranchDeleteAction is one branch row's hover-revealed trash glyph. A
// branch checked out in any worktree cannot be deleted there, so its glyph
// stays disabled and the tooltip says why.
func (a *App) gitBranchDeleteAction(sel *ui.SelectParts[string], b model.Branch, item ui.Element, busy bool) {
	checkedOut := a.gitBranchCheckedOut(b.Name)
	tip := i18n.T("Delete branch", "删除分支")
	if checkedOut {
		tip = i18n.T("This branch is checked out in a worktree", "该分支已在 worktree 中检出")
	}
	actions := ui.Row().Style(s.Align(s.Center), s.Gap(jui.SpaceTight), s.NoShrink(true), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)), s.When(busy || a.mobileMode, s.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).Tooltip(tip)
	actions.Children(func() {
		gitRowAction(jui.IconTrash, "delete branch "+b.Name, tip, busy || checkedOut, func() {
			sel.Close()
			a.requestGitBranchDelete(b.Name)
			a.publishUI()
		})
	})
}

// gitWorktreeSelector switches the panel to another worktree of the same
// repository. It reads as a control, folder glyph, name and chevron in a
// bordered trigger, and shows whenever the worktree list loaded: its popup
// also hosts the new-worktree action, which a repository with one checkout
// still needs. A failed list hides it without touching the other sections.
func (a *App) gitWorktreeSelector() {
	worktrees := a.git.data.Worktrees
	if len(worktrees) == 0 {
		return
	}

	current, ok := a.currentWorktree()
	if !ok {
		return
	}
	busy := a.git.write.busy || a.git.branchSwitching
	choice := ui.NewSignal(current.Path)
	sel := ui.SelectBase(choice)
	trigger := sel.Trigger.Style(s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.MinWidth(0), s.Shrink(1),
		s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("worktree").Tooltip(i18n.T("Switch worktree", "切换 worktree"))
	trigger.Children(func() {
		ui.Icon(jui.IconFolder).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		// The header shares its width with the branch and the actions;
		// a long directory name ellipsizes instead of crowding them out.
		ui.Text(worktreeName(current)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
			Text), s.SingleLine(true), s.MaxWidth(100), s.MinWidth(0))
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		row := 0
		ui.For(worktrees, func(w model.Worktree) string { return w.Path }, func(w model.Worktree) {
			i := row
			row++
			isCurrent := samePath(w.Path, current.Path)
			item := sel.Item(w.Path).Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.Focused(s.Background(s.Palette.SurfaceHover)), jui.ItemStagger(i), jui.ItemColorMotion()).Tooltip(w.Path)
			item.Group()
			item.Children(func() {
				if isCurrent {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.Accent), s.NoShrink(true)).Label("current worktree")
				} else {
					ui.Box().Style(s.Width(12), s.NoShrink(true))
				}
				ui.Icon(jui.IconFolder).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				nameColor := s.Palette.Text
				if isCurrent {
					nameColor = s.Palette.Accent
				}
				ui.Text(worktreeName(w)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(nameColor), s.SingleLine(true), s.Grow(1))
				if w.Branch != "" {
					// The branch each worktree has checked out, dim, so the
					// list says what a switch would land on.
					ui.Text(w.Branch).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.MaxWidth(120))
				}
				if !w.Main && !isCurrent {
					a.gitWorktreeRemoveAction(sel, w, item, busy)
				}
			})
		})
		jui.DialogRule()
		newBtn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space8),
			s.When(busy, s.Opacity(0.35)),
			s.When(!busy, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Label("new worktree").Tooltip(i18n.T("Create a worktree and switch to it", "新建一个 worktree 并切换过去")).Disabled(busy)
		newBtn.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("New worktree", "新建 worktree")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
		})
		newBtn.OnClick(func() {
			if busy {
				return
			}
			sel.Close()
			a.openGitWorktreeCreate()
			a.publishUI()
		})
	})
	sel.Trigger.OnChange(func() {
		a.selectGitWorktree(choice.Peek())
		a.publishUI()
	})
}

// gitSyncControl is the header's one sync entry point: a compact trigger
// whose popup holds 获取, 拉取 and 推送 with what each does. The trigger is
// only the glyph and a chevron so the branch and worktree selectors keep
// their room at the panel's default width; the popup carries the names.
func (a *App) gitSyncControl() {
	_, targetOK := a.gitTarget()
	busy := a.git.write.busy || a.git.branchSwitching
	unavailable := busy || !targetOK || a.gitExec() == nil
	choice := ui.NewSignal("")
	hovered := ui.NewSignal(false)
	sel := ui.SelectBaseOpen(choice, a.bindBool(&a.git.syncOpen))
	trigger := sel.Trigger.Style(s.Height(26), s.Padding(0, jui.Space4), s.Radius(jui.RadiusSM), s.Gap(jui.Space4),
		s.When(unavailable, s.Opacity(0.35)),
		s.When(!unavailable, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label("git sync").Tooltip(i18n.T("Sync (fetch / pull / push)", "同步（获取 / 拉取 / 推送）")).Disabled(unavailable)
	trigger.OnHover(func(in bool) { hovered.Set(in) })
	trigger.Children(func() {
		jui.SpinIcon(iconGitSync, 12, 180, hovered)
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	if a.git.syncBusy != "" {
		a.spinner("git-sync-running", s.Palette.TextMuted)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		row := 0
		ui.For(gitSyncActions(a), func(action gitSyncAction) string { return action.kind }, func(action gitSyncAction) {
			i := row
			row++
			item := sel.Item(action.kind).Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS),
				s.Focused(s.Background(s.Palette.SurfaceHover)),
				s.When(busy, s.Opacity(0.35)), jui.ItemStagger(i), jui.ItemColorMotion()).
				Label("git sync " + action.kind).Tooltip(action.hint).Disabled(busy)
			item.Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
					ui.Text(action.title).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
					ui.Text(action.hint).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(240))
				})
				if a.git.syncBusy == action.kind {
					a.spinner("git-sync-"+action.kind, s.Palette.TextMuted)
				}
			})
		})
	})
	sel.Trigger.OnChange(func() {
		kind := choice.Peek()
		sel.Close()
		switch kind {
		case gitSyncFetch:
			a.startGitFetch()
		case gitSyncPull:
			a.openGitPullConfirm()
		case gitSyncPush:
			a.openGitPushConfirm()
		}
		a.publishUI()
	})
}

// gitWorktreeRemoveAction is one worktree row's hover-revealed trash glyph.
// The main and the current worktree never offer it: neither can be removed
// while the panel lives in one of them.
func (a *App) gitWorktreeRemoveAction(sel *ui.SelectParts[string], w model.Worktree, item ui.Element, busy bool) {
	actions := ui.Row().Style(s.Align(s.Center), s.Gap(jui.SpaceTight), s.NoShrink(true), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)), s.When(busy || a.mobileMode, s.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).Tooltip(i18n.T("Remove worktree", "移除 worktree"))
	actions.Children(func() {
		gitRowAction(jui.IconTrash, "remove worktree "+w.Path, i18n.T("Remove worktree", "移除 worktree"), busy, func() {
			sel.Close()
			a.requestGitWorktreeRemove(w.Path)
			a.publishUI()
		})
	})
}

// gitActionNotice is the dismissible, full-width row under the header that
// keeps a failed branch switch's or write's git stderr verbatim. Dismissing
// it leaves the branch, the sections and the write state as they were.
func (a *App) gitActionNotice() {
	ui.DynamicOn(sel(a, func() string {
		if l := a.liveGit; l != nil && l.warning != "" {
			return l.warning + " · " + l.tooltip()
		}
		return ""
	}).Get, func(msg string) {
		if msg == "" {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text(msg).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(11), s.TextColor(s.Palette.Danger)).Tooltip(msg)
			jui.IconButton(jui.IconRefresh, "restart git watch", i18n.T("Restart watcher", "重新启动监听"), false, a.restartLiveGit)
		})
	})
	msg := sel(a, func() string { return a.gitActionErr() })
	ui.Show(sel(a, func() bool { return a.gitActionErr() != "" }), func() {
		ui.Row().Style(jui.BannerMotion(), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Start), s.Background(s.Palette.
			Danger.Alpha(0.08)), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).
			Label("git action error").Children(func() {
			ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Column().Style(s.Gap(jui.SpaceTight), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Dynamic(func() {
					for _, line := range strings.Split(strings.TrimRight(msg.Get(), "\n"), "\n") {
						ui.Text(line).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
							Danger), s.Width(s.Fill)).Selectable()
					}
				})
			})
			jui.IconButton(jui.IconEsc, "dismiss git action error", i18n.T("Dismiss notice", "关闭提示"), false, func() {
				a.git.actionErr = ""
				a.git.write.err = ""
				a.publishUI()
			}).Style(s.Width(22), s.Height(22))
		})
	})
}

// gitAllChangesRow is the whole working tree's row: a quiet, always soft
// row above the files, with the count its data text. Its label keeps the
// count for assistive technology while the row itself reads 全部改动.
func (a *App) gitAllChangesRow() {
	all := sel(a, func() bool { return a.git.allChanges })
	label := sel(a, func() string { return gitAllChangesText(a.git.data.Status.Entries) })
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
		s.When(all, s.Background(s.Palette.SurfacePressed)),
		s.When(func() bool { return !all.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label(label).Tooltip(i18n.T("All changes", "全部改动")).Children(func() {
		ui.Show(all, func() {
			gitChevron(true, s.Palette.TextMuted)
		}, func() {
			gitChevron(false, s.Palette.TextMuted)
		})
		ui.Text(i18n.T("All changes", "全部改动")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
	})
	row.OnClick(func() {
		a.selectGitAll()
		a.publishUI()
	})
}

// gitChangeRow is one status entry: its disclosure chevron, porcelain mark,
// and the path in one line, the directory dim and the file name in primary
// mono text. The whole row toggles the patch under it. The row's write
// actions sit at its end and show on hover: unstage when the index changed,
// stage when the working tree did, and discard for a tracked working-tree
// change, which is never offered for an untracked file.
func (a *App) gitChangeRow(e model.Entry) {
	dir, name := gitEntryPathParts(e)
	tip := e.Path
	if e.Orig != "" {
		tip = e.Orig + " → " + e.Path
	}
	selected := sel(a, func() bool { return !a.git.allChanges && a.git.selectedPath == e.Path })
	viewed := sel(a, func() bool { return a.isGitViewed(e.Path) })
	busy := sel(a, func() bool { return a.git.write.busy || a.git.branchSwitching })
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
		s.When(selected, s.Background(s.Palette.SurfacePressed)),
		s.When(func() bool { return !selected.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label("git change row " + e.Path).Tooltip(tip)
	row.Group()
	row.Children(func() {
		ui.Show(selected, func() {
			gitChevron(true, s.Palette.TextMuted)
		}, func() {
			gitChevron(false, s.Palette.TextMuted)
		})
		// The marker column is a quiet index: the filename carries the
		// change, and the status letter stays the same muted ink for every
		// kind so the list reads as one surface.
		ui.Text(gitEntryMark(e)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
			TextMuted), s.Width(16), s.NoShrink(true))
		spans := make([]ui.Span, 0, 2)
		if a.git.split {
			spans = append(spans, ui.Span{
				Text: name, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text)),
			})
			if dir != "" {
				spans = append(spans, ui.Span{
					Text: "  " + strings.TrimSuffix(dir, "/"), Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted)),
				})
			}
		} else {
			if dir != "" {
				spans = append(spans, ui.Span{
					Text: dir, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted)),
				})
			}
			spans = append(spans, ui.Span{
				Text: name, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text)),
			})
		}
		ui.Spans(spans).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(tip)
		ui.Show(viewed, func() {
			ui.Icon(jui.IconCheck).Style(s.FontSize(11), s.TextColor(s.Palette.Success), s.NoShrink(true)).
				Label("git viewed " + e.Path).Tooltip(i18n.T("Viewed", "已读"))
		})
		if !a.gitCanWrite() {
			// An old host's row is a reading row: its actions would all run
			// against a local path or a local repository.
			return
		}
		actions := ui.Row().Style(s.Align(s.Center), s.Gap(jui.SpaceTight), s.NoShrink(true), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)), s.When(func() bool { return busy.Get() || a.mobileMode }, s.Opacity(1)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
		actions.Children(func() {
			if gitEntryStaged(e) {
				gitRowAction(jui.IconMinus, "unstage "+e.Path, i18n.T("Unstage", "取消暂存"), false,
					func() { a.unstageGitPath(e.Path) })
			}
			if gitEntryWorktree(e) {
				gitRowAction(jui.IconPlus, "stage "+e.Path, i18n.T("Stage", "暂存"), false,
					func() { a.stageGitPath(e.Path) })
			}
			if gitEntryDiscardable(e) {
				gitRowAction(jui.IconTrash, "discard "+e.Path, i18n.T("Discard unstaged changes", "丢弃未暂存的修改"), false,
					func() { a.requestGitDiscard(e.Path) })
			}
			if e.Y != "D" && !a.chatIsRemote(a.active()) {
				// A deleted file has nothing to open; every other local
				// change opens its path in the Files panel. A paired host's
				// entry names the host's path, which this machine cannot open.
				gitRowAction(jui.IconFile, "open file "+e.Path, i18n.T("Open in Files panel", "在文件面板中打开"), false,
					func() { a.openGitFileInFiles(e) })
			}
		})
	})
	row.OnClick(func() {
		a.selectGitEntry(e.Path)
		a.publishUI()
	})
}

// gitRowAction is one quiet glyph at the end of a change row: a 20 DIP
// target around an 11px icon, with the row's own hover wash.
func gitRowAction(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS),
		s.When(!disabled, s.Hover(s.Background(s.Palette.SurfaceHover))),
		s.Disabled(s.Opacity(0.35))).Label(label).Tooltip(tip).
		Disabled(disabled)
	b.OnHover(func(in bool) { hovered.Set(in) })
	b.Children(func() {
		jui.HoverIcon(ic, 11, hovered)
	})
	b.OnClick(func() {
		if disabled {
			return
		}
		fn()
	})
	return b
}

// gitChangeInlinePatch is one change's patch, opened under its row on a
// quiet surface. label names the row in the page, its path or 全部改动;
// title is the file the sections belong to, empty when every section names
// its own file, as the whole-tree patch does.
func (a *App) gitChangeInlinePatch(label, title string) {
	c := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.Background(func() s.Color { return gitSubsurface(c.Theme()) }), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Label("git change diff " + label).Children(func() {
		a.gitPatchSections(title)
	})
}

// gitDiffPrefs is what a loaded viewer's look and annotations depend on
// besides the patch itself, selected for a rebuild when one changes.
type gitDiffPrefs struct {
	split, noWrap, findOpen bool
	findQuery               string
	comments                int
	hasDraft                bool
	draftPath               string
	draftSide               editor.DiffSide
	draftStart, draftEnd    int
}

func gitDiffPrefsOf(a *App) gitDiffPrefs {
	p := gitDiffPrefs{
		split:     a.git.diffSplit,
		noWrap:    a.git.diffNoWrap,
		findOpen:  a.git.diffFindOpen,
		findQuery: a.git.diffFindQuery,
		comments:  len(a.git.comments),
	}
	if d := a.git.commentDraft; d != nil {
		p.hasDraft = true
		p.draftPath = d.path
		p.draftSide = d.side
		p.draftStart = d.startLine
		p.draftEnd = d.endLine
	}
	return p
}

func copyBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func gitDiffSectionsEqual(a, b []gitDiffSection) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].label != b[i].label || a[i].path != b[i].path || a[i].fold != b[i].fold ||
			a[i].note != b[i].note || a[i].raw != b[i].raw || a[i].hunks != b[i].hunks ||
			a[i].truncated != b[i].truncated || a[i].state != b[i].state {
			return false
		}
	}
	return true
}

// gitPatchSections draws the sections of the selected patch inline: one
// band naming each part and file, then the unified, wrapping viewer, or the
// raw text or note a file with no parsable hunk leaves. A load in flight
// shows one small spinner row; a failed one keeps git's stderr and a retry.
func (a *App) gitPatchSections(title string) {
	a.gitPatchSectionsWithOptions(title, false)
}

// gitPatchSectionsWithOptions draws the patch sections. minimal drops the
// header band, fold controls and read toggles for the chat card's inline
// patch, leaving only the hunks under the file row.
func (a *App) gitPatchSectionsWithOptions(title string, minimal bool) {
	a.gitPatchSectionsView(title, minimal, -1)
}

// gitPatchCommitSection draws only one section of a commit's patch, the
// file expanded under its row in the chat tools history.
func (a *App) gitPatchCommitSection(index int) {
	a.gitPatchSectionsView("", true, index)
}

func (a *App) gitPatchSectionsView(title string, minimal bool, onlySection int) {
	c := ui.Current()
	diffErr := sel(a, func() string { return a.git.diffErr })
	loading := sel(a, func() bool { return a.git.diffLoading })
	sections := selFunc(a, func() []gitDiffSection { return slices.Clone(a.git.sections) }, gitDiffSectionsEqual)
	folds := selFunc(a, func() map[string]bool { return copyBoolMap(a.git.folds) }, maps.Equal)
	viewed := selFunc(a, func() map[string]bool { return copyBoolMap(a.git.viewed) }, maps.Equal)
	prefs := sel(a, func() gitDiffPrefs { return gitDiffPrefsOf(a) })

	ui.Dynamic(func() {
		if errText := diffErr.Get(); errText != "" {
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Padding(jui.Space8, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
				for _, line := range strings.Split(errText, "\n") {
					ui.Text(line).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
						Danger), s.Width(s.Fill)).Selectable()
				}
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					jui.IconButton(jui.IconRefresh, "retry diff", i18n.T("Retry diff", "重试 diff"), false, func() {
						a.loadGitDiff()
						a.publishUI()
					}).Style(s.Width(24), s.Height(24))
					ui.Text(i18n.T("Retry", "重试")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
			})
			return
		}
		if loading.Get() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				a.spinner("git-diff", s.Palette.TextMuted)
				ui.Text(i18n.T("Reading diff…", "正在读取 diff…")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		secs := sections.Get()
		_ = folds.Get()
		_ = viewed.Get()
		_ = prefs.Get()
		contextPlaced := false
		for i := range secs {
			if onlySection >= 0 && i != onlySection {
				continue
			}
			section := &secs[i]
			// A marked section starts closed; anything without a body to hide
			// stays a one-line note and needs no disclosure.
			foldKind := ""
			if !minimal {
				foldKind = section.fold
				if foldKind == "" && a.gitToolsShown() && isGeneratedGitFile(section.path) {
					foldKind = "generated"
				}
			}
			folded := foldKind != "" && (section.state != nil || section.raw != "")
			open := true
			if folded {
				open = a.git.folds[gitDiffFoldLabel(section)]
			}
			isViewed := false
			if !minimal {
				isViewed = section.path != "" && a.isGitViewed(section.path)
				if isViewed {
					open = false
				}
			}
			showBand := !minimal && (section.label != "" || section.truncated)
			if showBand {
				firstBand := !contextPlaced
				contextPlaced = true
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.Background(func() s.Color { return gitSubsurface(c.Theme()) }), s.BorderColor(s.Palette.
					Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
					if folded {
						a.gitDiffFoldControl(section, open)
					}
					label, mono := gitSectionLabel(section, title)
					if a.gitToolsShown() {
						if title != "" && len(a.git.sections) == 1 && !section.truncated {
							label = ""
						} else if idx := strings.Index(label, " · "); idx >= 0 {
							label = label[:idx]
						}
					}
					ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						s.When(mono, s.Font("monospace"), s.FontSize(textSize(textCode, -0.5))))
					if folded && !open {
						foldText := gitDiffFoldText(section.fold)
						if foldKind == "generated" && section.fold == "" {
							foldText = i18n.T("Generated", "生成文件")
						}
						ui.Text(foldText).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
							TextMuted), s.NoShrink(true))
					}
					if section.truncated {
						ui.Icon(jui.IconAlert).Style(s.FontSize(10), s.TextColor(s.Palette.Warning)).
							Tooltip(i18n.T("Diff output truncated", "diff 输出已截断"))
					}
					if section.path != "" && a.gitToolsShown() {
						vBtn := ui.ButtonBase().Style(s.Height(20), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center),
							s.When(isViewed, s.Background(s.Palette.SurfacePressed)),
							s.When(!isViewed, s.Hover(s.Background(s.Palette.SurfaceHover)))).
							Label("toggle viewed " + section.path).
							Tooltip(i18n.T("Mark viewed and collapse", "标记为已读并折叠"))
						vBtn.Children(func() {
							fg := s.Palette.TextMuted
							if isViewed {
								fg = s.Palette.Success
							}
							ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(fg))
							ui.Text(i18n.T("Viewed", "已读")).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(fg), s.SingleLine(true))
						})
						vBtn.OnClick(func() {
							a.toggleGitViewed(section.path)
						})
					}
					if firstBand && !a.gitToolsShown() {
						a.gitDiffContextSelector()
					}
				})
			}
			if (folded || isViewed) && !open {
				continue
			}
			if section.state != nil {
				a.applyGitDiffPrefs(section)
				// FitContent makes the viewer as high as its file, so the page's
				// one scroll carries the patch, not a viewer inside a viewer.
				editor.DiffView(section.state).Style(s.Width(s.Fill))
				continue
			}
			if section.raw != "" {
				// Nothing in this file could be parsed, which is what a cut
				// inside its first hunk leaves. Keep the text readable rather
				// than dropping it.
				ui.TextArea(a.bindString(&section.raw)).ReadOnly(true).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
					Text), s.BorderWidth(0), s.Background(s.Transparent), s.Padding(jui.Space4, jui.Space12))
				continue
			}
			ui.Text(section.note).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
				TextMuted), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12)).Selectable()
		}
	})
}

// gitDiffFoldControl is a folded section's disclosure: the same leading
// chevron the chat folds draw, opening and closing the patch below it. It is
// a CollapsibleBase, so Enter and Space toggle it while focused and assistive
// technology sees the expanded state.
func (a *App) gitDiffFoldControl(section *gitDiffSection, open bool) {
	key := gitDiffFoldLabel(section)
	tip := i18n.T("Expand", "展开") + gitDiffFoldText(section.fold)
	if open {
		tip = i18n.T("Collapse", "收起") + gitDiffFoldText(section.fold)
	}
	sig := ui.NewSignal(open)
	parts := ui.CollapsibleBase(sig)
	trigger := parts.Trigger.Style(s.Padding(jui.Space4), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label(key).Tooltip(tip)
	trigger.Children(func() {
		ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted),
			s.Rotate(func() float32 { return chatDisclosureAngle(sig.Get()) }))
	})
	trigger.OnChange(func() {
		if a.git.folds == nil {
			a.git.folds = make(map[string]bool)
		}
		a.git.folds[key] = sig.Peek()
		a.publishUI()
	})
}

// gitDiffContextSelector is the inline patch's context height choice. It
// sits on the patch's first band, so a file's, the whole tree's and a
// commit's diff share one control. Three lines is git's default and stores
// zero; a wider choice reloads the same selection.
func (a *App) gitDiffContextSelector() {
	choice := a.git.contextLines
	if choice <= 0 {
		choice = gitDiffContextDefault
	}
	choiceSig := ui.NewSignal(choice)
	sel := ui.SelectBase(choiceSig)
	trigger := sel.Trigger.Style(s.Height(22), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.MinWidth(0), s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("git diff context").
		Tooltip(i18n.T("Show more context (currently ", "显示更多上下文（当前 ") + strconv.Itoa(choice) + i18n.T(" lines)", " 行）"))
	trigger.Children(func() {
		ui.Text(i18n.T("Context ", "上下文 ")+strconv.Itoa(choice)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		ui.For(gitDiffContextOptions, func(n int) int { return n }, func(n int) {
			item := sel.Item(n).Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.Focused(s.Background(s.Palette.SurfaceHover))).
				Label("git diff context option " + strconv.Itoa(n)).
				Tooltip(strconv.Itoa(n) + i18n.T(" lines of context", " 行上下文"))
			item.Children(func() {
				if n == choice {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.Accent), s.NoShrink(true)).Label("current context")
				} else {
					ui.Box().Style(s.Width(12), s.NoShrink(true))
				}
				color := s.Palette.Text
				if n == choice {
					color = s.Palette.Accent
				}
				ui.Text(strconv.Itoa(n)+i18n.T(" lines", " 行")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(color), s.SingleLine(true), s.Grow(1))
			})
		})
	})
	sel.Trigger.OnChange(func() {
		v := choiceSig.Peek()
		a.git.contextLines = 0
		if v != gitDiffContextDefault {
			a.git.contextLines = v
		}
		a.loadGitDiff()
		a.publishUI()
	})
}

// gitSubsurface is the quiet band of an inline patch, a step up from the
// panel face.
// gitSubsurface is the card a patch or a commit's band sits on: one step of
// paper above the inspector's page, so an opened commit reads as a sheet
// laid on the page rather than a tinted band across it.
func gitSubsurface(t *ui.Theme) s.Color {
	return jui.RaisedSurface(t)
}
