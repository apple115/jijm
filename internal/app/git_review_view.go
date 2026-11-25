package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"jijm/internal/git"
	"jijm/internal/review"
)

var gitReviewViews = []string{"Diff", "讲解", "问题", "关系"}

type gitReviewFileViewState struct {
	diff *editor.DiffState
}

type gitReviewViewState struct {
	source     *editor.State
	sources    map[string]*editor.State
	scroll     [4]ui.ScrollState
	fileScroll ui.ScrollState
}

func (s *gitReviewViewState) resetEditorSources() {
	s.source, s.sources = nil, make(map[string]*editor.State)
	s.scroll, s.fileScroll = [4]ui.ScrollState{}, ui.ScrollState{}
}

func (s *gitReviewState) currentFile() *gitReviewFile {
	if s.snapshot == nil || s.snapshot.File(s.fileID) == nil {
		return nil
	}
	if f := s.files[s.fileID]; f != nil {
		return f
	}
	f := s.snapshot.File(s.fileID)
	v := &gitReviewFile{note: f.Omission}
	patches, err := editor.ParsePatch(f.Patch)
	if err == nil && len(patches) == 1 && len(patches[0].Hunks) > 0 {
		v.diff = newGitDiffState()
		v.diff.LineSelection = true
		v.diff.SetPatch(patches[0])
		v.lines = gitReviewLineMap(patches[0])
	} else if v.note == "" {
		if f.Old.Binary || f.New.Binary {
			v.note = "二进制文件，仅显示元数据"
		} else if err != nil {
			v.note = "此 patch 无法完整显示：" + err.Error()
		} else {
			v.note = "没有文本差异；请查看路径、状态与文件模式"
		}
	}
	if s.files == nil {
		s.files = make(map[string]*gitReviewFile)
	}
	s.files[s.fileID] = v
	return v
}

func (a *App) showGitReviewEvidence(e review.EvidenceRef) bool {
	s := &a.git.review
	if s.snapshot == nil {
		return false
	}
	if err := s.snapshot.ValidateEvidence(e); err != nil {
		s.err = err.Error()
		return false
	}
	s.fileID, s.source = e.FileID, nil
	f := s.currentFile()
	sel, err := f.lines.selection(e)
	if err == nil && f.diff != nil && gitReviewCanRevealSelection(f.diff, sel) {
		gitReviewGoToSelection(f.diff, sel)
	} else {
		if s.sources == nil {
			s.sources = make(map[string]*editor.State)
		}
		source := s.sources[e.ID]
		if source == nil {
			source, err = gitReviewEvidenceSource(s.snapshot, e)
			if err != nil {
				s.err = err.Error()
				return false
			}
			s.sources[e.ID] = source
		}
		s.source = source
	}
	if s.view != "Diff" {
		s.backView = s.view
	}
	s.view, s.evidence, s.err = "Diff", &e, ""
	return true
}

// gitReviewRefreshConfirm is shown when replacing a snapshot would cancel
// a running analysis or discard an existing result.
const gitReviewRefreshConfirm = "刷新会取消当前分析并替换现有结果。再次点击“刷新快照”确认。"

func gitReviewText(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textBody, 0)).FillWidth().Selectable()
}

func gitReviewButton(c *ui.Context, label, id string, disabled bool) bool {
	return ui.Button(c, label).FontSize(textSize(textInterface, 0)).Padding(4, 6).Label(id).Disabled(disabled).Clicked()
}

