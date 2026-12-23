package app

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	jui "jijm/internal/ui"
)

func (a *App) chatFileDiffView() {
	// The sections are native DiffStates, cached by request so selection and
	// scroll survive while the view lasts; a new request re-makes them.
	seq := sel(a, func() int {
		if a.files.data.diff == nil || a.files.req.diff == nil {
			return 0
		}
		return a.files.req.seq
	})
	ui.Dynamic(func() {
		seq.Get()
		data, req := a.files.data.diff, a.files.req
		if data == nil || req.diff == nil {
			return
		}
		scope := "本次工具改动；逐次操作累计"
		ic := iconChatDiff
		if req.diff.workspace {
			scope, ic = "当前工作区差异：暂存区 + 未暂存 + 未跟踪", jui.IconGit
		}
		ui.Row().Style(style.Gap(jui.Space8), style.Padding(jui.Space8, jui.Space12), style.Align(style.Center)).Children(func() {
			ui.Icon(ic).Style(style.FontSize(13)).Label("chat diff scope").Tooltip(scope)
			if data.counted {
				ui.Textf("+%d", data.added).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Success)).Tooltip(scope)
				ui.Textf("-%d", data.deleted).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger)).Tooltip(scope)
			}
			ui.Spacer()
			jui.IconButton(jui.IconFile, "chat diff open file", "打开文件", false, func() {
				next := req
				next.diff = nil
				a.beginFilesNavigation(next)
			})
		})
		box := ui.Column().Key(req.seq).Style(style.Grow(1), style.Width(style.Fill))
		sections := chatDiffSections(req, data)
		box.Children(func() {
			for i := range sections {
				s := &sections[i]
				if s.label != "" {
					ui.Text(s.label).Style(style.SingleLine(true), style.FontSize(textSize(textInterface, 0)), style.Padding(jui.Space4, jui.Space12)).Tooltip(scope)
				}
				if s.truncated {
					ui.Icon(jui.IconAlert).Style(style.FontSize(11), style.TextColor(style.Palette.Warning)).Tooltip("diff 输出已截断；统计来自独立 numstat")
				}
				if s.state != nil {
					editor.DiffView(s.state).Style(style.Grow(1), style.Width(style.Fill))
				} else if s.raw != "" {
					ui.TextArea(ui.NewSignal(s.raw)).ReadOnly(true).Style(style.Grow(1), style.Width(style.Fill), style.Font("monospace"), style.FontSize(textSize(textCode, 0))).Label("chat patch")
				} else {
					ui.Icon(jui.IconFile).Style(style.FontSize(16), style.TextColor(style.Palette.TextMuted)).Tooltip(s.note)
				}
			}
		})
	})
}

// chatDiffSections lays the request's patch out as native diff sections: the
// patch's own text, the one file's diff, or the workspace's diff.
func chatDiffSections(req filesRequest, data *chatFileDiffData) []gitDiffSection {
	if !req.diff.workspace && strings.HasPrefix(req.diff.patch, "*** Begin Patch\n") {
		return []gitDiffSection{{raw: req.diff.patch}}
	}
	if !req.diff.workspace {
		return appendGitDiffSections(nil, "", req.file, data.patch.Work, nil)
	}
	s, _ := buildGitDiffSections(data.patch)
	return s
}
