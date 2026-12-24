package app

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"jijm/internal/core"
	jui "jijm/internal/ui"
)

// chatInlineCodeExts are source/document extensions that inline code
// trusts as filenames rather than prose identifiers.
var chatInlineCodeExts = map[string]bool{
	".go": true, ".swift": true, ".md": true, ".markdown": true,
	".json": true, ".jsonl": true, ".yaml": true, ".yml": true,
	".toml": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
	".mjs": true, ".cjs": true, ".sh": true, ".bash": true, ".zsh": true,
	".fish": true, ".py": true, ".rs": true, ".c": true, ".h": true,
	".cc": true, ".cpp": true, ".hpp": true, ".m": true, ".mm": true,
	".css": true, ".scss": true, ".html": true, ".htm": true, ".xml": true,
	".plist": true, ".txt": true, ".sql": true, ".proto": true,
	".gradle": true, ".kt": true, ".kts": true, ".java": true, ".rb": true,
	".php": true, ".lua": true, ".zig": true, ".ex": true, ".exs": true,
	".dart": true, ".scala": true, ".clj": true, ".el": true, ".vim": true,
	".lock": true, ".mod": true, ".sum": true, ".conf": true, ".ini": true,
	".env": true, ".patch": true, ".diff": true, ".mk": true, ".cmake": true,
}

// chatInlineCodeNames are filenames with no extension that still name a
// document. Matching is exact and case-sensitive, as the extensions are.
var chatInlineCodeNames = map[string]bool{
	"Makefile": true, "Dockerfile": true, "LICENSE": true, "README": true,
	"go.mod": true, "go.sum": true, "Package.swift": true, "Podfile": true,
	"Gemfile": true, "Procfile": true, ".gitignore": true,
	".gitattributes": true, ".env": true,
}

// chatInlineCodeFile admits a parser.Code destination as a file reference.
// A path with a slash is a path by shape; without one, the extension must be
// a known source or document extension, or the basename a known filename.
// Extension matching is case-sensitive so `.ID`, `.upsert`, `.session` and
// `.4` stay identifiers, calls and versions rather than files.
func chatInlineCodeFile(path string) bool {
	if path == "" {
		return false
	}
	if strings.Contains(path, "/") {
		return true
	}
	base := filepath.Base(path)
	if chatInlineCodeNames[base] {
		return true
	}
	ext := filepath.Ext(base)
	return ext != "" && ext != "." && chatInlineCodeExts[ext]
}

// Only explicit links and single inline-code paths are candidates. Prose,
// fenced code, shell commands and image syntax are never mined for filenames.
func chatTextFiles(text string) []chatFileRef {
	if len(text) > chatFileTextLimit {
		return nil
	}
	doc := parser.Parse(text)
	var refs []chatFileRef
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for at := 0; at < len(inlines); at++ {
			in := inlines[at]
			if in.Kind == parser.Image {
				at = in.Next - 1
				continue
			}
			if in.Kind == parser.Link {
				at = in.Next - 1
			}
			var dest string
			code := false
			switch in.Kind {
			case parser.Link:
				dest = in.Dest
			case parser.Code:
				dest = in.Text
				// Inline code must look like a path, not an identifier or command.
				if strings.ContainsAny(dest, " =(){};|&<>\\") {
					continue
				}
				code = true
			}
			ref, ok := chatFileDestination(dest)
			if _, image := imageMime(ref.Path); !ok || image {
				continue
			}
			// A directory needs no extension; a file without a slash must
			// pass the inline-code filename rule. Explicit links keep the
			// older, looser destination rule.
			if code && !ref.Dir && !chatInlineCodeFile(ref.Path) {
				continue
			}
			refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
			if len(refs) >= chatFileLimit {
				return refs
			}
		}
	}
	return refs
}

