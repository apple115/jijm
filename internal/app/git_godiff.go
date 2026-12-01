package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	"jijm/internal/host"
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

// gitDiffTheme returns an editor theme tuned to jijm's Radix Sand light and
// dark palette so diff cards sit naturally on the workbench paper.
func gitDiffTheme(t *ui.Theme) *editor.Theme {
	ct := filesEditorTheme(t)
	if t.Dark {
		ct.Background = t.Surface
		ct.Added = t.Success
		ct.Deleted = t.Danger
		ct.Modified = ui.Hex("#69b1ff")
		return ct
	}
	ct.Background = raisedSurface(t)
	ct.Added = ui.Hex(jadeApple)
	ct.Deleted = ui.Hex(crimsonMuji)
	ct.Modified = ui.Hex("#3f5f9e")
	return ct
}

// applyGitDiffPrefs syncs the viewer's layout, wrap, theme, gutter button,
// and inline review annotations with the current workbench Git state.
func (a *App) applyGitDiffPrefs(c *ui.Context, section *gitDiffSection) {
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
	st.Font = ui.Font{Family: "monospace", Size: textSize(textCode, -0.5)}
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
	st.RenderAnnotation = func(ctx *ui.Context, ann editor.DiffAnnotation) {
		a.renderGitDiffAnnotation(ctx, sectionPath, ann)
	}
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
}

func (a *App) deleteGitComment(id int) {
	out := a.git.comments[:0]
	for _, cm := range a.git.comments {
		if cm.id != id {
			out = append(out, cm)
		}
	}
	a.git.comments = out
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

func (a *App) renderGitDiffAnnotation(c *ui.Context, path string, ann editor.DiffAnnotation) {
	t := c.Theme()
	if ann.Key == "draft" && a.git.commentDraft != nil && a.git.commentDraft.path == path {
		d := a.git.commentDraft
		lineLabel := fmt.Sprintf("L%d", d.startLine+1)
		if d.endLine > d.startLine {
			lineLabel = fmt.Sprintf("L%d-L%d", d.startLine+1, d.endLine+1)
		}
		ui.Column(c).FillWidth().FillHeight().Padding(8, 12).Gap(6).
			Background(inspectorSurface(t)).BorderWidth(0.5, 0, 0.5, 0).BorderColor(t.Border).
			Label("git comment draft").Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconComment).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, "添加评审评论 · "+lineLabel).FontSize(textSize(textInterface, -1.5)).
					FontWeight(600).TextColor(t.Text).SingleLine().Grow(1)
			})
			ui.Row(c).FillWidth().Height(30).Padding(0, 8).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Radius(6).Background(raisedSurface(t)).
				Children(func() {
					in := ui.TextInputBase(c, &d.text).Grow(1).MinWidth(0).
						FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
						Placeholder("写下评审意见…").Label("git comment input").AutoFocus()
					if in.Submitted() {
						a.submitGitCommentDraft()
					}
				})
			ui.Row(c).FillWidth().Gap(6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				cancel := ui.ButtonBase(c).Height(24).Padding(0, 10).Radius(5).Center().
					Label("cancel git comment").Children(func() {
					ui.Text(c, "取消").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted)
				})
				if cancel.Hovered() {
					cancel.Background(t.SurfaceHover)
				}
				if cancel.Clicked() {
					a.git.commentDraft = nil
				}
				save := ui.ButtonBase(c).Height(24).Padding(0, 10).Radius(5).Center().
					Background(t.Accent).Label("save git comment").Children(func() {
					ui.Text(c, "添加评论").FontSize(textSize(textInterface, -1.5)).
						FontWeight(500).TextColor(t.AccentText)
				})
				if save.Hovered() {
					save.Background(t.AccentHover)
				}
				if save.Clicked() {
					a.submitGitCommentDraft()
				}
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
	ui.Column(c).FillWidth().FillHeight().Padding(8, 12).Gap(4).
		Background(inspectorSurface(t)).BorderWidth(0.5, 0, 0.5, 0).BorderColor(t.Border).
		Label("git comment " + strconv.Itoa(found.id)).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconComment).FontSize(11).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, lineLabel).Font("monospace").FontSize(textSize(textCode, -1.5)).
				TextColor(inkTertiaryColor(t)).SingleLine()
			ui.Spacer(c)
			del := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().
				Label("delete git comment " + strconv.Itoa(found.id)).Tooltip("删除评论").
				Children(func() {
					ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
				})
			if del.Hovered() {
				del.Background(t.SurfaceHover)
			}
			if del.Clicked() {
				a.deleteGitComment(found.id)
			}
		})
		ui.Text(c, found.text).FontSize(textSize(textInterface, -0.5)).
			TextColor(t.Text).Selectable().FillWidth()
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

