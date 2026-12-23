package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/model"
	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

// gitReviewComment is one inline review comment attached to a file and line
// range in the diff viewer, formatted as Markdown when copied for an agent or
// colleague.
type gitReviewComment struct {
	id        int
	path      string
	side      editor.DiffSide
	startLine int
	endLine   int
	snippet   string
	text      string
}

// gitCommentDraft is the in-progress inline comment composer shown beneath
// the clicked or selected line in the diff viewer.
type gitCommentDraft struct {
	path      string
	side      editor.DiffSide
	startLine int
	endLine   int
	snippet   string
	text      string
}

// gitChangeListItem is one row of the workbench change list: the whole
// working tree's row first, then one per status entry.
type gitChangeListItem struct {
	all   bool
	entry model.Entry
}

func (it gitChangeListItem) key() string {
	if it.all {
		return "all-changes"
	}
	return it.entry.X + it.entry.Y + "\x00" + it.entry.Orig + "\x00" + it.entry.Path
}

func gitChangeListItems(entries []model.Entry) []gitChangeListItem {
	out := make([]gitChangeListItem, 0, len(entries)+1)
	out = append(out, gitChangeListItem{all: true})
	for _, e := range entries {
		out = append(out, gitChangeListItem{entry: e})
	}
	return out
}

// gitDiffTheme returns an editor theme tuned to jijm's Radix Sand light and
// dark palette so diff cards sit naturally on the workbench paper.
func gitDiffTheme(t *ui.Theme) *editor.Theme {
	ct := filesEditorTheme(t)
	if t.Dark {
		ct.Background = t.Surface
		ct.Added = t.Success
		ct.Deleted = t.Danger
		ct.Modified = s.Hex("#69b1ff")
		return ct
	}
	ct.Background = jui.RaisedSurface(t)
	ct.Added = s.Hex(jui.JadeApple)
	ct.Deleted = s.Hex(jui.CrimsonMuji)
	ct.Modified = s.Hex("#3f5f9e")
	return ct
}

// applyGitDiffPrefs syncs the viewer's layout, wrap, theme, gutter button,
// and inline review annotations with the current workbench Git state.
func (a *App) applyGitDiffPrefs(section *gitDiffSection) {
	c := ui.Current()
	if section == nil || section.state == nil {
		return
	}
	t := c.Theme()
	st := section.state
	if a.git.diffSplit {
		st.Layout = editor.DiffSplit
	} else {
		st.Layout = editor.DiffUnified
	}
	st.Wrap = !a.git.diffNoWrap
	st.Theme = gitDiffTheme(t)
	st.Font = editor.Font{Family: "monospace", Size: textSize(textCode, -0.5)}
	st.LineSelection = true

	sectionPath := section.path
	st.OnGutterButton = func(r editor.DiffLineRange) {
		a.openGitCommentDraft(sectionPath, st, r)
	}

	var anns []editor.DiffAnnotation
	for _, cm := range a.git.comments {
		if cm.path != sectionPath {
			continue
		}
		anns = append(anns, editor.DiffAnnotation{
			Side:   cm.side,
			Line:   cm.endLine,
			Height: 74,
			Key:    cm.id,
		})
	}
	if d := a.git.commentDraft; d != nil && d.path == sectionPath {
		anns = append(anns, editor.DiffAnnotation{
			Side:   d.side,
			Line:   d.endLine,
			Height: 108,
			Key:    "draft",
		})
	}
	st.Annotations = anns
	st.RenderAnnotation = func(ann editor.DiffAnnotation) {
		a.renderGitDiffAnnotation(sectionPath, ann)
	}
	st.Refresh()
	if a.git.diffFindOpen {
		if q := strings.TrimSpace(a.git.diffFindQuery); q != "" {
			st.Find(q)
		}
	}
}

func (a *App) openGitCommentDraft(path string, st *editor.DiffState, r editor.DiffLineRange) {
	if r.End < r.Start {
		r.End = r.Start
	}
	snippet := extractDiffSnippet(st, r)
	a.git.commentDraft = &gitCommentDraft{
		path:      path,
		side:      r.Side,
		startLine: r.Start,
		endLine:   r.End,
		snippet:   snippet,
	}
	a.publishUI()
}