// assistantChangeFiles is the turn's changed files: the calls of the batch
// immediately before this reply, successful and finished, keep only edits and
// writes. Every path is named relative to the chat's project; a reference
// that lives outside it is dropped rather than drawn as an absolute location.
//
// A call's files are reparsed from its raw input first: the persisted and
// live projections carry the input reliably, while their recorded file
// chips (paths, patches, counts) are often empty — that emptiness is what
// made this list vanish for whole conversations. Reparsed edits also carry
// their own old/new spans, so a row's ± counts come from the ops when no
// result patch ever landed.
func (a *App) assistantChangeFiles(item ChatItem, origin chatFileOrigin) []chatFileRef {
	var tools []ChatItem
	if item.ReplyTo != "" {
		// A reply turn may contain several assistant segments separated by
		// tool loops. Every tool row in the same user turn contributes; the
		// final text segment alone would only see the tools after the last
		// intermediate assistant row.
		for _, row := range a.chat {
			if row.Kind == ChatTool && row.ReplyTo == item.ReplyTo {
				tools = append(tools, row)
			}
		}
	} else {
		for i := len(a.chat) - 1; i >= 0; i-- {
			if a.chat[i].ID != item.ID {
				continue
			}
			start := i
			for start > 0 && a.chat[start-1].Kind == ChatTool {
				start--
			}
			tools = append(tools, a.chat[start:i]...)
			break
		}
	}
	var refs []chatFileRef
	type turnSnap struct {
		all    bool
		has    bool
		before string
		after  string
	}
	snaps := map[string]*turnSnap{}
	for _, tool := range tools {
		if a.messageFileOrigin(tool) != origin {
			continue
		}
		for _, ref := range turnChangeRefs(tool) {
			path, ok := a.chatChangePath(origin, ref.Path)
			if !ok {
				continue
			}
			sn := snaps[path]
			if sn == nil {
				sn = &turnSnap{all: true}
				snaps[path] = sn
			}
			if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
				if sn.all {
					if !sn.has {
						sn.before = ref.BeforeText
						sn.has = true
					}
					sn.after = ref.AfterText
				}
			} else {
				sn.all = false
				sn.has = false
			}
			ref.Path = path
			refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
		}
	}
	for i := range refs {
		if sn := snaps[refs[i].Path]; sn != nil && sn.all && sn.has {
			refs[i].BeforeText = sn.before
			refs[i].AfterText = sn.after
			refs[i].Added, refs[i].Deleted = core.LineDiffCounts(sn.before, sn.after)
			refs[i].Counted = true
			continue
		}
		if !refs[i].Counted && len(refs[i].Ops) > 0 {
			refs[i].Added, refs[i].Deleted = agentOpsCounts(refs[i].Ops)
			refs[i].Counted = true
		}
	}
	slices.SortStableFunc(refs, func(x, y chatFileRef) int { return strings.Compare(x.Path, y.Path) })
	return refs
}

// turnChangeRefs is one tool call's changed files, preferring host-observed
// patches, then reparsed tool input (only when completed successfully), else
// recorded chips.
func turnChangeRefs(tool ChatItem) []chatFileRef {
	refs := observedChatFiles(tool)
	if tool.ToolDone && !tool.ToolOK {
		snaps := refs[:0]
		for _, ref := range refs {
			if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
				snaps = append(snaps, ref)
			}
		}
		refs = snaps
	}
	if len(refs) == 0 {
		refs = chatToolFiles(tool.ToolName, tool.ToolInput)
		if len(refs) == 0 {
			refs = completedChatFiles(tool)
		} else if !tool.ToolDone || !tool.ToolOK {
			return nil
		}
	}
	var out []chatFileRef
	for _, ref := range refs {
		if ref.Tool && !ref.Dir {
			out = append(out, ref)
		}
	}
	return out
}