func (a *App) gitReviewView(c *ui.Context) {
	s := &a.git.review
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Label("git review workspace").Children(func() {
		ui.Row(c).FillWidth().Gap(6).Padding(6, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Review").FontSize(textSize(textInterface, 4)).Grow(1)
			if gitReviewButton(c, "范围", "review scope", s.loading) {
				s.scope = !s.scope
			}
			if gitReviewButton(c, "返回 Git", "close review", false) {
				a.closeGitReview()
			}
		})
		if s.scope {
			a.gitReviewScope(c)
		}
		if s.snapshot != nil {
			a.gitReviewStatus(c)
			ui.Row(c).FillWidth().Gap(4).Padding(4, 12).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
				for _, name := range gitReviewViews {
					selected := s.view == name
					color := t.TextMuted
					if selected {
						color = t.Accent
					}
					b := ui.ButtonBase(c).Padding(5, 8).Label("review view " + name).Children(func() {
						ui.Text(c, name).FontSize(textSize(textInterface, 1)).TextColor(color)
					})
					switch {
					case selected:
						// Accent text plus a 2px underline, not color alone.
						b.BorderWidth(0, 0, 2, 0).BorderColor(t.Accent)
					case b.Hovered():
						b.Background(t.SurfaceHover)
					}
					if b.Clicked() {
						s.view = name
					}
				}
			})
		}
		if s.err != "" {
			ui.Text(c, s.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Padding(4, 12).FillWidth().Selectable()
		}
		if s.notice != "" {
			ui.Text(c, s.notice).FontSize(textSize(textInterface, 0)).Padding(4, 12).FillWidth().Selectable()
		}
		if s.loading {
			ui.Text(c, "正在采集固定快照…").FontSize(textSize(textInterface, 0)).Padding(4, 12)
		}
		if s.snapshot == nil {
			ui.Text(c, "选择范围并采集快照后可查看 Diff；分析由你单独启动。").FontSize(textSize(textInterface, 1)).Padding(12).FillWidth()
			return
		}
		switch s.view {
		case "讲解":
			a.gitReviewExplanations(c)
		case "问题":
			a.gitReviewFindings(c)
		case "关系":
			a.gitReviewRelations(c)
		default:
			a.gitReviewDiff(c)
		}
	})
}

func (a *App) gitReviewScope(c *ui.Context) {
	s := &a.git.review
	ui.Column(c).FillWidth().Gap(5).Padding(6, 12).BorderWidth(0, 0, 0.5, 0).BorderColor(c.Theme().Border).Children(func() {
		ui.Text(c, s.target.cwd).FontSize(textSize(textInterface, 0)).SingleLine().FillWidth().Tooltip(s.target.on + "\n" + s.target.cwd)
		choice := string(s.request.Mode)
		sel := ui.SelectBase(c, &choice)
		sel.Trigger.Label("review comparison").Disabled(s.loading).Padding(4, 6).Children(func() {
			ui.Text(c, gitReviewModeLabel(s.request.Mode)).FontSize(textSize(textInterface, 1))
		})
		sel.Popup(func(panel ui.Element) {
			panel.Padding(4).Background(c.Theme().Surface).Border(0.5, c.Theme().Border)
			for _, mode := range []review.Mode{review.Workspace, review.Staged, review.Commit, review.Range} {
				sel.Item(string(mode)).Padding(5, 8).Children(func() { ui.Text(c, gitReviewModeLabel(mode)).FontSize(textSize(textInterface, 1)) })
			}
		})
		if sel.Trigger.Changed() {
			s.request.Mode = review.Mode(choice)
			s.request.Paths = nil
		}
		if s.request.Mode == review.Commit {
			a.gitReviewCommitPicker(c, &s.request.Commit, "选择提交", "review commit")
		}
		if s.request.Mode == review.Range {
			a.gitReviewCommitPicker(c, &s.request.Base, "选择基线", "review base")
			a.gitReviewCommitPicker(c, &s.request.Target, "选择目标", "review target")
			ui.Checkbox(c, &s.request.MergeBase, "从共同祖先比较").FontSize(textSize(textInterface, 0)).Disabled(s.loading).Label("review merge base")
		}
		path := ""
		if len(s.request.Paths) == 1 {
			path = s.request.Paths[0]
		}
		paths := []string{""}
		if s.request.Mode == review.Workspace || s.request.Mode == review.Staged {
			for _, entry := range a.git.data.Status.Entries {
				paths = append(paths, entry.Path)
			}
		} else if s.snapshot != nil && s.snapshot.Request.Mode == s.request.Mode && s.snapshot.Request.Commit == s.request.Commit && s.snapshot.Request.Base == s.request.Base && s.snapshot.Request.Target == s.request.Target && s.snapshot.Request.MergeBase == s.request.MergeBase {
			for _, f := range s.snapshot.Files {
				paths = append(paths, f.Path())
			}
		}
		ps := ui.SelectBase(c, &path)
		ps.Trigger.Label("review path scope").Disabled(s.loading).FillWidth().Padding(4, 6).Children(func() {
			label := path
			if label == "" {
				label = "全部变更文件"
			}
			ui.Text(c, label).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1)
		})
		ps.Popup(func(panel ui.Element) {
			panel.Padding(4).Background(c.Theme().Surface).Border(0.5, c.Theme().Border).MaxHeight(280)
			ui.Scroll(c).MaxHeight(260).Children(func() {
				for _, p := range paths {
					label := p
					if label == "" {
						label = "全部变更文件"
					}
					ps.Item(p).Padding(4, 6).Children(func() { ui.Text(c, label).FontSize(textSize(textInterface, 0)).SingleLine() })
				}
			})
		})
		if ps.Trigger.Changed() {
			s.request.Paths = nil
			if path != "" {
				s.request.Paths = []string{path}
			}
		}
		disabled := s.loading || s.request.Mode == review.Commit && s.request.Commit == "" || s.request.Mode == review.Range && (s.request.Base == "" || s.request.Target == "")
		if gitReviewButton(c, "采集快照", "capture review", disabled) {
			a.captureGitReview()
		}
	})
}

