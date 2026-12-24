package app

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/i18n"
)

const chatFileLimit = core.ChatFileLimit
const chatFileTextLimit = core.ChatFileTextLimit

// chatChangeOpenLimit is how many changed files a reply draws expanded. A
// longer turn starts as one summary line, so a big batch of edits never
// pushes the conversation down the page.
const chatChangeOpenLimit = 6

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
		o.Err = "无法确定文件所属会话"
		return o
	}
	o.ChatID, o.ProjectID = chat.meta.ID, chat.meta.ProjectID
	o.Target = filesTarget{Key: "chat:" + o.ChatID, Root: a.cwd}
	if o.ProjectID != "" {
		p, ok := a.projectByID(o.ProjectID)
		if !ok {
			o.Err = "会话项目尚未加载，无法确定文件所在机器"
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
			o.Target = filesTarget{
				Key:  "remote:" + o.ChatID + "\x00" + o.ProjectID,
				On:   on,
				Root: remoteFilesRoot,
			}
		} else {
			root := chatWorkspaceCwdFor(p, chat.meta)
			if root == "" {
				root = p.Path
			}
			o.Target.On, o.Target.Root = p.Machine, root
		}
	} else {
		// An explicitly owned remote run can supply a projectless chat's
		// origin. Ambiguous machines/roots must never resolve locally.
		var owned *Run
		for i := range a.runs {
			r := &a.runs[i]
			if r.ChatID != o.ChatID {
				continue
			}
			if owned != nil && (owned.Host != r.Host || owned.Cwd != r.Cwd) {
				o.Err = "会话包含多个工作目录，无法确定文件来源"
				return o
			}
			owned = r
		}
		if owned != nil {
			o.Target.On, o.Target.Root = owned.Host, owned.Cwd
		}
	}
	// The remote root is the Files tab's panel path, not a local directory.
	if isRemoteFilesTarget(o.Target) {
		return o
	}
	if !filepath.IsAbs(o.Target.Root) {
		o.Err = "无法确定文件所在目录"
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
	if ref == "" || strings.HasPrefix(ref, "~") || strings.ContainsRune(ref, '\x00') {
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
	if item.FileOrigin.ChatID != "" || item.FileOrigin.Err != "" {
		return item.FileOrigin
	}
	// Compatibility for manually assembled preview/test rows.
	return a.chatFileOriginFor(a.active())
}

var chatFileLine = regexp.MustCompile(`^(.*?):([1-9][0-9]*)(?::[1-9][0-9]*)?(?:-[1-9][0-9]*(?::[1-9][0-9]*)?)?$`)
var chatFileAnchor = regexp.MustCompile(`^[Ll]?([1-9][0-9]*)(?:[Cc][0-9]+)?(?:-[Ll]?[1-9][0-9]*(?:[Cc][0-9]+)?)?$`)

func parseChatFileFragment(frag string, escaped bool) (line int, anchor string, ok bool) {
	if frag == "" || strings.ContainsAny(frag, "\x00\r\n\t") {
		return 0, "", false
	}
	if m := chatFileAnchor.FindStringSubmatch(frag); m != nil {
		line, _ = strconv.Atoi(m[1])
		return line, "", true
	}
	if escaped {
		unescaped, err := url.PathUnescape(frag)
		if err != nil || unescaped == "" || strings.ContainsAny(unescaped, "\x00\r\n\t") {
			return 0, "", false
		}
		frag = unescaped
	}
	return 0, "#" + frag, true
}

// Destinations come from mygo's Markdown parser; spaces remain literal. URI
// schemes (other than local file://), hosts, and queries are not filesystem
// references.
func chatFileDestination(dest string) (chatFileRef, bool) {
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = dest[1 : len(dest)-1]
	}
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") || strings.ContainsAny(dest, "\x00\r\n\t") {
		return chatFileRef{}, false
	}
	line := 0
	anchor := ""
	if len(dest) >= len("file://") && strings.EqualFold(dest[:len("file://")], "file://") {
		rawPath, frag, ok := parseFileURL(dest)
		if !ok {
			return chatFileRef{}, false
		}
		if frag != "" {
			line, anchor, ok = parseChatFileFragment(frag, false)
			if !ok {
				return chatFileRef{}, false
			}
		}
		if m := chatFileLine.FindStringSubmatch(rawPath); m != nil {
			if line == 0 {
				line, _ = strconv.Atoi(m[2])
			}
			rawPath = m[1]
		}
		dir := strings.HasSuffix(rawPath, "/")
		clean := filepath.Clean(rawPath)
		if !chatFilePath(clean) {
			return chatFileRef{}, false
		}
		if dir {
			line, anchor = 0, ""
		}
		return chatFileRef{Path: clean, Dir: dir, Line: line, Anchor: anchor}, true
	}
	if i := strings.LastIndexByte(dest, '#'); i >= 0 {
		var ok bool
		line, anchor, ok = parseChatFileFragment(dest[i+1:], true)
		if !ok {
			return chatFileRef{}, false
		}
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
		line, anchor = 0, ""
	}
	return chatFileRef{Path: clean, Dir: dir, Line: line, Anchor: anchor}, true
}