func (a *App) filteredGitEntries(entries []git.Entry) []git.Entry {
	q := strings.TrimSpace(strings.ToLower(a.git.fileFilter))
	if q == "" {
		return entries
	}
	out := make([]git.Entry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Path), q) || strings.Contains(strings.ToLower(e.Orig), q) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) filteredGitCommits(commits []git.Commit) []git.Commit {
	q := strings.TrimSpace(strings.ToLower(a.git.historyFilter))
	if q == "" {
		return commits
	}
	out := make([]git.Commit, 0, len(commits))
	for _, cm := range commits {
		if strings.Contains(strings.ToLower(cm.Subject), q) ||
			strings.Contains(strings.ToLower(cm.Short), q) ||
			strings.Contains(strings.ToLower(cm.Author), q) ||
			strings.Contains(strings.ToLower(cm.Refs), q) {
			out = append(out, cm)
		}
	}
	return out
}

func (a *App) submitInlineGitCommit() {
	subject := strings.TrimSpace(a.git.inlineCommitSubject)
	if subject == "" || len(a.stagedGitEntries()) == 0 {
		return
	}
	msg := subject
	if body := strings.TrimSpace(a.git.inlineCommitBody); body != "" {
		msg = subject + "\n\n" + body
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteCommit, Message: msg},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Commit(ctx, msg)
		}, true, func(errText string) {
			if errText == "" {
				a.git.inlineCommitSubject = ""
				a.git.inlineCommitBody = ""
			}
		})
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
		return
	}
}

func (a *App) workbenchGitShortcuts(c *ui.Context) {
	if a.workbenchPage != pageGit {
		return
	}
	c.OnWindowShortcut(ui.Cmd, ui.KeyF, func() {
		a.git.diffFindOpen = !a.git.diffFindOpen
	})
	c.OnWindowShortcut(ui.Cmd, ui.KeyP, func() {
		if a.git.historyTab {
			a.git.historyFilterOpen = !a.git.historyFilterOpen
			return
		}
		a.git.fileFilterOpen = !a.git.fileFilterOpen
	})
	c.OnWindowShortcut(ui.Alt, ui.KeyZ, func() {
		a.git.diffNoWrap = !a.git.diffNoWrap
	})
	c.OnWindowShortcut(ui.Cmd, ui.KeyR, func() {
		a.refreshGitPanel()
	})
	c.OnShortcut(0, ui.KeyJ, func() {
		a.workbenchGitJumpHunk(1)
	})
	c.OnShortcut(0, ui.KeyK, func() {
		a.workbenchGitJumpHunk(-1)
	})
}

func (a *App) workbenchGitFindBar(c *ui.Context) {
	if !a.git.diffFindOpen {
		return
	}
	t := c.Theme()
	ui.Row(c).Label("git diff find bar").Height(36).FillWidth().Padding(0, 14).Gap(8).
		AlignItems(ui.Center).Background(inspectorSurface(t)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 8).AlignItems(ui.Center).
			Radius(5).BorderWidth(0.5).BorderColor(t.Border).Background(raisedSurface(t)).
			Children(func() {
				ui.TextInputBase(c, &a.git.diffFindQuery).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, -1)).TextColor(t.Text).
					Placeholder("在 diff 中查找…").Label("git diff find input").AutoFocus()
			})
		if a.git.diffFindQuery != "" {
			clearBtn := ui.ButtonBase(c).Size(22, 22).Radius(4).Center().
				Label("clear diff find").Tooltip("清空").Children(func() {
				ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
			})
			if clearBtn.Hovered() {
				clearBtn.Background(t.SurfaceHover)
			}
			if clearBtn.Clicked() {
				a.git.diffFindQuery = ""
			}
		}
		closeBtn := ui.ButtonBase(c).Size(22, 22).Radius(4).Center().
			Label("close diff find").Tooltip("关闭 (Esc)").Children(func() {
			ui.Icon(c, iconEsc).FontSize(11).TextColor(t.TextMuted)
		})
		if closeBtn.Hovered() {
			closeBtn.Background(t.SurfaceHover)
		}
		if closeBtn.Clicked() {
			a.git.diffFindOpen = false
			a.git.diffFindQuery = ""
		}
	})
}