func (a *App) gitReviewCommitPicker(c *ui.Context, value *string, placeholder, id string) {
	sel := ui.SelectBase(c, value)
	label := placeholder
	for _, commit := range a.git.data.Log.Commits {
		if commit.Hash == *value {
			label = commit.Short + " " + commit.Subject
		}
	}
	if label == placeholder && *value != "" {
		label = *value
	}
	sel.Trigger.Label(id).Disabled(a.git.review.loading).Padding(4, 6).FillWidth().Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Background(c.Theme().Surface).Border(0.5, c.Theme().Border).Padding(4).MaxHeight(300)
		ui.Scroll(c).MaxHeight(280).Children(func() {
			for _, commit := range a.git.data.Log.Commits {
				sel.Item(commit.Hash).Label(id+" "+commit.Hash).Padding(4, 6).Tooltip(commit.Hash).Children(func() {
					ui.Text(c, commit.Short+" "+commit.Subject).FontSize(textSize(textInterface, 0)).SingleLine()
				})
			}
		})
	})
	if a.git.data.Log.Truncated || len(a.git.data.Log.Commits) >= gitLogMax {
		ui.Text(c, fmt.Sprintf("当前仅列出 %d 个提交，历史未全部加载", len(a.git.data.Log.Commits))).FontSize(textSize(textInterface, 0)).FillWidth()
	}
	if len(a.git.data.Log.Commits) >= a.currentLogLimit() && a.currentLogLimit() < gitLogMax {
		if gitReviewButton(c, "更多提交", id+" more", a.git.logLoading) {
			a.loadMoreGitLog()
		}
	}
}

func gitReviewModeLabel(mode review.Mode) string {
	switch mode {
	case review.Staged:
		return "仅暂存：HEAD → index"
	case review.Commit:
		return "单提交：第一父提交 → 提交"
	case review.Range:
		return "两个提交范围"
	default:
		return "工作区：HEAD → 最终内容"
	}
}

func (a *App) gitReviewStatus(c *ui.Context) {
	s, snap := &a.git.review, a.git.review.snapshot
	ui.Column(c).FillWidth().Gap(4).Padding(6, 12).Children(func() {
		ui.Text(c, gitReviewModeLabel(snap.Request.Mode)).FontSize(textSize(textInterface, 0)).FillWidth()
		baseline := snap.BaseSHA + " → " + snap.TargetSHA
		ui.Text(c, baseline).FontSize(textSize(textCode, 0)).Font("monospace").SingleLine().FillWidth().Tooltip(baseline)
		label := "固定快照 " + snap.CapturedAt.Local().Format("15:04:05")
		switch s.freshness {
		case git.ReviewStale:
			label += "  代码已变化，以下仍为旧快照"
		case git.ReviewUnknown:
			label += "  无法确认当前状态"
		case git.ReviewCurrent:
			label += "  已核对版本"
		}
		ui.Text(c, label).FontSize(textSize(textInterface, 0)).FillWidth().Tooltip(s.freshErr)
		if !snap.Coverage.Complete {
			ui.Text(c, fmt.Sprintf("采集未覆盖全部内容，%d 项限制", len(snap.Coverage.Omitted))).FontSize(textSize(textInterface, 0)).FillWidth()
		}
		ui.Row(c).Gap(4).FillWidth().Children(func() {
			if gitReviewButton(c, "检查变化", "check review freshness", s.checking || s.loading) {
				a.checkGitReview()
			}
			if s.notice == gitReviewRefreshConfirm {
				if gitReviewButton(c, "确认刷新", "confirm review refresh", s.loading) {
					s.notice = ""
					s.request = snap.Request
					hadJob := s.job != nil
					a.captureGitReview()
					if hadJob && s.loading {
						s.notice = "已取消当前分析，正在重新采集快照"
					}
				}
				if gitReviewButton(c, "取消", "cancel review refresh", false) {
					s.notice = ""
				}
			} else if gitReviewButton(c, "刷新快照", "refresh review snapshot", s.loading) {
				if s.job != nil || s.result != nil {
					s.notice = gitReviewRefreshConfirm
				} else {
					s.request = snap.Request
					a.captureGitReview()
				}
			}
			if s.job != nil {
				label := "取消分析"
				if s.status == "canceling" {
					label = "取消中…"
				}
				if gitReviewButton(c, label, "cancel review analysis", s.status == "canceling") {
					a.cancelGitReviewAnalysis()
				}
			} else {
				if gitReviewButton(c, "分析", "analyze review", s.loading || len(snap.Files) == 0) {
					a.startGitReviewAnalysis()
				}
			}
		})
		if s.status != "" {
			status := map[string]string{"running": "分析中", "canceling": "取消中，等待进程退出", "canceled": "已取消", "failed": "分析失败，Diff 仍可查看", "completed": "分析完成，问题均待验证"}[s.status]
			ui.Text(c, status).FontSize(textSize(textInterface, 0)).FillWidth()
		}
	})
}