// chatChangePath names one changed file relative to the chat's project root.
// The root is the target the message was captured with; a remote chat's
// panel root says only "项目", so its project's machine path fills in.
func (a *App) chatChangePath(origin chatFileOrigin, path string) (string, bool) {
	if path == "" || strings.ContainsAny(path, "\x00\r\n\t") {
		return "", false
	}
	if !filepath.IsAbs(path) {
		rel := filepath.ToSlash(filepath.Clean(path))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		return rel, true
	}
	root := strings.TrimSpace(origin.Target.Root)
	if !filepath.IsAbs(root) && origin.ProjectID != "" {
		if project, ok := a.projectByID(origin.ProjectID); ok {
			root = strings.TrimSpace(project.Path)
		}
	}
	if !filepath.IsAbs(root) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// assistantFileRows draws the turn's changes under its reply: one quiet row
// per file, named relative to the project, with the lines this turn added
// and removed. A short turn shows its rows; a longer one starts as one
// summary line and folds out on a click. The rows follow the transcript:
// the batch of calls they come from changes without this reply changing.
func (a *App) assistantFileRows(item ChatItem) {
	origin := a.messageFileOrigin(item)
	refs := ui.NewMemoFunc(func() []chatFileRef {
		a.chatRows.Get()
		return a.assistantChangeFiles(item, origin)
	}, func(x, y []chatFileRef) bool { return reflect.DeepEqual(x, y) })
	ui.Dynamic(func() {
		v := refs.Get()
		if len(v) == 0 {
			return
		}
		if a.mobileMode {
			ui.Column().Style(
				s.Width(s.Fill), s.MaxWidth(jui.ChatContentWidth),
				s.Radius(jui.RadiusMD), s.Padding(jui.Space4),
				s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
			).Children(func() {
				if len(v) == 1 {
					a.mobileChatChangeRow(item.ID, origin, v[0])
					return
				}
				a.chatChangeList(item.ID, origin, v)
			})
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(jui.ChatContentWidth)).Children(func() {
			if len(v) == 1 {
				a.chatChangeRow(origin, v[0])
				return
			}
			a.chatChangeList(item.ID, origin, v)
		})
	})
}

func (a *App) chatChangeList(id string, origin chatFileOrigin, refs []chatFileRef) {
	open, ok := a.fileMore[id]
	if !ok {
		open = len(refs) <= chatChangeOpenLimit
	}
	key := "chat changes " + id
	tip := "点击展开"
	if open {
		tip = "点击收起"
	}
	openSig := ui.NewSignal(open)
	parts := ui.CollapsibleBase(openSig)
	trigger := parts.Trigger.Key(key).Label(key).Tooltip(tip)
	if a.mobileMode {
		trigger.Style(s.Width(s.Fill), s.MinHeight(36), s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
	} else {
		trigger.Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
	}
	trigger.Children(func() {
		ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
			s.Rotate(func() float32 { return chatDisclosureAngle(openSig.Get()) }),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: jui.ScaledMs(jui.Motion().AccordionDuration), Ease: jui.FastOut()}, Pose: true})).Label("chat changes disclosure")
		ui.Textf("改动 %d 个文件", len(refs)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
			TextMuted), s.SingleLine(true), s.NoShrink(true))
		ui.Spacer()
		if added, deleted, ok := chatChangeTotals(refs); ok {
			if a.mobileMode {
				ui.Textf("+%d", added).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Success), s.SingleLine(true), s.NoShrink(true))
				ui.Textf("−%d", deleted).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Danger), s.SingleLine(true), s.NoShrink(true))
			} else {
				ui.Textf("+%d", added).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Success), s.SingleLine(true), s.NoShrink(true))
				ui.Textf("−%d", deleted).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Danger), s.SingleLine(true), s.NoShrink(true))
			}
		}
	})
	trigger.OnChange(func() {
		a.fileMore[id] = openSig.Peek()
		a.publishUI()
	})
	parts.Panel(func(panel ui.Element) {
		if a.mobileMode {
			panel.Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Padding(jui.SpaceTight, 0, 0, 0))
			for _, ref := range refs {
				mobileHairline(10)
				a.mobileChatChangeRow(id, origin, ref)
			}
			return
		}
		panel.Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Padding(jui.SpaceTight, 0, 0, 0))
		for _, ref := range refs {
			a.chatChangeRow(origin, ref)
		}
	})
}

type mobileInlineChangeSnap struct {
	open     bool
	whole    bool
	agentKey string
	sig      string
	content  agentChangeContent
	file     agentChangeFile
}

func sameMobileInlineChangeSnap(x, y mobileInlineChangeSnap) bool {
	if x.open != y.open || x.whole != y.whole || x.agentKey != y.agentKey || x.sig != y.sig {
		return false
	}
	if !x.open {
		return true
	}
	return x.content == y.content && sameAgentChangeFiles([]agentChangeFile{x.file}, []agentChangeFile{y.file})
}

func (a *App) mobileChatChangeRow(itemID string, origin chatFileOrigin, ref chatFileRef) {
	rowKey := origin.ChatID + "\x00" + itemID + "\x00" + ref.Path
	snap := selFunc(a, func() mobileInlineChangeSnap {
		open := a.mobileUI.chatChangeOpen[rowKey]
		if !open {
			return mobileInlineChangeSnap{}
		}
		f, agentKey := a.mobileInlineChangeFile(origin, ref)
		st := &a.agentChanges
		st.ensure()
		return mobileInlineChangeSnap{
			open:     true,
			whole:    st.whole[agentKey],
			agentKey: agentKey,
			sig:      agentChangeFileSig(f),
			content:  st.files[agentKey],
			file:     f,
		}
	}, sameMobileInlineChangeSnap)

	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
		dir, name := splitChatChangePath(ref.Path)
		row := ui.ButtonBase().Label("chat file "+ref.Path).
			Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
		row.Children(func() {
			ui.Icon(jui.IconDown).Style(
				s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
				s.Rotate(func() float32 { return chatDisclosureAngle(snap.Get().open) }),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: jui.ScaledMs(jui.Motion().AccordionDuration), Ease: jui.FastOut()}, Pose: true}),
			)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Text(name).Style(s.Font("monospace"), s.FontSize(13), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
				if dir != "" {
					ui.Text(strings.TrimSuffix(dir, "/")).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				}
			})
			switch {
			case ref.Truncated:
				ui.Text("差异过大").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
			case ref.Counted:
				if ref.Added > 0 {
					ui.Textf("+%d", ref.Added).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(12), s.TextColor(s.Palette.Success), s.SingleLine(true), s.NoShrink(true))
				}
				if ref.Deleted > 0 {
					ui.Textf("−%d", ref.Deleted).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(12), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.NoShrink(true))
				}
			}
		})
		row.OnClick(func() {
			a.mobileToggleInlineChange(rowKey, origin, ref)
		})
		row.ContextMenu(func(m *ui.Menu) { a.chatFileContextMenu(m, origin, ref) })

		ui.Dynamic(func() {
			st := snap.Get()
			if !st.open {
				return
			}
			ui.Column().Style(
				jui.AccordionPanelMotion(),
				s.Width(s.Fill), s.Radius(jui.RadiusSM), s.Background(s.Palette.Background),
				s.Padding(jui.SpaceTight, 0, jui.Space8, 0), s.Overflow(s.Clip),
			).Children(func() {
				if ref.Truncated && len(st.file.Ops) == 0 && !st.file.HasSnapshot {
					ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						ui.Text("本次改动过大，差异未保留").Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
						a.mobilePillButton("打开文件", "agent change open file "+ref.Path, false, func() {
							a.openChatFile(origin, ref, nil)
						})
					})
					return
				}
				a.agentChangeBody(st.file, st.agentKey)
			})
		})
	})
}

