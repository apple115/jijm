package app

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
	"jijm/internal/host"
)

const chatFileLimit = 64
const chatFileTextLimit = 128 * 1024

// chatFileRowLimit is how many file rows an assistant message shows before
// folding the rest behind one toggle row.
const chatFileRowLimit = 6

// Captured when a message arrives, including messages of an inactive chat.
// An unresolved project stays unresolved instead of falling back to local disk.
type chatFileOrigin struct {
	chatID, projectID string
	target            filesTarget
	err               string
}

type chatFileRef struct {
	path           string
	dir            bool
	line           int
	tool           bool
	counted        bool
	added, deleted int
	patch          string
	// truncated marks a tool diff too large to keep. Silently dropping the
	// chip would leave the file looking like a plain read, so the row says
	// the diff was not kept.
	truncated bool
}

type chatFileBinding struct {
	origin    chatFileOrigin
	epoch     int
	project   Project
	projectID string
	target    filesTarget
}

func (a *App) chatFileOriginFor(chat *chatState) chatFileOrigin {
	o := chatFileOrigin{}
	if chat == nil {
		o.err = "无法确定文件所属会话"
		return o
	}
	o.chatID, o.projectID = chat.meta.ID, chat.meta.ProjectID
	o.target = filesTarget{key: "chat:" + o.chatID, root: a.cwd}
	if o.projectID != "" {
		p, ok := a.projectByID(o.projectID)
		if !ok {
			o.err = "会话项目尚未加载，无法确定文件所在机器"
			return o
		}
		if hostID := a.remoteProjectHostID(p.Machine, p.HostID); hostID != "" {
			// A project bound to a paired host keeps its files on that host.
			// The identity is the Files tab's, so a chat jump and the panel
			// read the same source and a local read can never be substituted.
			on := strings.TrimSpace(chat.meta.Host)
			if on == "" {
				on = a.hostDisplayName(hostID)
			}
			o.target = filesTarget{
				key:  "remote:" + o.chatID + "\x00" + o.projectID,
				on:   on,
				root: remoteFilesRoot,
			}
		} else {
			o.target.on, o.target.root = p.Machine, p.Path
		}
	} else {
		// An explicitly owned remote run can supply a projectless chat's
		// origin. Ambiguous machines/roots must never resolve locally.
		var owned *Run
		for i := range a.runs {
			r := &a.runs[i]
			if r.ChatID != o.chatID {
				continue
			}
			if owned != nil && (owned.Host != r.Host || owned.Cwd != r.Cwd) {
				o.err = "会话包含多个工作目录，无法确定文件来源"
				return o
			}
			owned = r
		}
		if owned != nil {
			o.target.on, o.target.root = owned.Host, owned.Cwd
		}
	}
	// The remote root is the Files tab's panel path, not a local directory.
	if isRemoteFilesTarget(o.target) {
		return o
	}
	if !filepath.IsAbs(o.target.root) {
		o.err = "无法确定文件所在目录"
	}
	return o
}

// remoteChatFileRel resolves one chat file reference against the host
// project path. The result is the project-relative, slash-separated path
// files.read expects; a reference outside the project is refused instead of
// being sent to the host.
func remoteChatFileRel(root, ref string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" || !filepath.IsAbs(root) {
		return "", false
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsRune(ref, '\x00') {
		return "", false
	}
	var path string
	if filepath.IsAbs(ref) {
		path = filepath.Clean(ref)
	} else {
		path = filepath.Clean(filepath.Join(root, ref))
	}
	root = filepath.Clean(root)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func (a *App) messageFileOrigin(item ChatItem) chatFileOrigin {
	if item.FileOrigin.chatID != "" || item.FileOrigin.err != "" {
		return item.FileOrigin
	}
	// Compatibility for manually assembled preview/test rows.
	return a.chatFileOriginFor(a.active())
}

var chatFileLine = regexp.MustCompile(`^(.*?):([1-9][0-9]*)(?::[1-9][0-9]*)?$`)
var chatFileAnchor = regexp.MustCompile(`^L([1-9][0-9]*)(?:-L?[1-9][0-9]*)?$`)

// Destinations come from mygo's Markdown parser; spaces remain literal. URI
// schemes, hosts, queries and non-line anchors are not filesystem references.
func chatFileDestination(dest string) (chatFileRef, bool) {
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = dest[1 : len(dest)-1]
	}
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") || strings.ContainsAny(dest, "\x00\r\n\t") {
		return chatFileRef{}, false
	}
	line := 0
	if i := strings.LastIndexByte(dest, '#'); i >= 0 {
		m := chatFileAnchor.FindStringSubmatch(dest[i+1:])
		if m == nil {
			return chatFileRef{}, false
		}
		line, _ = strconv.Atoi(m[1])
		dest = dest[:i]
	}
	if m := chatFileLine.FindStringSubmatch(dest); m != nil {
		if line == 0 {
			line, _ = strconv.Atoi(m[2])
		}
		dest = m[1]
	}
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return chatFileRef{}, false
	}
	// Clean first, then validate again: "./", "../" and "a/../" clean to a
	// dot path that a click would reject, so they must not become chips.
	clean := filepath.Clean(u.Path)
	if !chatFilePath(clean) {
		return chatFileRef{}, false
	}
	// A trailing slash names a directory. Keep that hint so a click can verify
	// and browse it instead of reading it as a file; a directory without the
	// slash is recognized by the machine runner when the read reports one.
	dir := strings.HasSuffix(u.Path, "/")
	if dir {
		line = 0
	}
	return chatFileRef{path: clean, dir: dir, line: line}, true
}