func (a *App) workbenchGitChangesPane(c *ui.Context) {
	t := c.Theme()
	entries := a.git.data.Status.Entries
	filtered := a.filteredGitEntries(entries)

	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		// Optional file filter bar (toggled via ⌘P or search icon)
		if a.git.fileFilterOpen || a.git.fileFilter != "" {
			ui.Row(c).FillWidth().Height(34).Padding(4, 10).Gap(6).AlignItems(ui.Center).
				BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 7).Gap(5).AlignItems(ui.Center).
					Radius(5).Background(t.SurfaceHover).Children(func() {
					ui.Icon(c, iconSearch).FontSize(11).TextColor(inkTertiaryColor(t)).Shrink(0)
					ui.TextInputBase(c, &a.git.fileFilter).Grow(1).MinWidth(0).
						FontSize(textSize(textInterface, -1.5)).TextColor(t.Text).
						Placeholder("筛选文件 (⌘P)").Label("git file filter").AutoFocus()
				})
				gitRowAction(c, iconEsc, "close file filter", "关闭筛选", false, func() {
					a.git.fileFilter = ""
					a.git.fileFilterOpen = false
				})
			})
		}

		// Compact bulk staging + filter toggle bar
		if a.gitCanWrite() && len(entries) > 0 {
			busy := a.git.write.busy || a.git.branchSwitching
			ui.Row(c).FillWidth().Height(28).Padding(0, 10).Gap(4).AlignItems(ui.Center).
				BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
				ui.Text(c, fmt.Sprintf("%d 个变更", len(entries))).FontSize(textSize(textInterface, -1.5)).
					TextColor(t.TextMuted).SingleLine().Grow(1)
				gitRowAction(c, iconSearch, "toggle file filter", "筛选文件 (⌘P)", false, func() {
					a.git.fileFilterOpen = !a.git.fileFilterOpen
				})
				gitRowAction(c, iconPlus, "stage all", "全部暂存", busy, a.stageAllGit)
				gitRowAction(c, iconMinus, "unstage all", "全部取消暂存", busy, a.unstageAllGit)
			})
		}

		if len(entries) == 0 {
			ui.Column(c).FillWidth().Grow(1).Center().Gap(4).Padding(16).Children(func() {
				ui.Text(c, "工作区干净").FontSize(textSize(textInterface, 0)).FontWeight(500).TextColor(t.TextMuted)
				ui.Text(c, "没有未提交的变更").FontSize(textSize(textInterface, -1.5)).TextColor(inkTertiaryColor(t))
			})
			return
		}
		if len(filtered) == 0 {
			ui.Text(c, "没有匹配的文件").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).Padding(12, 12)
			return
		}

		// File list
		count := len(filtered) + 1
		ui.List(c.Key("git-wb-changes"), &a.git.statusList, count, func(i int) {
			top, bottom := float32(0), float32(2)
			if i == 0 {
				top = 6
			}
			if i == count-1 {
				bottom = 8
			}
			ui.Column(c).FillWidth().Padding(top, 8, bottom, 8).Gap(1).Children(func() {
				if i == 0 {
					a.gitAllChangesRow(c, entries)
					return
				}
				e := filtered[i-1]
				selected := !a.git.allChanges && e.Path == a.git.selectedPath
				a.gitChangeRow(c, e, selected)
			})
		}).Grow(1).MinHeight(0).FillWidth().Label("git change list")

		// Inline commit box
		if a.gitCanWrite() {
			a.workbenchGitInlineCommitBox(c)
		}
	})
}