// chatChangeTotals adds the lists' line counts. The summary shows them only
// when every row has one, so a partial total never reads as the turn's.
func chatChangeTotals(refs []chatFileRef) (added, deleted int, ok bool) {
	counted := 0
	for _, ref := range refs {
		if !ref.Counted {
			continue
		}
		counted++
		added += ref.Added
		deleted += ref.Deleted
	}
	return added, deleted, counted > 0 && counted == len(refs)
}

func (a *App) chatChangeRow(origin chatFileOrigin, ref chatFileRef) {
	tip := ref.Path
	if abs := resolvedChatFile(origin.Target.Root, ref.Path); abs != ref.Path {
		tip = abs
	}
	switch {
	case ref.Truncated:
		tip += "\n本次改动过大，差异未保留"
	case ref.Counted:
		tip += fmt.Sprintf("\n本次改动 +%d −%d", ref.Added, ref.Deleted)
	}
	tip += "\n点击在侧边栏查看改动，右键打开文件"
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("chat file " + ref.Path).Tooltip(tip)
	row.Children(func() {
		dir, name := splitChatChangePath(ref.Path)
		spans := make([]ui.Span, 0, 2)
		if dir != "" {
			spans = append(spans, ui.Span{Text: dir, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.TextMuted))})
		}
		spans = append(spans, ui.Span{Text: name, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.Text))})
		ui.Spans(spans).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		switch {
		case ref.Truncated:
			ui.Text("差异过大").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
		case ref.Counted:
			if ref.Added > 0 {
				ui.Textf("+%d", ref.Added).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Success), s.SingleLine(true), s.NoShrink(true))
			}
			if ref.Deleted > 0 {
				ui.Textf("−%d", ref.Deleted).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Danger), s.SingleLine(true), s.NoShrink(true))
			}
		}
	})
	row.OnClick(func() {
		a.openAgentChangeFileInPanel(origin, ref.Path)
	})
	row.ContextMenu(func(m *ui.Menu) { a.chatFileContextMenu(m, origin, ref) })
}

func splitChatChangePath(path string) (dir, name string) {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i+1], path[i+1:]
	}
	return "", path
}

var iconChatDiff = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none"><path d="M4.75 8.6C4.75 6.185 4.75 4.654 5.702 3.702C6.654 2.75 8.185 2.75 10.6 2.75L13.4 2.75C15.815 2.75 17.346 2.75 18.298 3.702C19.25 4.654 19.25 6.185 19.25 8.6L19.25 15.4C19.25 17.815 19.25 19.346 18.298 20.298C17.346 21.25 15.815 21.25 13.4 21.25L10.6 21.25C8.185 21.25 6.654 21.25 5.702 20.298C4.75 19.346 4.75 17.815 4.75 15.4Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M9 10.25L15 10.25M12 7.25L12 13.25" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M9 16.75L15 16.75" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)

// chatFileContextMenu is the change row's actions: open the file, this
// call's diff, or the workspace's own diff.
func (a *App) chatFileContextMenu(m *ui.Menu, origin chatFileOrigin, ref chatFileRef) {
	m.Style(jui.MenuStyle())
	m.Item("打开文件").OnClick(func() {
		a.openChatFile(origin, ref, nil)
	})
	if ref.Counted && ref.Patch != "" {
		m.Item("查看本次改动差异").OnClick(func() {
			a.openChatFile(origin, ref, &chatFileDiffRequest{patch: ref.Patch, added: ref.Added, deleted: ref.Deleted})
		})
	}
	if !ref.Dir {
		m.Item("查看工作区差异").OnClick(func() {
			a.openChatFile(origin, ref, &chatFileDiffRequest{workspace: true})
		})
	}
}