func chatFilePath(path string) bool {
	return path != "" && path != "." && path != ".." && len(path) <= 4096 &&
		!strings.ContainsAny(path, "\x00\r\n\t") && !strings.Contains(path, "://") &&
		!strings.HasPrefix(path, "~") && !strings.HasPrefix(path, "//")
}

// chatInlineCodeExts are the extensions an extensionless-directory context
// trusts in inline code. Inline code is prose: `Project.ID` and
// `project.upsert` have a filepath.Ext but are identifiers, while
// `internal/doc/workspace.go` keeps its slash and needs no whitelist.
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
			if _, image := imageMime(ref.path); !ok || image {
				continue
			}
			// A directory needs no extension; a file without a slash must
			// pass the inline-code filename rule. Explicit links keep the
			// older, looser destination rule.
			if code && !ref.dir && !chatInlineCodeFile(ref.path) {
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

func resolvedChatFile(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(root, path)
}

func mergeChatFileRefs(dst, src []chatFileRef, root string) []chatFileRef {
	for _, ref := range src {
		found := -1
		for i := range dst {
			if resolvedChatFile(root, dst[i].path) == resolvedChatFile(root, ref.path) {
				found = i
				break
			}
		}
		if found < 0 {
			if len(dst) < chatFileLimit {
				dst = append(dst, ref)
			}
			continue
		}
		old := &dst[found]
		old.dir = old.dir || ref.dir
		if old.line == 0 {
			old.line = ref.line
		}
		if !ref.tool {
			continue
		}
		if !old.tool {
			*old = ref
			continue
		}
		old.counted = old.counted && ref.counted
		old.added += ref.added
		old.deleted += ref.deleted
		if old.truncated || len(old.patch)+len(ref.patch) > chatFileTextLimit {
			// Once the combined patch is over the limit it cannot come
			// back under it by adding more; keep the fact so the row can
			// explain the missing diff.
			old.patch, old.counted, old.truncated = "", false, true
		} else {
			old.patch += ref.patch
		}
	}
	return dst
}

func completedChatFiles(item ChatItem) []chatFileRef {
	refs := append([]chatFileRef(nil), item.Files...)
	if !item.ToolDone || !item.ToolOK {
		for i := range refs {
			refs[i].counted, refs[i].patch, refs[i].tool, refs[i].truncated = false, "", false, false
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
				refs = mergeChatFileRefs(refs, completedChatFiles(tool), origin.target.root)
			}
		}
		break
	}
	references := item.Files
	if references == nil {
		references = chatTextFiles(item.Text)
	}
	refs = mergeChatFileRefs(refs, references, origin.target.root)
	open := a.fileMore[item.ID]
	shown, hidden := chatFileRowWindow(refs, open)
	a.chatFileRows(c, origin, shown)
	if hidden > 0 {
		a.chatFileRowsMore(c, item.ID, hidden, open)
	}
}