func extractDiffSnippet(st *editor.DiffState, r editor.DiffLineRange) string {
	if st == nil {
		return ""
	}
	buf := st.New
	prefix := "+"
	if r.Side == editor.DiffOld {
		buf = st.Old
		prefix = "-"
	}
	if buf == nil {
		return ""
	}
	lineCount := buf.LineCount()
	start := max(0, r.Start-1)
	end := min(lineCount-1, r.End+1)
	if start > end || start >= lineCount {
		return ""
	}
	var out []string
	for i := start; i <= end; i++ {
		mark := " "
		if i >= r.Start && i <= r.End {
			mark = prefix
		}
		out = append(out, fmt.Sprintf("%s %d: %s", mark, i+1, buf.Line(i)))
	}
	return strings.Join(out, "\n")
}

func (a *App) submitGitCommentDraft() {
	d := a.git.commentDraft
	if d == nil {
		return
	}
	body := strings.TrimSpace(d.text)
	if body == "" {
		return
	}
	nextID := 1
	for _, cm := range a.git.comments {
		if cm.id >= nextID {
			nextID = cm.id + 1
		}
	}
	a.git.comments = append(a.git.comments, gitReviewComment{
		id:        nextID,
		path:      d.path,
		side:      d.side,
		startLine: d.startLine,
		endLine:   d.endLine,
		snippet:   d.snippet,
		text:      body,
	})
	a.git.commentDraft = nil
	a.publishUI()
}

func (a *App) deleteGitComment(id int) {
	out := a.git.comments[:0]
	for _, cm := range a.git.comments {
		if cm.id != id {
			out = append(out, cm)
		}
	}
	a.git.comments = out
	a.publishUI()
}

func (a *App) formatGitCommentsMarkdown() string {
	if len(a.git.comments) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Address these Review Comments\n\n")
	for _, cm := range a.git.comments {
		lineRef := fmt.Sprintf("L%d", cm.startLine+1)
		if cm.endLine > cm.startLine {
			lineRef = fmt.Sprintf("L%d-L%d", cm.startLine+1, cm.endLine+1)
		}
		sideLabel := "new"
		if cm.side == editor.DiffOld {
			sideLabel = "old"
		}
		fmt.Fprintf(&b, "## `%s` (%s %s)\n", cm.path, sideLabel, lineRef)
		if cm.snippet != "" {
			b.WriteString("```diff\n")
			b.WriteString(cm.snippet)
			b.WriteString("\n```\n")
		}
		b.WriteString(cm.text)
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (a *App) renderGitDiffAnnotation(path string, ann editor.DiffAnnotation) {
	c := ui.Current()
	t := c.Theme()
	if ann.Key == "draft" && a.git.commentDraft != nil && a.git.commentDraft.path == path {
		d := a.git.commentDraft
		lineLabel := fmt.Sprintf("L%d", d.startLine+1)
		if d.endLine > d.startLine {
			lineLabel = fmt.Sprintf("L%d-L%d", d.startLine+1, d.endLine+1)
		}
		text := a.bindString(&d.text)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Background(jui.InspectorSurface(t)), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0.5, 0, 0.5, 0)).
			Label("git comment draft").Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconComment).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(i18n.T("Add review comment · ", "添加评审评论 · ")+lineLabel).Style(s.FontSize(textSize(textInterface, -1.5)), s.FontWeight(600), s.TextColor(s.Palette.
					Text), s.SingleLine(true), s.Grow(1))
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space8), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.
				Border), s.Radius(jui.RadiusSM), s.Background(jui.RaisedSurface(t))).
				Children(func() {
					in := ui.TextInputBase(text).
						Placeholder(i18n.T("Write a review comment…", "写下评审意见…"))
					in.AutoFocus()
					in.Label("git comment input")
					in.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
					in.OnSubmit(func() {
						d.text = text.Peek()
						a.submitGitCommentDraft()
					})
				})
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
				cancel := ui.ButtonBase().Style(s.Height(24), s.Padding(0, jui.Space12), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.
					SurfaceHover))).
					Label("cancel git comment").Children(func() {
					ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
				})
				cancel.OnClick(func() {
					a.git.commentDraft = nil
					a.publishUI()
				})
				save := ui.ButtonBase().Style(s.Height(24), s.Padding(0, jui.Space12), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Palette.
					Accent), s.Hover(s.Background(s.Palette.AccentHover))).Label("save git comment").Children(func() {
					ui.Text(i18n.T("Add comment", "添加评论")).Style(s.FontSize(textSize(textInterface, -1.5)), s.FontWeight(500), s.TextColor(s.Palette.
						AccentText))
				})
				save.OnClick(func() {
					d.text = text.Peek()
					a.submitGitCommentDraft()
				})
			})
		})
		return
	}

	id, ok := ann.Key.(int)
	if !ok {
		return
	}
	var found *gitReviewComment
	for i := range a.git.comments {
		if a.git.comments[i].id == id {
			found = &a.git.comments[i]
			break
		}
	}
	if found == nil {
		return
	}
	lineLabel := fmt.Sprintf("L%d", found.startLine+1)
	if found.endLine > found.startLine {
		lineLabel = fmt.Sprintf("L%d-L%d", found.startLine+1, found.endLine+1)
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space4), s.Background(jui.InspectorSurface(t)), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0.5, 0, 0.5, 0)).
		Label("git comment " + strconv.Itoa(found.id)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconComment).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(lineLabel).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
			ui.Spacer()
			del := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.
				SurfaceHover))).
				Label("delete git comment " + strconv.Itoa(found.id)).Tooltip(i18n.T("Delete comment", "删除评论")).
				Children(func() {
					ui.Icon(jui.IconEsc).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
				})
			del.OnClick(func() {
				a.deleteGitComment(found.id)
			})
		})
		ui.Text(found.text).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.
			Text), s.Width(s.Fill)).Selectable()
	})
}

func isGeneratedGitFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
		"bun.lockb", "cargo.lock", "poetry.lock", "composer.lock", "gemfile.lock":
		return true
	}
	return strings.HasSuffix(base, ".min.js") ||
		strings.HasSuffix(base, ".min.css") ||
		strings.HasSuffix(base, ".pb.go")
}

func (a *App) isGitViewed(key string) bool {
	if a.git.viewed == nil {
		return false
	}
	return a.git.viewed[key]
}

func (a *App) toggleGitViewed(key string) {
	if a.git.viewed == nil {
		a.git.viewed = make(map[string]bool)
	}
	a.git.viewed[key] = !a.git.viewed[key]
	a.publishUI()
}

func (a *App) gitViewedCounts() (viewed, total int) {
	seen := make(map[string]bool)
	for i := range a.git.sections {
		p := a.git.sections[i].path
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		total++
		if a.isGitViewed(p) {
			viewed++
		}
	}
	return viewed, total
}

func (a *App) workbenchGitJumpHunk(delta int) {
	for i := range a.git.sections {
		st := a.git.sections[i].state
		if st == nil {
			continue
		}
		hunks := st.Hunks()
		if len(hunks) == 0 {
			continue
		}
		cur, _ := st.CurrentHunk()
		next := cur + delta
		if next < 0 {
			next = 0
		}
		if next >= len(hunks) {
			next = len(hunks) - 1
		}
		a.git.activeHunk = next
		st.GoToHunk(next)
		a.publishUI()
		return
	}
}

func (a *App) workbenchGitShortcuts() {
	if !a.gitToolsShown() {
		return
	}
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		a.git.diffFindOpen = !a.git.diffFindOpen
		a.publishUI()
	})
	ui.Shortcut(ui.Cmd, ui.KeyP, func() {
		if a.git.historyTab {
			a.git.historyFilterOpen = !a.git.historyFilterOpen
		} else {
			a.git.fileFilterOpen = !a.git.fileFilterOpen
		}
		a.publishUI()
	})
	ui.Shortcut(ui.Alt, ui.KeyZ, func() {
		a.git.diffNoWrap = !a.git.diffNoWrap
		a.publishUI()
	})
	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		a.refreshGitPanel()
		a.publishUI()
	})
	ui.Shortcut(0, ui.KeyJ, func() {
		a.workbenchGitJumpHunk(1)
	})
	ui.Shortcut(0, ui.KeyK, func() {
		a.workbenchGitJumpHunk(-1)
	})
}

// applyGitDiffFind searches every loaded viewer for the find bar's query,
// as each view was searched again as it showed.
func (a *App) applyGitDiffFind() {
	q := strings.TrimSpace(a.git.diffFindQuery)
	if !a.git.diffFindOpen || q == "" {
		return
	}
	for i := range a.git.sections {
		if st := a.git.sections[i].state; st != nil {
			st.Find(q)
		}
	}
}