func (a *App) workbenchGitInlineCommitBox(c *ui.Context) {
	t := c.Theme()
	staged := a.stagedGitEntries()
	busy := a.git.write.busy || a.git.branchSwitching
	canCommit := len(staged) > 0 && strings.TrimSpace(a.git.inlineCommitSubject) != "" && !busy

	ui.Column(c).Label("git inline commit").FillWidth().Shrink(0).Padding(10, 10).Gap(6).
		Background(raisedSurface(t)).BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			status := fmt.Sprintf("已暂存 %d 个文件", len(staged))
			if len(staged) == 0 {
				status = "未暂存文件"
			}
			ui.Text(c, status).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).SingleLine().Grow(1)
			if len(staged) == 0 && len(a.git.data.Status.Entries) > 0 {
				stageAll := ui.ButtonBase(c).Height(20).Padding(0, 6).Radius(4).Center().
					Label("inline stage all").Children(func() {
					ui.Text(c, "全部暂存").FontSize(textSize(textInterface, -2)).TextColor(t.Text)
				})
				if stageAll.Hovered() {
					stageAll.Background(t.SurfaceHover)
				}
				if stageAll.Clicked() && !busy {
					a.stageAllGit()
				}
			}
		})
		ui.Row(c).FillWidth().Height(28).Padding(0, 8).AlignItems(ui.Center).
			Radius(6).BorderWidth(0.5).BorderColor(t.Border).Background(t.Background).
			Children(func() {
				in := ui.TextInputBase(c, &a.git.inlineCommitSubject).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
					Placeholder("提交摘要…").Label("inline commit subject")
				if in.Submitted() && canCommit {
					a.submitInlineGitCommit()
				}
			})
		ui.Row(c).FillWidth().Height(26).Padding(0, 8).AlignItems(ui.Center).
			Radius(6).BorderWidth(0.5).BorderColor(t.Border).Background(t.Background).
			Children(func() {
				ui.TextInputBase(c, &a.git.inlineCommitBody).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, -1.5)).TextColor(t.Text).
					Placeholder("详细说明（可选）…").Label("inline commit body")
			})
		btn := ui.ButtonBase(c).FillWidth().Height(28).Radius(6).Center().
			Label("inline commit submit").Tooltip("提交已暂存的改动")
		if canCommit {
			btn.Background(t.Accent)
		} else {
			btn.Background(t.SurfaceHover).Opacity(0.6)
		}
		btn.Children(func() {
			fg := t.TextMuted
			if canCommit {
				fg = t.AccentText
			}
			ui.Text(c, "提交").FontSize(textSize(textInterface, -0.5)).FontWeight(600).TextColor(fg)
		})
		if canCommit && btn.Hovered() {
			btn.Background(t.AccentHover)
		}
		if canCommit && btn.Clicked() {
			a.submitInlineGitCommit()
		}
	})
}

func (a *App) workbenchGitViewControls(c *ui.Context) {
	t := c.Theme()
	// Segmented Split / Unified toggle
	ui.Row(c).Height(24).Padding(2).Radius(6).Background(t.SurfaceHover).Gap(1).
		AlignItems(ui.Center).Children(func() {
		seg := func(label, text string, active bool, fn func()) {
			b := ui.ButtonBase(c).Label(label).Height(20).Padding(0, 8).Radius(4).Center()
			b.Children(func() {
				fg := t.TextMuted
				if active {
					fg = t.Text
				}
				ui.Text(c, text).FontSize(textSize(textInterface, -1.5)).TextColor(fg).SingleLine()
			})
			if active {
				b.Background(raisedSurface(t))
			} else if b.Hovered() {
				b.Background(t.SurfacePressed)
			}
			if b.Clicked() && !active {
				fn()
			}
		}
		seg("git diff unified", "统一", !a.git.diffSplit, func() { a.git.diffSplit = false })
		seg("git diff split", "分栏", a.git.diffSplit, func() { a.git.diffSplit = true })
	})

	// Word wrap toggle
	wrapBtn := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().
		Label("toggle diff wrap").Tooltip("切换自动换行 (⌥Z)")
	if !a.git.diffNoWrap {
		wrapBtn.Background(t.SurfacePressed)
	}
	wrapBtn.Children(func() {
		fg := t.TextMuted
		if !a.git.diffNoWrap {
			fg = t.Text
		}
		ui.Icon(c, iconWrap).FontSize(12).TextColor(fg)
	})
	if wrapBtn.Hovered() {
		wrapBtn.Background(t.SurfaceHover)
	}
	if wrapBtn.Clicked() {
		a.git.diffNoWrap = !a.git.diffNoWrap
	}

	// Find in diffs toggle
	findBtn := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().
		Label("toggle diff find").Tooltip("在 diff 中查找 (⌘F)")
	if a.git.diffFindOpen {
		findBtn.Background(t.SurfacePressed)
	}
	findBtn.Children(func() {
		fg := t.TextMuted
		if a.git.diffFindOpen {
			fg = t.Text
		}
		ui.Icon(c, iconSearch).FontSize(12).TextColor(fg)
	})
	if findBtn.Hovered() {
		findBtn.Background(t.SurfaceHover)
	}
	if findBtn.Clicked() {
		a.git.diffFindOpen = !a.git.diffFindOpen
	}

	// Viewed progress pill
	if viewed, total := a.gitViewedCounts(); total > 1 {
		ui.Text(c, fmt.Sprintf("%d/%d 已读", viewed, total)).
			Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
	}

	// Copy review comments as Markdown
	if n := len(a.git.comments); n > 0 {
		copyBtn := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(5).Gap(4).
			AlignItems(ui.Center).Background(t.Accent).
			Label("copy git comments").Tooltip("复制全部评审评论为 Markdown").
			Children(func() {
				ui.Icon(c, iconClipboard).FontSize(11).TextColor(t.AccentText)
				ui.Text(c, fmt.Sprintf("复制评论 (%d)", n)).
					FontSize(textSize(textInterface, -1.5)).FontWeight(500).TextColor(t.AccentText).SingleLine()
			})
		if copyBtn.Hovered() {
			copyBtn.Background(t.AccentHover)
		}
		if copyBtn.Clicked() {
			c.WriteClipboard(a.formatGitCommentsMarkdown())
			a.notify(fmt.Sprintf("已复制 %d 条评审评论", n), false)
		}
	}
}