func (a *App) gitReviewFilePicker(c *ui.Context) {
	s := &a.git.review
	if len(s.snapshot.Files) == 0 {
		return
	}
	choice := s.fileID
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Label("review file").FillWidth().Padding(5, 12).Children(func() {
		if file := s.snapshot.File(s.fileID); file != nil {
			ui.Text(c, file.Path()).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).Tooltip(file.Path())
		}
	})
	sel.Popup(func(panel ui.Element) {
		panel.Background(c.Theme().Surface).Border(0.5, c.Theme().Border).MaxHeight(300).Padding(4)
		ui.Scroll(c).MaxHeight(280).Children(func() {
			for _, file := range s.snapshot.Files {
				sel.Item(file.ID).Label("review file "+file.ID).Padding(4, 6).Children(func() {
					ui.Text(c, file.Status+" "+file.Path()).FontSize(textSize(textInterface, 0)).SingleLine()
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		s.fileID, s.evidence = choice, nil
	}
}

func (a *App) gitReviewDiff(c *ui.Context) {
	s := &a.git.review
	wide := a.inspectorWidth(c) >= 720
	if !wide {
		a.gitReviewFilePicker(c)
	}
	if s.backView != "" {
		if gitReviewButton(c, "返回"+s.backView, "review back to source", false) {
			s.view, s.backView = s.backView, ""
		}
	}
	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		if wide {
			ui.Scroll(c).Width(180).FillHeight().TrackScroll(&s.fileScroll).Label("review file navigation").Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					for _, file := range s.snapshot.Files {
						b := ui.Button(c, file.Path()).FontSize(textSize(textInterface, 0)).FillWidth().Padding(6).Label("review file " + file.ID).Tooltip(file.Path())
						if s.fileID == file.ID {
							b.Background(c.Theme().SurfaceHover)
						}
						if b.Clicked() {
							s.fileID, s.evidence = file.ID, nil
						}
					}
				})
			})
		}
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Label("review diff detail").Children(func() {
			file := s.snapshot.File(s.fileID)
			if file == nil {
				gitReviewText(c, "所选范围没有变更文件")
				return
			}
			ui.Text(c, file.Old.Path+" → "+file.New.Path).FontSize(textSize(textInterface, 0)).SingleLine().FillWidth().Tooltip(file.Old.Path + "\n" + file.New.Path)
			ui.Text(c, fmt.Sprintf("%s  %s → %s  暂存 %s  工作区 %s", file.Status, file.Old.Mode, file.New.Mode, file.IndexStatus, file.WorkStatus)).FontSize(textSize(textInterface, 0)).FillWidth()
			if !file.Covered() {
				reason := file.Omission
				if reason == "" {
					reason = "文件内容未完整采集"
				}
				ui.Text(c, "未完整覆盖："+reason).FontSize(textSize(textInterface, 0)).FillWidth()
			} else if file.PatchOmission != "" {
				ui.Text(c, "显示限制："+file.PatchOmission).FontSize(textSize(textInterface, 0)).FillWidth()
			}
			available := a.inspectorWidth(c)
			if wide {
				available -= 180
			}
			ui.Row(c).Gap(5).Padding(4, 6).Children(func() {
				ui.Checkbox(c, &s.wrap, "换行").FontSize(textSize(textInterface, 0)).Label("review wrap")
				ui.Checkbox(c, &s.split, "并排").FontSize(textSize(textInterface, 0)).Disabled(available < 760).Label("review split")
				ui.Checkbox(c, &s.noInline, "关闭行内高亮").FontSize(textSize(textInterface, 0)).Label("review inline")
			})
			f := s.currentFile()
			if s.source != nil && s.evidence != nil && s.evidence.FileID == s.fileID {
				ui.Text(c, fmt.Sprintf("已采集源码  %s %d–%d", s.evidence.Side, s.evidence.StartLine, s.evidence.EndLine)).FontSize(textSize(textInterface, 0)).FillWidth()
				if gitReviewButton(c, "返回 patch", "review return patch", false) {
					s.source = nil
				}
				if s.source != nil {
					editor.View(c, s.source).Grow(1).MinHeight(0).FillWidth().Label("review snapshot source")
					return
				}
			}
			if f.diff == nil {
				gitReviewText(c, f.note)
				return
			}
			f.diff.Wrap = s.wrap
			f.diff.Layout = editor.DiffUnified
			if s.split && available >= 760 {
				f.diff.Layout = editor.DiffSplit
			}
			f.diff.Inline = editor.DiffInlineWordAlt
			if s.noInline {
				f.diff.Inline = editor.DiffInlineNone
			}
			editor.DiffView(c, f.diff).Grow(1).MinHeight(0).FillWidth().Label("review snapshot diff")
		})
	})
}