func (a *App) workbenchGitFindBar() {
	c := ui.Current()
	t := c.Theme()
	query := a.bindString(&a.git.diffFindQuery)
	findOpen := sel(a, func() bool { return a.git.diffFindOpen })
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(func() float32 {
			if findOpen.Get() {
				return 36
			}
			return 0
		}),
		s.Overflow(s.Clip),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Height: true}),
	).Children(func() {
		ui.Show(findOpen, func() {
			ui.Row().Label("git diff find bar").Style(s.Height(36), s.Width(s.Fill), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.Background(jui.InspectorSurface(t)), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0.5, 0), s.Enter(s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).Children(func() {
				ui.Icon(jui.IconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, jui.Space8), s.Align(s.Center), s.Radius(jui.RadiusXS), s.BorderWidth(0.5), s.BorderColor(s.Palette.
					Border), s.Background(jui.RaisedSurface(t))).
					Children(func() {
						in := ui.TextInputBase(query).
							Placeholder(i18n.T("Find in diff…", "在 diff 中查找…")).Label("git diff find input").AutoFocus()
						in.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text))
						in.OnChange(func() {
							a.git.diffFindQuery = query.Peek()
							a.applyGitDiffFind()
							a.publishUI()
						})
					})
				ui.Show(func() bool { return query.Get() != "" }, func() {
					clearBtn := ui.ButtonBase().Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.
						SurfaceHover))).Label("clear diff find").Tooltip(i18n.T("Clear", "清空")).Children(func() {
						ui.Icon(jui.IconEsc).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					})
					clearBtn.OnClick(func() {
						a.git.diffFindQuery = ""
						query.Set("")
						a.publishUI()
					})
				})
				closeBtn := ui.ButtonBase().Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.
					SurfaceHover))).Label("close diff find").Tooltip(i18n.T("Close (Esc)", "关闭 (Esc)")).Children(func() {
					ui.Icon(jui.IconEsc).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				})
				closeBtn.OnClick(func() {
					a.git.diffFindOpen = false
					a.git.diffFindQuery = ""
					query.Set("")
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) workbenchGitChangesPane() {
	c := ui.Current()
	t := c.Theme()
	items := selFunc(a, func() []gitChangeListItem {
		return gitChangeListItems(a.filteredGitEntries(a.git.data.Status.Entries))
	}, slices.Equal)
	busy := sel(a, func() bool { return a.git.write.busy || a.git.branchSwitching })
	count := sel(a, func() int { return len(a.git.data.Status.Entries) })

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		// Optional file filter bar (toggled via ⌘P or search icon)
		ui.Show(sel(a, func() bool { return a.git.fileFilterOpen || a.git.fileFilter != "" }), func() {
			filter := a.bindString(&a.git.fileFilter)
			ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.Radius(jui.RadiusXS), s.Background(s.Palette.
					SurfaceHover)).Children(func() {
					ui.Icon(jui.IconSearch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
					in := ui.TextInputBase(filter).
						Placeholder(i18n.T("Filter files (⌘P)", "筛选文件 (⌘P)"))
					in.AutoFocus()
					in.Label("git file filter")
					in.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Text))
					in.OnChange(func() {
						a.git.fileFilter = filter.Peek()
						a.publishUI()
					})
				})
				gitRowAction(jui.IconEsc, "close file filter", i18n.T("Close filter", "关闭筛选"), false, func() {
					a.git.fileFilter = ""
					a.git.fileFilterOpen = false
					filter.Set("")
					a.publishUI()
				})
			})
		})

		// Compact bulk staging + filter toggle bar
		ui.Show(sel(a, func() bool { return a.gitCanWrite() && len(a.git.data.Status.Entries) > 0 }), func() {
			ui.Dynamic(func() {
				b := busy.Get()
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center), s.BorderColor(s.Palette.
					Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
					ui.Textf(i18n.T("%d changes", "%d 个变更"), count).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.Grow(1))
					gitRowAction(jui.IconSearch, "toggle file filter", i18n.T("Filter files (⌘P)", "筛选文件 (⌘P)"), false, func() {
						a.git.fileFilterOpen = !a.git.fileFilterOpen
						a.publishUI()
					})
					gitRowAction(jui.IconPlus, "stage all", i18n.T("Stage all", "全部暂存"), b, a.stageAllGit)
					gitRowAction(jui.IconMinus, "unstage all", i18n.T("Unstage all", "全部取消暂存"), b, a.unstageAllGit)
				})
			})
		})

		ui.Show(sel(a, func() bool { return len(a.git.data.Status.Entries) == 0 }), func() {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space4), s.Padding(jui.Space16)).Children(func() {
				ui.Text(i18n.T("Working tree clean", "工作区干净")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("No uncommitted changes", "没有未提交的变更")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)))
			})
		}, func() {
			ui.Show(sel(a, func() bool { return len(a.filteredGitEntries(a.git.data.Status.Entries)) == 0 }), func() {
				ui.Text(i18n.T("No matching files", "没有匹配的文件")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
					TextMuted), s.Padding(jui.Space12, jui.Space12))
			}, func() {
				// File list
				list := ui.List(items, func(it gitChangeListItem) string { return it.key() }, func(it gitChangeListItem, r ui.ListRow) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Dynamic(func() s.Attr {
						i := r.Index()
						top, bottom := float32(0), float32(2)
						if i == 0 {
							top = 6
						}
						if i == len(items.Get())-1 {
							bottom = 8
						}
						return s.Padding(top, jui.Space8, bottom, jui.Space8)
					})).Children(func() {
						if it.all {
							a.gitAllChangesRow()
							return
						}
						a.gitChangeRow(it.entry)
					})
				})
				list.Key("git-wb-changes")
				list.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				list.Label("git change list")

				// Inline commit box
				ui.Show(sel(a, func() bool { return a.gitCanWrite() }), func() {
					a.workbenchGitInlineCommitBox()
				})
			})
		})
	})
}