// chatFileRowWindow is the rows an assistant message's file list draws. Up
// to chatFileRowLimit rows always show; beyond that the rest wait behind the
// toggle unless it is open. hidden is the number folded away, whether or not
// the list is open, so the toggle can still name it while the list is open.
func chatFileRowWindow(refs []chatFileRef, open bool) (shown []chatFileRef, hidden int) {
	if len(refs) <= chatFileRowLimit {
		return refs, 0
	}
	hidden = len(refs) - chatFileRowLimit
	if open {
		return refs, hidden
	}
	return refs[:chatFileRowLimit], hidden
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
			label := ref.path
			if ref.dir {
				if !strings.HasSuffix(label, "/") {
					label += "/"
				}
			} else if ref.line > 0 {
				label += fmt.Sprintf(":%d", ref.line)
			}
			tip := origin.target.on + ":" + resolvedChatFile(origin.target.root, ref.path)
			if ref.counted && ref.patch != "" {
				tip += fmt.Sprintf("\n本次工具改动 +%d −%d（右键查看差异）", ref.added, ref.deleted)
			}
			chip := ui.ButtonBase(c).Height(20).Padding(0, 7).Radius(4).Gap(5).
				Background(t.SurfaceHover).MaxWidth(240).
				Label("chat file " + ref.path).Tooltip(tip)
			chip.Children(func() {
				ui.Text(c, label).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Shrink(1)
				if ref.counted && ref.patch != "" {
					ui.Text(c, fmt.Sprintf("+%d", ref.added)).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.Success).Shrink(0)
					ui.Text(c, fmt.Sprintf("−%d", ref.deleted)).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.Danger).Shrink(0)
				}
				if ref.truncated {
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
				if ref.counted && ref.patch != "" {
					if m.Item("查看本次改动差异").Chosen() {
						a.openChatFile(origin, ref, &chatFileDiffRequest{patch: ref.patch, added: ref.added, deleted: ref.deleted})
					}
				}
				if !ref.dir {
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

func (a *App) chatFileBindingValid(b *chatFileBinding) bool {
	if b == nil {
		return true
	}
	chat := a.active()
	if chat == nil || chat.meta.ID != b.origin.chatID || a.chatFileEpoch != b.epoch || chat.meta.ProjectID != b.projectID {
		return false
	}
	p, _ := a.projectByID(b.projectID)
	return sameProjectFields(p, b.project)
}

func (a *App) openChatFile(origin chatFileOrigin, ref chatFileRef, diff *chatFileDiffRequest) {
	if origin.chatID != a.activeChatID {
		return
	}
	if origin.err != "" {
		a.notify(origin.err, true)
		return
	}
	if isRemoteFilesTarget(origin.target) {
		a.openRemoteChatFile(origin, ref, diff)
		return
	}
	if !chatFilePath(ref.path) || !filepath.IsAbs(origin.target.root) {
		return
	}
	path := resolvedChatFile(origin.target.root, ref.path)
	target := origin.target
	// An explicit absolute reference may live outside the project. Give the
	// existing Files helper that file's parent as its browsing boundary.
	if !filesInside(target.root, path) {
		target.root = filepath.Dir(path)
	}
	chat := a.active()
	p, _ := a.projectByID(chat.meta.ProjectID)
	binding := &chatFileBinding{origin: origin, epoch: a.chatFileEpoch, project: p, projectID: chat.meta.ProjectID, target: target}
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.stopTerminal()
	w := &a.files.workspace
	// A trailing slash is an explicit directory request. Stat it on the
	// target machine first, so a regular file named "main.go/" is reported
	// instead of being listed as a one-entry directory. A directory without
	// the slash is detected by the read and switched to a listing there.
	if diff == nil && (ref.dir || strings.HasSuffix(ref.path, "/")) {
		a.beginFilesNavigation(filesRequest{target: target, file: path, dirHint: true, link: binding})
		return
	}
	if diff == nil && w.document.target == target && w.document.path == path {
		w.jumpPath, w.jumpLine, w.next = path, ref.line, nil
		w.markdownSource = ref.line > 0
		a.files.req.link = binding
		return
	}
	req := filesRequest{target: target, file: path, line: ref.line, link: binding, diff: diff}
	// Remember the reference as written when it is relative and stays inside
	// the chat's project root. Only that kind may be resolved by a bounded
	// suffix search when the joined path is missing; an absolute path or one
	// that leaves the root is never searched.
	if !filepath.IsAbs(ref.path) && filesInside(origin.target.root, path) && (diff == nil || diff.workspace) {
		req.linkRef = filepath.ToSlash(ref.path)
	}
	a.beginFilesNavigation(req)
}

func (a *App) openRemoteChatFile(origin chatFileOrigin, ref chatFileRef, diff *chatFileDiffRequest) {
	chat := a.active()
	if chat == nil || chat.meta.ID != origin.chatID {
		return
	}
	if !chatFilePath(ref.path) {
		return
	}
	p, ok := a.projectByID(origin.projectID)
	if !ok {
		a.notify("会话项目尚未加载，无法确定文件所在机器", true)
		return
	}
	rel, ok := remoteChatFileRel(p.Path, ref.path)
	if !ok {
		a.notify("文件在项目外，无法在 host 上打开", true)
		return
	}
	panelTarget, ok := a.remoteFilesPanelTarget()
	if !ok || panelTarget.link.State() != remoteChatOnline ||
		remoteFilesTarget(panelTarget) != origin.target {
		a.notify("host 离线", true)
		return
	}
	target := origin.target
	panelPath := filepath.Join(target.root, filepath.FromSlash(rel))
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.stopTerminal()
	if diff != nil {
		a.beginRemoteChatFileDiff(panelTarget, target, panelPath, ref.line, p.Path, rel, diff)
		return
	}
	w := &a.files.workspace
	if ref.dir || strings.HasSuffix(ref.path, "/") {
		a.beginFilesRequest(target, panelPath, "")
		return
	}
	if w.document.target == target && w.document.path == panelPath {
		w.jumpPath, w.jumpLine, w.next = panelPath, ref.line, nil
		w.markdownSource = ref.line > 0
		return
	}
	a.beginFilesRequestAt(target, "", panelPath, ref.line)
}

func (a *App) beginRemoteChatFileDiff(panel remotePanelTarget, target filesTarget, panelPath string, line int, projectRoot, rel string, diff *chatFileDiffRequest) {
	req := filesRequest{target: target, file: panelPath, line: line, diff: diff}
	if !diff.workspace {
		a.beginFilesNavigation(req)
		return
	}
	if !a.filesRequestValid(req) {
		return
	}
	if a.files.workspace.dirty() || a.files.workspace.saving {
		a.notify("请先保存或放弃当前文件改动，再查看工作区差异", true)
		return
	}
	gitHost := a.remoteHost(panel).Git()
	ref := host.ProjectRef{ProjectID: panel.projectID, Machine: panel.host}
	seq := a.prepareRemoteChatDiffNavigation(req)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		res := fetchRemoteChatFileWorkspaceDiff(ctx, gitHost, ref, projectRoot, rel)
		data := filesData{file: panelPath, diff: &chatFileDiffData{
			patch: res.patch, added: res.added, deleted: res.deleted, counted: res.counted,
		}}
		data.err = res.err
		a.submit(func() { a.applyFilesResult(seq, data) })
	}()
}

func (a *App) prepareRemoteChatDiffNavigation(req filesRequest) int {
	target, file := req.target, req.file
	a.files.gitFile = nil
	a.files.notice = ""
	a.files.workspace.searchSeq++
	a.files.workspace.searched, a.files.workspace.searching = false, false
	if a.files.req.target != target {
		a.files.navigation = filesData{}
		a.files.workspace.hits = nil
		a.files.workspace.limited, a.files.workspace.skipped = false, 0
		a.files.workspace.selected, a.files.workspace.resultRow = -1, -1
		a.files.workspace.query = ""
	}
	a.files.workspace.document = filesDocument{}
	a.files.workspace.markdownSource = req.line > 0
	a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion = "", 0
	a.files.workspace.saveErr = ""
	a.files.workspace.next = nil
	a.files.selected, a.files.scrollTop = -1, true
	a.files.seq++
	a.files.loading = true
	if a.files.req.target != target {
		a.files.data = filesData{}
	}
	req.seq = a.files.seq
	a.files.req = req
	a.files.pending = nil
	a.files.workspace.jumpPath, a.files.workspace.jumpLine = file, req.line
	return req.seq
}

// A chat switch invalidates pending reads and pending dirty-document actions.
// The draft itself remains owned by the machine/path it was opened from.
func (a *App) invalidateChatFileNavigation() {
	a.chatFileEpoch++
	a.files.workspace.next = nil
	if a.files.req.link != nil {
		a.files.seq++
		a.files.pending, a.files.loading = nil, false
		if !a.files.workspace.dirty() && !a.files.workspace.saving {
			a.resetFiles()
		}
	}
}
