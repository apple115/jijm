package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	jui "jijm/internal/ui"
)

func (a *App) chatFileDiffView(c *ui.Context) {
	t := c.Theme()
	data, req := a.files.data.diff, a.files.req
	if data == nil || req.diff == nil {
		return
	}
	scope := "本次工具改动；逐次操作累计"
	ic := iconChatDiff
	if req.diff.workspace {
		scope, ic = "当前工作区差异：暂存区 + 未暂存 + 未跟踪", jui.IconGit
	}
	ui.Row(c).Gap(6).Padding(6, 10).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(13).Label("chat diff scope").Tooltip(scope)
		if data.counted {
			ui.Text(c, fmt.Sprintf("+%d", data.added)).FontSize(textSize(textInterface, 0)).TextColor(t.Success).Tooltip(scope)
			ui.Text(c, fmt.Sprintf("-%d", data.deleted)).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Tooltip(scope)
		}
		ui.Spacer(c)
		jui.IconButton(c, jui.IconFile, "chat diff open file", "打开文件", false, func() {
			next := req
			next.diff = nil
			a.beginFilesNavigation(next)
		})
	})
	// Cache native DiffState per request; selection and scroll survive frames.
	box := ui.Column(c).Key(req.seq).Grow(1).FillWidth()
	sections := ui.Local(box, "chat diff sections", func() []gitDiffSection {
		if !req.diff.workspace && strings.HasPrefix(req.diff.patch, "*** Begin Patch\n") {
			return []gitDiffSection{{raw: req.diff.patch}}
		}
		if !req.diff.workspace {
			return appendGitDiffSections(nil, "", req.file, data.patch.Work, nil)
		}
		s, _ := buildGitDiffSections(data.patch)
		return s
	})
	box.Children(func() {
		for i := range *sections {
			s := &(*sections)[i]
			if s.label != "" {
				ui.Text(c, s.label).SingleLine().FontSize(textSize(textInterface, 0)).Padding(3, 10).Tooltip(scope)
			}
			if s.truncated {
				ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Warning).Tooltip("diff 输出已截断；统计来自独立 numstat")
			}
			if s.state != nil {
				editor.DiffView(c, s.state).Grow(1).FillWidth()
			} else if s.raw != "" {
				ui.TextArea(c, &s.raw).ReadOnly(true).Grow(1).FillWidth().Font("monospace").FontSize(textSize(textCode, 0)).Label("chat patch")
			} else {
				ui.Icon(c, jui.IconFile).FontSize(16).TextColor(t.TextMuted).Tooltip(s.note)
			}
		}
	})
}