func (a *App) workbenchGitInlineCommitBox() {
	c := ui.Current()
	t := c.Theme()
	status := sel(a, func() string {
		if n := len(a.stagedGitEntries()); n == 0 {
			return i18n.T("Unstaged files", "未暂存文件")
		} else {
			return fmt.Sprintf(i18n.T("Staged %d files", "已暂存 %d 个文件"), n)
		}
	})
	canCommit := sel(a, func() bool {
		return len(a.stagedGitEntries()) > 0 && strings.TrimSpace(a.git.inlineCommitSubject) != "" && !a.git.write.busy && !a.git.branchSwitching
	})
	subject := a.bindString(&a.git.inlineCommitSubject)
	submit := func() {
		if !canCommit.Get() {
			return
		}
		a.git.inlineCommitSubject = subject.Peek()
		a.submitInlineGitCommit()
		a.publishUI()
	}
	ui.Column().Label("git inline commit").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(jui.Space12, jui.Space12), s.Gap(jui.Space8), s.Background(jui.RaisedSurface(t)), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Text(status).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true), s.Grow(1))
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space8), s.Align(s.Center), s.Radius(jui.RadiusSM), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border), s.Background(s.Palette.
			Background)).
			Children(func() {
				in := ui.TextInputBase(subject).
					Placeholder(i18n.T("Commit message…", "提交信息…"))
				in.Label("inline commit message")
				in.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
				in.OnChange(func() {
					a.git.inlineCommitSubject = subject.Peek()
					a.publishUI()
				})
				in.OnSubmit(submit)
			})
		btn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(28), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
			s.When(canCommit, s.Background(s.Palette.Accent)),
			s.When(canCommit, s.Hover(s.Background(s.Palette.AccentHover))),
			s.When(func() bool { return !canCommit.Get() }, s.Background(s.Palette.SurfaceHover)),
			s.When(func() bool { return !canCommit.Get() }, s.Opacity(0.6))).
			Label("inline commit submit").Tooltip(i18n.T("Commit staged changes", "提交已暂存的改动"))
		btn.Children(func() {
			ui.Text(i18n.T("Commit", "提交")).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(600), s.Dynamic(func() s.Attr {
				if canCommit.Get() {
					return s.TextColor(s.Palette.AccentText)
				}
				return s.TextColor(s.Palette.TextMuted)
			}))
		})
		btn.OnClick(submit)
	})
}