const (
	gitFullTextMaxBytes = 512 << 10
	gitFullTextMaxFiles = 40
)

type gitSectionFullText struct {
	oldText string
	newText string
}

func readGitObjectText(ctx context.Context, repoDir, spec string) (string, bool) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(spec) == "" {
		return "", false
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "show", spec)
	out, err := cmd.Output()
	if err != nil || len(out) > gitFullTextMaxBytes || bytes.IndexByte(out, 0) >= 0 {
		return "", false
	}
	return string(out), true
}

func readWorktreeFileText(repoDir, relPath string) (string, bool) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(relPath) == "" {
		return "", false
	}
	full := filepath.Join(repoDir, filepath.FromSlash(relPath))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > gitFullTextMaxBytes {
		return "", false
	}
	data, err := os.ReadFile(full)
	if err != nil || len(data) > gitFullTextMaxBytes || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

func resolveGitTopLevel(ctx context.Context, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err == nil {
		if top := strings.TrimSpace(string(out)); top != "" {
			return top
		}
	}
	return dir
}

// loadGitFullSectionTexts reads full Old/New file contents for local diffs so
// editor.DiffState can collapse unchanged lines into clickable expand-up /
// expand-down separators (just like godiff).
func loadGitFullSectionTexts(ctx context.Context, repoDir string, req gitDiffRequest, fd git.FileDiff, d git.Diff) map[string]gitSectionFullText {
	on := strings.TrimSpace(req.on)
	if (on != "" && on != "local") || strings.HasPrefix(req.runID, "remote:") {
		return nil
	}
	repoDir = resolveGitTopLevel(ctx, repoDir)
	if repoDir == "" {
		return nil
	}
	out := make(map[string]gitSectionFullText)
	if req.commit != "" {
		sections, err := buildGitCommitSections(d)
		if err != nil {
			return nil
		}
		loaded := 0
		for _, sec := range sections {
			if sec.state == nil || sec.path == "" || loaded >= gitFullTextMaxFiles {
				continue
			}
			loaded++
			oldText, _ := readGitObjectText(ctx, repoDir, req.commit+"~1:"+sec.path)
			newText, _ := readGitObjectText(ctx, repoDir, req.commit+":"+sec.path)
			if oldText != "" || newText != "" {
				out[sec.label+"\x00"+sec.path] = gitSectionFullText{oldText: oldText, newText: newText}
			}
		}
		return out
	}

	sections, err := buildGitDiffSections(fd)
	if err != nil {
		return nil
	}
	loaded := 0
	for _, sec := range sections {
		if sec.state == nil || sec.path == "" || loaded >= gitFullTextMaxFiles {
			continue
		}
		loaded++
		var oldText, newText string
		var ok bool
		switch {
		case strings.HasPrefix(sec.label, "staged:"):
			oldText, _ = readGitObjectText(ctx, repoDir, "HEAD:"+sec.path)
			newText, ok = readGitObjectText(ctx, repoDir, ":"+sec.path)
			if !ok {
				continue
			}
		case strings.HasPrefix(sec.label, "untracked:") || strings.HasPrefix(sec.label, "new file:"):
			oldText = ""
			newText, ok = readWorktreeFileText(repoDir, sec.path)
			if !ok {
				continue
			}
		default:
			var oldOK bool
			oldText, oldOK = readGitObjectText(ctx, repoDir, ":"+sec.path)
			if !oldOK {
				oldText, _ = readGitObjectText(ctx, repoDir, "HEAD:"+sec.path)
			}
			newText, _ = readWorktreeFileText(repoDir, sec.path)
		}
		if oldText != newText {
			out[sec.label+"\x00"+sec.path] = gitSectionFullText{oldText: oldText, newText: newText}
		}
	}
	return out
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
		if lang := editor.LanguageFor(sec.path); lang != nil {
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
