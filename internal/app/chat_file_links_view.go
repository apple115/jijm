package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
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

func (a *App) assistantFileRows(c *ui.Context, item ChatItem) {
	origin := a.messageFileOrigin(item)
	var refs []chatFileRef
	// Only the immediately preceding tool batch contributes; an earlier turn
	// or an earlier assistant response is not attributed to this message.
	for i := len(a.chat) - 1; i >= 0; i-- {
		if a.chat[i].ID != item.ID {
			continue
		}
		start := i
		for start > 0 && i-start < chatFileLimit && a.chat[start-1].Kind == ChatTool {
			start--
		}
		for _, tool := range a.chat[start:i] {
			if a.messageFileOrigin(tool) == origin {
				refs = mergeChatFileRefs(refs, completedChatFiles(tool), origin.Target.Root)
			}
		}
		break
	}
	references := item.Files
	if references == nil && !a.itemStreaming(item) {
		references = a.partsForItem(item).fileRefs()
	}
	refs = mergeChatFileRefs(refs, references, origin.Target.Root)
	open := a.fileMore[item.ID]
	shown, hidden := chatFileRowWindow(refs, open)
	if len(shown) == 0 && hidden <= 0 {
		return
	}
	ui.Column(c).FillWidth().MaxWidth(chatContentWidth).Gap(8).Children(func() {
		a.chatFileRows(c, origin, shown)
		if hidden > 0 {
			a.chatFileRowsMore(c, item.ID, hidden, open)
		}
	})
}

var iconChatDiff = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M5 3h10l4 4v14H5zM8 9h6M11 6v6M8 16h6"/></svg>`)

// chatFileRows draws the message's files the way the design does: one
// wrapping row of small sand chips, each naming a file or directory. A
// click opens it; the diff actions stay available from the chip's context
// menu, so the row keeps the design's quiet rhythm.
func (a *App) chatFileRows(c *ui.Context, origin chatFileOrigin, refs []chatFileRef) {
	t := c.Theme()
	if len(refs) == 0 {
		return
	}
	ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Label("chat files").Children(func() {
		for _, ref := range refs {
			label := ref.Path
			if ref.Dir {
				if !strings.HasSuffix(label, "/") {
					label += "/"
				}
			} else if ref.Line > 0 {
				label += fmt.Sprintf(":%d", ref.Line)
			}
			tip := origin.Target.On + ":" + resolvedChatFile(origin.Target.Root, ref.Path)
			if ref.Counted && ref.Patch != "" {
				tip += fmt.Sprintf("\n本次工具改动 +%d −%d（右键查看差异）", ref.Added, ref.Deleted)
			}
			chip := ui.ButtonBase(c).Height(20).Padding(0, 7).Radius(4).Gap(5).
				Background(t.SurfaceHover).MaxWidth(240).
				Label("chat file " + ref.Path).Tooltip(tip)
			chip.Children(func() {
				ui.Text(c, label).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Shrink(1)
				if ref.Counted && ref.Patch != "" {
					ui.Text(c, fmt.Sprintf("+%d", ref.Added)).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.Success).Shrink(0)
					ui.Text(c, fmt.Sprintf("−%d", ref.Deleted)).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.Danger).Shrink(0)
				}
				if ref.Truncated {
					// The counts are gone because the combined patch passed
					// the limit; the chip still says an edit happened.
					ui.Text(c, "差异过大").FontSize(textSize(textInterface, -2)).
						TextColor(inkTertiaryColor(t)).Shrink(0)
				}
			})
			if chip.Clicked() {
				a.openChatFile(origin, ref, nil)
			}
			chip.ContextMenu(func(m *ui.Menu) {
				if m.Item("打开文件").Chosen() {
					a.openChatFile(origin, ref, nil)
				}
				if ref.Counted && ref.Patch != "" {
					if m.Item("查看本次改动差异").Chosen() {
						a.openChatFile(origin, ref, &chatFileDiffRequest{patch: ref.Patch, added: ref.Added, deleted: ref.Deleted})
					}
				}
				if !ref.Dir {
					if m.Item("查看工作区差异").Chosen() {
						a.openChatFile(origin, ref, &chatFileDiffRequest{workspace: true})
					}
				}
			})
		}
	})
}

// chatFileRowsMore is the assistant file list's fold toggle. It is keyed by
// the message ID so its state survives a chat switch and a history replay.
// It is a CollapsibleBase, as the tool groups are: the header toggles with
// Enter or Space while focused, assistive technology sees a disclosure
// with its expanded state, and the arrow it draws turns from right to down
// in the same leading position every chat fold uses.
func (a *App) chatFileRowsMore(c *ui.Context, id string, hidden int, open bool) {
	t := c.Theme()
	tip := fmt.Sprintf("展开其余 %d 个文件", hidden)
	if open {
		tip = "收起文件列表"
	}
	key := "chat files more " + id
	parts := ui.CollapsibleBase(c.Key(key), &open)
	trigger := parts.Trigger.FillWidth().Gap(6).Padding(3, 4).Radius(4).
		Label(key).Tooltip(tip)
	trigger.Children(func() {
		label := fmt.Sprintf("更多 %d 个", hidden)
		if open {
			label = "收起"
		}
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).
			Rotate(chatDisclosureAngle(open)).Shrink(0)
		ui.Text(c, label).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
	if trigger.Hovered() {
		trigger.Background(t.SurfaceHover)
	}
	if trigger.Changed() {
		a.fileMore[id] = open
	}
}