func (a *App) workbenchGitViewControls() {
	c := ui.Current()
	t := c.Theme()
	// Segmented Split / Unified toggle
	ui.Row().Style(s.Height(24), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover), s.Gap(jui.SpaceTight), s.Align(s.Center)).Children(func() {
		seg := func(label, text string, active *ui.Memo[bool], fn func()) {
			b := ui.ButtonBase().Style(s.Height(20), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
				s.When(active, s.Background(jui.RaisedSurface(t))),
				s.When(func() bool { return !active.Get() }, s.Hover(s.Background(s.Palette.SurfacePressed)))).
				Label(label).Children(func() {
				ui.Text(text).Style(s.FontSize(textSize(textInterface, -1.5)), s.SingleLine(true), s.Dynamic(func() s.Attr {
					if active.Get() {
						return s.TextColor(s.Palette.Text)
					}
					return s.TextColor(s.Palette.TextMuted)
				}))
			})
			b.OnClick(func() {
				if active.Get() {
					return
				}
				fn()
				a.publishUI()
			})
		}
		seg("git diff unified", i18n.T("Unified", "统一"), sel(a, func() bool { return !a.git.diffSplit }), func() { a.git.diffSplit = false })
		seg("git diff split", i18n.T("Split", "分栏"), sel(a, func() bool { return a.git.diffSplit }), func() { a.git.diffSplit = true })
	})

	// Word wrap toggle
	wrapActive := sel(a, func() bool { return !a.git.diffNoWrap })
	wrapBtn := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.When(wrapActive, s.Background(s.Palette.SurfacePressed)),
		s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("toggle diff wrap").Tooltip(i18n.T("Toggle word wrap (⌥Z)", "切换自动换行 (⌥Z)"))
	wrapBtn.Children(func() {
		ui.Icon(jui.IconWrap).Style(s.FontSize(12), s.Dynamic(func() s.Attr {
			if wrapActive.Get() {
				return s.TextColor(s.Palette.Text)
			}
			return s.TextColor(s.Palette.TextMuted)
		}))
	})
	wrapBtn.OnClick(func() {
		a.git.diffNoWrap = !a.git.diffNoWrap
		a.publishUI()
	})

	// Find in diffs toggle
	findActive := sel(a, func() bool { return a.git.diffFindOpen })
	findBtn := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.When(findActive, s.Background(s.Palette.SurfacePressed)),
		s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("toggle diff find").Tooltip(i18n.T("Find in diff (⌘F)", "在 diff 中查找 (⌘F)"))
	findBtn.Children(func() {
		ui.Icon(jui.IconSearch).Style(s.FontSize(12), s.Dynamic(func() s.Attr {
			if findActive.Get() {
				return s.TextColor(s.Palette.Text)
			}
			return s.TextColor(s.Palette.TextMuted)
		}))
	})
	findBtn.OnClick(func() {
		a.git.diffFindOpen = !a.git.diffFindOpen
		a.publishUI()
	})

	// Viewed progress pill
	viewedCount := sel(a, func() int { v, _ := a.gitViewedCounts(); return v })
	totalCount := sel(a, func() int { _, t := a.gitViewedCounts(); return t })
	ui.Show(sel(a, func() bool { _, total := a.gitViewedCounts(); return total > 1 }), func() {
		ui.Textf(i18n.T("%d/%d viewed", "%d/%d 已读"), viewedCount, totalCount).
			Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
	})

	// Copy review comments as Markdown
	commentCount := sel(a, func() int { return len(a.git.comments) })
	ui.Show(sel(a, func() bool { return len(a.git.comments) > 0 }), func() {
		copyBtn := ui.ButtonBase().Style(s.Height(24), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center), s.Background(s.Palette.
			Accent), s.Hover(s.Background(s.Palette.AccentHover))).
			Label("copy git comments").Tooltip(i18n.T("Copy all review comments as Markdown", "复制全部评审评论为 Markdown")).
			Children(func() {
				ui.Icon(jui.IconClipboard).Style(s.FontSize(11), s.TextColor(s.Palette.AccentText))
				ui.Textf(i18n.T("Copy comments (%d)", "复制评论 (%d)"), commentCount).
					Style(s.FontSize(textSize(textInterface, -1.5)), s.FontWeight(500), s.TextColor(s.Palette.AccentText), s.SingleLine(true))
			})
		copyBtn.OnClick(func() {
			n := len(a.git.comments)
			c.WriteClipboard(a.formatGitCommentsMarkdown())
			a.notify(fmt.Sprintf(i18n.T("Copied %d review comments", "已复制 %d 条评审评论"), n), false)
		})
	})
}

func applyGitFullSectionTexts(sections []gitDiffSection, fullTexts map[string]gitSectionFullText) {
	if len(fullTexts) == 0 {
		return
	}
	for i := range sections {
		sec := &sections[i]
		if sec.state == nil || sec.path == "" {
			continue
		}
		ft, ok := fullTexts[sec.label+"\x00"+sec.path]
		if !ok || ft.oldText == ft.newText {
			continue
		}
		oldBuf := editor.NewBuffer(ft.oldText)
		newBuf := editor.NewBuffer(ft.newText)
		if lang := limnEditorLanguage(sec.path); lang != nil {
			oldBuf.SetLanguage(lang)
			newBuf.SetLanguage(lang)
		}
		st := newGitDiffState()
		st.FitContent = true
		st.Old = oldBuf
		st.New = newBuf
		st.ContextLines = 3
		st.ExpansionLines = 100
		sec.state = st
	}
}
