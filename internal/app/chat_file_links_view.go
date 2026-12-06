package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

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
func (a *App) assistantChangeFiles(item ChatItem, origin chatFileOrigin) []chatFileRef {
	var refs []chatFileRef
	for i := len(a.chat) - 1; i >= 0; i-- {
		if a.chat[i].ID != item.ID {
			continue
		}
		start := i
		for start > 0 && i-start < chatFileLimit && a.chat[start-1].Kind == ChatTool {
			start--
		}
		for _, tool := range a.chat[start:i] {
			if a.messageFileOrigin(tool) != origin {
				continue
			}
			for _, ref := range completedChatFiles(tool) {
				if !ref.Tool || ref.Dir {
					continue
				}
				path, ok := a.chatChangePath(origin, ref.Path)
				if !ok {
					continue
				}
				ref.Path = path
				refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
			}
		}
		break
	}
	slices.SortStableFunc(refs, func(x, y chatFileRef) int { return strings.Compare(x.Path, y.Path) })
	return refs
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
// summary line and folds out on a click.
func (a *App) assistantFileRows(c *ui.Context, item ChatItem) {
	origin := a.messageFileOrigin(item)
	refs := a.assistantChangeFiles(item, origin)
	if len(refs) == 0 {
		return
	}
	ui.Column(c).FillWidth().MaxWidth(jui.ChatContentWidth).Children(func() {
		if len(refs) == 1 {
			a.chatChangeRow(c, origin, refs[0])
			return
		}
		a.chatChangeList(c, item.ID, origin, refs)
	})
}

func (a *App) chatChangeList(c *ui.Context, id string, origin chatFileOrigin, refs []chatFileRef) {
	t := c.Theme()
	open, ok := a.fileMore[id]
	if !ok {
		open = len(refs) <= chatChangeOpenLimit
	}
	key := "chat changes " + id
	tip := "点击展开"
	if open {
		tip = "点击收起"
	}
	parts := ui.CollapsibleBase(c.Key(key), &open)
	trigger := parts.Trigger.FillWidth().Gap(6).Padding(3, 6).Radius(6).
		AlignItems(ui.Center).Label(key).Tooltip(tip)
	trigger.Children(func() {
		ui.Icon(c, jui.IconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
			Rotate(chatDisclosureAngle(open)).Label("chat changes disclosure")
		ui.Text(c, fmt.Sprintf("改动 %d 个文件", len(refs))).FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).SingleLine().Shrink(0)
		ui.Spacer(c)
		if added, deleted, ok := chatChangeTotals(refs); ok {
			ui.Text(c, fmt.Sprintf("+%d", added)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.Success).SingleLine().Shrink(0)
			ui.Text(c, fmt.Sprintf("−%d", deleted)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.Danger).SingleLine().Shrink(0)
		}
	})
	if trigger.Hovered() {
		trigger.Background(t.SurfaceHover)
	}
	if trigger.Changed() {
		a.fileMore[id] = open
	}
	parts.Panel(func() {
		ui.Column(c).FillWidth().Gap(1).Padding(2, 0, 0, 0).Children(func() {
			for _, ref := range refs {
				a.chatChangeRow(c, origin, ref)
			}
		})
	})
}

// chatChangeTotals adds the lists' line counts. The summary shows them only
// when every row has one, so a partial total never reads as the turn's.
func chatChangeTotals(refs []chatFileRef) (added, deleted int, ok bool) {
	counted := 0
	for _, ref := range refs {
		if !ref.Counted || ref.Patch == "" {
			continue
		}
		counted++
		added += ref.Added
		deleted += ref.Deleted
	}
	return added, deleted, counted > 0 && counted == len(refs)
}

func (a *App) chatChangeRow(c *ui.Context, origin chatFileOrigin, ref chatFileRef) {
	t := c.Theme()
	tip := ref.Path
	if abs := resolvedChatFile(origin.Target.Root, ref.Path); abs != ref.Path {
		tip = abs
	}
	switch {
	case ref.Truncated:
		tip += "\n本次改动过大，差异未保留"
	case ref.Counted && ref.Patch != "":
		tip += fmt.Sprintf("\n本次改动 +%d −%d", ref.Added, ref.Deleted)
	}
	tip += "\n点击打开，右键查看差异"
	row := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 6).Radius(6).Gap(6).
		Label("chat file " + ref.Path).Tooltip(tip)
	row.Children(func() {
		dir, name := splitChatChangePath(ref.Path)
		spans := make([]ui.Span, 0, 2)
		if dir != "" {
			spans = append(spans, ui.Span{Text: dir, Font: "monospace", Size: textSize(textCode, 0), Color: t.TextMuted})
		}
		spans = append(spans, ui.Span{Text: name, Font: "monospace", Size: textSize(textCode, 0), Color: t.Text})
		ui.RichText(c, spans...).SingleLine().Grow(1).MinWidth(0)
		switch {
		case ref.Truncated:
			ui.Text(c, "差异过大").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().Shrink(0)
		case ref.Counted && ref.Patch != "":
			ui.Text(c, fmt.Sprintf("+%d", ref.Added)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.Success).SingleLine().Shrink(0)
			ui.Text(c, fmt.Sprintf("−%d", ref.Deleted)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.Danger).SingleLine().Shrink(0)
		}
	})
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.openChatFile(origin, ref, nil)
	}
	row.ContextMenu(func(m *ui.Menu) { a.chatFileContextMenu(m, origin, ref) })
}

func splitChatChangePath(path string) (dir, name string) {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i+1], path[i+1:]
	}
	return "", path
}

var iconChatDiff = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M5 3h10l4 4v14H5zM8 9h6M11 6v6M8 16h6"/></svg>`)

// chatFileContextMenu is the change row's actions: open the file, this
// call's diff, or the workspace's own diff.
func (a *App) chatFileContextMenu(m *ui.Menu, origin chatFileOrigin, ref chatFileRef) {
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
}