func (a *App) gitReviewEvidenceButtons(c *ui.Context, ids []string, refs []review.EvidenceRef) {
	for _, id := range ids {
		for _, e := range refs {
			if e.ID != id {
				continue
			}
			file := a.git.review.snapshot.File(e.FileID)
			if file == nil {
				continue
			}
			path, side := file.New.Path, "新"
			if e.Side == review.Old {
				path, side = file.Old.Path, "旧"
			}
			label := fmt.Sprintf("%s  %s %d–%d", path, side, e.StartLine, e.EndLine)
			if ui.Button(c, label).FontSize(textSize(textInterface, 0)).FillWidth().Padding(4, 6).Label("review evidence " + id).Tooltip(label).Clicked() {
				a.showGitReviewEvidence(e)
			}
		}
	}
}

func (s *gitReviewState) resultEvidence() []review.EvidenceRef {
	if s.result == nil {
		return nil
	}
	refs := make([]review.EvidenceRef, 0, len(s.result.Evidence))
	for _, e := range s.result.Evidence {
		refs = append(refs, e.EvidenceRef)
	}
	return refs
}

func (a *App) gitReviewExplanations(c *ui.Context) {
	s := &a.git.review
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().TrackScroll(&s.scroll[1]).Label("review explanations scroll").Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			if s.result == nil {
				gitReviewText(c, "点击分析，生成这份固定快照的讲解与问题。")
				return
			}
			for _, e := range s.result.Explanations {
				ui.Column(c).FillWidth().Gap(5).Padding(0, 0, 10, 0).BorderWidth(0, 0, 0.5, 0).BorderColor(c.Theme().Border).Children(func() {
					gitReviewText(c, e.Title)
					gitReviewText(c, "修改前："+e.Before)
					gitReviewText(c, "修改后："+e.After)
					a.gitReviewEvidenceButtons(c, e.EvidenceIDs, s.resultEvidence())
				})
			}
			a.gitReviewCoverage(c)
		})
	})
}

func (a *App) gitReviewFindings(c *ui.Context) {
	s := &a.git.review
	ui.Row(c).Padding(6, 12).FillWidth().Children(func() {
		count := 0
		for _, chosen := range s.selected {
			if chosen {
				count++
			}
		}
		if gitReviewButton(c, fmt.Sprintf("添加到修复草稿 (%d)", count), "review append draft", count == 0 || a.gitReviewDraftChat() == nil) {
			a.appendGitReviewDraft()
		}
	})
	if a.gitReviewDraftChat() == nil && s.result != nil {
		ui.Text(c, "所属项目或聊天不可用，无法添加草稿").FontSize(textSize(textInterface, 0)).Padding(4, 12).FillWidth()
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().TrackScroll(&s.scroll[2]).Label("review findings scroll").Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			if s.result == nil {
				gitReviewText(c, "尚无分析结果。点击分析开始。")
				return
			}
			findings := append([]review.Finding(nil), s.result.Findings...)
			rank := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}
			sort.SliceStable(findings, func(i, j int) bool { return rank[findings[i].Severity] < rank[findings[j].Severity] })
			if len(findings) == 0 {
				gitReviewText(c, "本次分析未报告问题；这不代表已测试或审查通过。")
			}
			for _, f := range findings {
				ui.Column(c).FillWidth().Gap(5).Padding(0, 0, 10, 0).BorderWidth(0, 0, 0.5, 0).BorderColor(c.Theme().Border).Children(func() {
					selected := s.selected[f.ID]
					if ui.Checkbox(c, &selected, f.Severity+"  待验证").FontSize(textSize(textInterface, 0)).Label("review finding " + f.ID).Changed() {
						s.selected[f.ID] = selected
					}
					gitReviewText(c, f.Claim)
					gitReviewText(c, "触发条件："+f.Trigger)
					gitReviewText(c, "影响："+f.Impact)
					a.gitReviewEvidenceButtons(c, f.EvidenceIDs, s.resultEvidence())
				})
			}
			a.gitReviewCoverage(c)
		})
	})
}