func chatFilePath(path string) bool {
	return core.ChatFilePathValid(path)
}

// chatInlineCodeExts are the extensions an extensionless-directory context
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
			if resolvedChatFile(root, dst[i].Path) == resolvedChatFile(root, ref.Path) {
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
		old.Dir = old.Dir || ref.Dir
		if old.Line == 0 {
			old.Line = ref.Line
		}
		if !ref.Tool {
			continue
		}
		if !old.Tool {
			*old = ref
			continue
		}
		old.Counted = old.Counted && ref.Counted
		old.Added += ref.Added
		old.Deleted += ref.Deleted
		old.Ops = append(old.Ops, ref.Ops...)
		if old.Truncated || len(old.Patch)+len(ref.Patch) > chatFileTextLimit {
			// Once the combined patch is over the limit it cannot come
			// back under it by adding more; keep the fact so the row can
			// explain the missing diff.
			old.Patch, old.Counted, old.Truncated = "", false, true
		} else {
			old.Patch += ref.Patch
		}
	}
	return dst
}

func completedChatFiles(item ChatItem) []chatFileRef {
	refs := append([]chatFileRef(nil), item.Files...)
	if !item.ToolDone || !item.ToolOK {
		for i := range refs {
			refs[i].Counted, refs[i].Patch, refs[i].Tool, refs[i].Truncated = false, "", false, false
			refs[i].Ops = nil
		}
	}
	return refs
}

func (a *App) chatFileBindingValid(b *chatFileBinding) bool {
	if b == nil {
		return true
	}
	chat := a.active()
	if chat == nil || chat.meta.ID != b.origin.ChatID || a.chatFileEpoch != b.epoch || chat.meta.ProjectID != b.projectID {
		return false
	}
	p, _ := a.projectByID(b.projectID)
	return sameProjectFields(p, b.project)
}

func (a *App) expandLocalHome(path string) (string, bool) {
	if !strings.HasPrefix(path, "~/") {
		return path, true
	}
	home := a.homeDir
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", false
		}
	}
	if home == "" {
		return "", false
	}
	return filepath.Join(home, filepath.FromSlash(path[2:])), true
}

func (a *App) openChatFile(origin chatFileOrigin, ref chatFileRef, diff *chatFileDiffRequest) {
	if origin.ChatID != a.activeChatID {
		return
	}
	if origin.Err != "" {
		a.notify(origin.Err, true)
		return
	}
	if isRemoteFilesTarget(origin.Target) {
		a.openRemoteChatFile(origin, ref, diff)
		return
	}
	if !chatFilePath(ref.Path) {
		return
	}
	refPath := ref.Path
	if strings.HasPrefix(refPath, "~/") {
		if origin.Target.On != "" {
			a.notify("无法在远程机器解析 ~ 路径", true)
			return
		}
		expanded, ok := a.expandLocalHome(refPath)
		if !ok {
			a.notify("无法解析用户主目录", true)
			return
		}
		refPath = expanded
	}
	if !filepath.IsAbs(origin.Target.Root) {
		return
	}
	path := resolvedChatFile(origin.Target.Root, refPath)
	target := origin.Target
	// An explicit absolute reference may live outside the project. Give the
	// existing Files helper that file's parent as its browsing boundary.
	if !filesInside(target.Root, path) {
		target.Root = filepath.Dir(path)
	}
	chat := a.active()
	p, _ := a.projectByID(chat.meta.ProjectID)
	binding := &chatFileBinding{origin: origin, epoch: a.chatFileEpoch, project: p, projectID: chat.meta.ProjectID, target: target}
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.mobileRevealFilesPanel()
	w := &a.files.workspace
	// A trailing slash is an explicit directory request. Stat it on the
	// target machine first, so a regular file named "main.go/" is reported
	// instead of being listed as a one-entry directory. A directory without
	// the slash is detected by the read and switched to a listing there.
	if diff == nil && (ref.Dir || strings.HasSuffix(ref.Path, "/")) {
		a.beginFilesNavigation(filesRequest{target: target, file: path, dirHint: true, link: binding})
		return
	}
	if diff == nil && w.document.target == target && w.document.path == path {
		w.jumpPath, w.next = path, nil
		if ref.Line > 0 {
			w.jumpLine = ref.Line
			w.markdownSource = true
			w.markdownAnchor = ""
		} else if ref.Anchor != "" {
			w.jumpLine = 0
			w.markdownSource = false
			w.markdownAnchor = ref.Anchor
			w.markdownAnchorVersion++
		} else {
			w.jumpLine = 0
			w.markdownSource = false
		}
		a.files.req.link = binding
		return
	}
	req := filesRequest{target: target, file: path, line: ref.Line, anchor: ref.Anchor, link: binding, diff: diff}
	// Remember the reference as written when it is relative and stays inside
	// the chat's project root. Only that kind may be resolved by a bounded
	// suffix search when the joined path is missing; an absolute path or one
	// that leaves the root is never searched.
	if !filepath.IsAbs(refPath) && filesInside(origin.Target.Root, path) && (diff == nil || diff.workspace) {
		req.linkRef = filepath.ToSlash(refPath)
	}
	a.beginFilesNavigation(req)
}

