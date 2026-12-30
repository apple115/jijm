package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/model"
	jui "jijm/internal/ui"
)

func (a *App) chatFileDiffView() {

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
		scope := "本次改动差异"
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
		sections := a.cachedChatDiffSections(req, data)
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

// cachedChatDiffSections returns the sections for this diff content,
// rebuilding them (and their DiffStates) only when the content changes.
// The git panel keeps its sections the same way; building them on every
// render would recompute each patch's diff and drop separator state
// on every frame.
func (a *App) cachedChatDiffSections(req filesRequest, data *chatFileDiffData) []gitDiffSection {
	sig := chatFileDiffSig(req, data)
	if a.files.cachedChatDiffDone && a.files.cachedChatDiffSig == sig {
		return a.files.cachedChatDiff
	}
	sections := chatDiffSections(req, data)
	a.files.cachedChatDiff = sections
	a.files.cachedChatDiffSig = sig
	a.files.cachedChatDiffDone = true
	return sections
}

func chatFileDiffSig(req filesRequest, data *chatFileDiffData) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%t|%d|%d|%t|", req.file, req.diff.workspace, data.added, data.deleted, data.counted)
	h.Write([]byte(req.diff.patch))
	h.Write([]byte{0})
	writeDiff := func(d model.Diff) {
		fmt.Fprintf(h, "%t|%s|", d.Truncated, d.Note)
		h.Write([]byte(d.Text))
		h.Write([]byte{0})
	}
	fd := data.patch
	fmt.Fprintf(h, "%s|%t|%t|", fd.Path, fd.Untracked, fd.Truncated)
	writeDiff(fd.Staged)
	writeDiff(fd.Work)
	for _, u := range fd.UntrackedEntries {
		fmt.Fprintf(h, "%s|%t|", u.Path, u.Dir)
		writeDiff(u.Diff)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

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