func (a *App) gitReviewCoverage(c *ui.Context) {
	s := &a.git.review
	if s.result == nil {
		return
	}
	gitReviewText(c, fmt.Sprintf("分析覆盖 %d / %d 个文件", len(s.result.Coverage.ReviewedFileIDs), len(s.snapshot.Files)))
	for _, omitted := range s.snapshot.Coverage.Omitted {
		gitReviewText(c, "采集限制："+omitted.FileID+" "+omitted.Reason)
	}
	for _, omitted := range s.result.Coverage.Omitted {
		gitReviewText(c, "分析未覆盖："+omitted.FileID+" "+omitted.Reason)
	}
	for _, e := range s.result.Errors {
		gitReviewText(c, e.Code+": "+e.Message)
	}
	for _, limit := range s.result.Limitations {
		gitReviewText(c, limit)
	}
}

func (a *App) gitReviewRelations(c *ui.Context) {
	s := &a.git.review
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().TrackScroll(&s.scroll[3]).Label("review relations scroll").Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			gitReviewText(c, "改动关系：文件 → 字面模块名。实线表示静态导入或导出声明，不代表函数调用。")
			nodes := make(map[string]review.RelationNode)
			for _, n := range s.graph.Nodes {
				nodes[n.ID] = n
			}
			for _, edge := range s.graph.Relations {
				from, to := nodes[edge.From], nodes[edge.To]
				ui.Column(c).FillWidth().Gap(4).Padding(0, 0, 8, 0).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						if ui.Button(c, from.Label+" ("+string(from.Side)+")").FontSize(textSize(textInterface, 0)).Grow(1).MinWidth(0).Label("review node " + from.ID).Tooltip(from.Label).Clicked() {
							s.fileID, s.view, s.evidence = from.FileID, "Diff", nil
						}
						ui.Box(c).Width(28).Height(24).Draw(func(p *ui.Painter, r ui.Rect) {
							y := r.Y + r.H/2
							p.Line(r.X, y, r.X+r.W, y, 0.5, c.Theme().TextMuted)
							p.Line(r.X+r.W-5, y-3, r.X+r.W, y, 0.5, c.Theme().TextMuted)
							p.Line(r.X+r.W-5, y+3, r.X+r.W, y, 0.5, c.Theme().TextMuted)
						})
						if ui.Button(c, to.Label).FontSize(textSize(textInterface, 0)).Grow(1).MinWidth(0).Label("review module " + edge.ID).Tooltip("字面模块名：" + to.Label).Clicked() {
							s.notice = "模块名未解析为本地文件：" + to.Label
						}
					})
					ui.Text(c, strings.ReplaceAll(edge.Basis, "-", " ")).FontSize(textSize(textInterface, 0)).FillWidth()
					a.gitReviewEvidenceButtons(c, edge.EvidenceIDs, s.graph.Evidence)
				})
			}
			if len(s.graph.Relations) == 0 {
				gitReviewText(c, "当前快照没有可验证的导入关系。")
			}
			for _, node := range s.graph.Nodes {
				if node.Kind != "file" {
					continue
				}
				if ui.Button(c, node.Label+" ("+string(node.Side)+")").FontSize(textSize(textInterface, 0)).FillWidth().Label("review file node " + node.ID).Clicked() {
					s.fileID, s.view, s.evidence = node.FileID, "Diff", nil
				}
			}
			for _, limit := range s.graph.Limitations {
				gitReviewText(c, limit.FileID+" "+string(limit.Side)+" "+limit.Reason)
			}
		})
	})
}