// showRemoteChatLinkHostOffline is the in-place refusal for a chat file or
// image link whose host link is not online. The link was headed for the
// Files panel (a file opens there; the image preview has no error field
// and renders no text without a picture), so the panel opens there and
// its existing error state carries the offline reason and the usual
// retry, instead of a global notice. Nothing is queued: the request
// carries only the target, so a returning link never replays the click
// and the panel's own reconnect reload takes over from here.
func (a *App) showRemoteChatLinkHostOffline(target filesTarget) {
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.mobileRevealFilesPanel()
	a.files.req = filesRequest{target: target}
	a.files.loading = false
	// The error below is not live panel data. Marking the panel unloaded
	// also stops the offline panel sync from dropping it as a stale
	// listing on the next frame.
	a.files.remote.loaded = false
	a.files.data = filesData{err: i18n.T("Host offline", "host 离线")}
	a.publishUI()
}

func (a *App) openRemoteChatFile(origin chatFileOrigin, ref chatFileRef, diff *chatFileDiffRequest) {
	chat := a.active()
	if chat == nil || chat.meta.ID != origin.ChatID {
		return
	}
	if !chatFilePath(ref.Path) {
		return
	}
	p, ok := a.projectByID(origin.ProjectID)
	if !ok {
		a.notify("会话项目尚未加载，无法确定文件所在机器", true)
		return
	}
	rel, ok := remoteChatFileRel(p.Path, ref.Path)
	if !ok {
		a.notify("文件在项目外，无法在 host 上打开", true)
		return
	}
	panelTarget, ok := a.remoteFilesPanelTarget()
	if !ok || panelTarget.link.State() != remoteChatOnline ||
		remoteFilesTarget(panelTarget) != origin.Target {
		a.showRemoteChatLinkHostOffline(origin.Target)
		return
	}
	target := origin.Target
	panelPath := filepath.Join(target.Root, filepath.FromSlash(rel))
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.mobileRevealFilesPanel()
	if diff != nil {
		a.beginRemoteChatFileDiff(panelTarget, target, panelPath, ref.Line, p.Path, rel, diff)
		return
	}
	w := &a.files.workspace
	if ref.Dir || strings.HasSuffix(ref.Path, "/") {
		a.beginFilesRequest(target, panelPath, "")
		return
	}
	if w.document.target == target && w.document.path == panelPath {
		w.jumpPath, w.next = panelPath, nil
		if ref.Line > 0 {
			w.jumpLine = ref.Line
			w.markdownSource = true
			w.markdownAnchor = ""
		} else if ref.Anchor != "" {
			w.jumpLine = 0
			w.markdownSource = false
			w.markdownAnchor = ref.Anchor
			w.markdownAnchorVersion++
		} else {
			w.jumpLine = 0
			w.markdownSource = false
		}
		return
	}
	req := filesRequest{target: target, file: panelPath, line: ref.Line, anchor: ref.Anchor}
	if target == a.files.req.target && a.chatFileBindingValid(a.files.req.link) {
		req.link = a.files.req.link
	}
	req.git = a.filesGitBinding(target)
	a.beginFilesNavigation(req)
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
