package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

const (
	// projectMemoryPanelTimeout bounds one background panel read: the path
	// lookup, the listing and the default document. Each machine.exec is
	// also capped at projectMemoryTimeout.
	projectMemoryPanelTimeout = 3*projectMemoryTimeout + time.Second
	// projectMemoryPanelMaxFileBytes is how much of one memory file the
	// panel shows. The read script cuts at the same number; the Go side
	// re-checks so a misbehaving remote head cannot grow the view without
	// bound.
	projectMemoryPanelMaxFileBytes = 64 * 1024
	// The read script's own answers beyond success. A missing directory is
	// an empty state, not a failure; the rest name a failed read.
	projectMemoryMissingExit = 3
	projectMemoryDeniedExit  = 4
	projectMemoryNameExit    = 5
	projectMemoryFileExit    = 6
)

// projectMemoryListScript lists the memory directory named by
// JIJM_PROJECT_MEMORY_DIR as "name<TAB>size" lines. The directory arrives
// through ExecSpec.Env and is never interpolated into this line. MEMORY.md
// is the index and comes first; the other *.md files follow in byte order
// because $LC_ALL=C disables locale collation. Exit 3 means the directory
// does not exist, exit 4 that it cannot be entered.
const projectMemoryListScript = `dir=${JIJM_PROJECT_MEMORY_DIR:-}
[ -d "$dir" ] || exit 3
cd "$dir" 2>/dev/null || exit 4
LC_ALL=C
export LC_ALL
if [ -f MEMORY.md ]; then
  printf 'MEMORY.md\t%s\n' "$(wc -c < MEMORY.md | tr -d '[:space:]')"
fi
for f in *.md; do
  [ "$f" = MEMORY.md ] && continue
  [ -f "$f" ] || continue
  printf '%s\t%s\n' "$f" "$(wc -c < "$f" | tr -d '[:space:]')"
done
`

// projectMemoryReadScript reads one member of that directory. The file
// name arrives through ExecSpec.Env, never in this line. The case rejects
// a separator or a leading dash so a listing cannot steer the read out of
// memoryDir or turn the name into an option; the Go side rejects the same
// names before they reach a machine. The first stdout line carries the
// real size, then at most 64 KiB of bytes follow. Exit 5 is a refused
// name, exit 6 a missing file.
const projectMemoryReadScript = `dir=${JIJM_PROJECT_MEMORY_DIR:-}
file=${JIJM_PROJECT_MEMORY_FILE:-}
case "$file" in
  ''|.|..|*/*|*\\*|-*) exit 5 ;;
esac
[ -d "$dir" ] || exit 3
cd "$dir" 2>/dev/null || exit 4
[ -f "$file" ] || exit 6
size=$(wc -c < "$file" | tr -d '[:space:]')
printf 'JIJM_SIZE=%s\n' "$size"
head -c 65536 < "$file"
`

// projectMemoryRPC is the part of *hc.Client the panel uses. It is an
// interface only so tests can answer without a connection. Every read runs
// on the project's own machine, even for a local project, so the panel
// never touches a remote path here.
type projectMemoryRPC interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

// projectMemoryTarget names the project a load follows. key is the project
// id, so two projects at the same path still reload after a switch.
type projectMemoryTarget struct {
	key  string
	on   string
	path string
}

// projectMemoryEntry is one *.md file in the listing.
type projectMemoryEntry struct {
	name string
	size int64
}

// projectMemoryData is one listing or document. err keeps the failure text
// so the panel can offer a retry next to what it still knows.
type projectMemoryData struct {
	dir       string
	entries   []projectMemoryEntry
	empty     bool
	file      string
	text      string
	size      int64
	truncated bool
	err       string
}

// projectMemoryRequest is one in-flight or pending read. full rebuilds the
// listing and reads the default document; otherwise the request reads file
// from dir, which the last listing named.
type projectMemoryRequest struct {
	seq    int
	target projectMemoryTarget
	full   bool
	dir    string
	file   string
}

// projectMemoryPanelState is the Memory tab's plain data. It lives on the
// UI thread; a background read hands its result back through submit. Only
// one request is in flight at a time.
type projectMemoryPanelState struct {
	target   projectMemoryTarget
	loaded   bool
	loading  bool
	busy     bool
	pending  *projectMemoryRequest
	seq      int
	req      projectMemoryRequest
	data     projectMemoryData
	selected string
	// showList is the narrow view's page: true shows the list after Back,
	// false the chosen document. The wide view shows both and ignores it.
	showList bool
	// rpc is a test seam. Production leaves it nil and uses a.hc.
	rpc projectMemoryRPC
}

// projectMemoryTarget resolves the selected project into the machine and
// path every read runs under. A project without a path has no memory to
// show.
func (a *App) projectMemoryTarget() (projectMemoryTarget, bool) {
	p, ok := a.selectedProject()
	if !ok {
		return projectMemoryTarget{}, false
	}
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return projectMemoryTarget{}, false
	}
	return projectMemoryTarget{
		key:  "project:" + p.ID,
		on:   strings.TrimSpace(p.Machine),
		path: filepath.Clean(path),
	}, true
}

// projectMemoryHost names the machine for display: "local" is this Mac.
func projectMemoryHost(target projectMemoryTarget) string {
	if target.on == "" {
		return "local"
	}
	return target.on
}

func (a *App) projectMemoryClient() projectMemoryRPC {
	if a.projectMemory.rpc != nil {
		return a.projectMemory.rpc
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

// syncProjectMemoryPanel reloads when the selected project's target
// changes. An unchanged target keeps its loaded or in-flight read.
func (a *App) syncProjectMemoryPanel() {
	a.ensureProjectMemoryLoaded()
}

func (a *App) ensureProjectMemoryLoaded() {
	if !a.git.open {
		return
	}
	target, ok := a.projectMemoryTarget()
	if !ok {
		a.resetProjectMemory()
		return
	}
	m := &a.projectMemory
	if m.target == target && (m.loaded || m.loading) {
		return
	}
	a.loadProjectMemory(target)
}

// loadProjectMemory starts a full read for target. Another project's data
// and choice are not this project's: they are cleared before the read so a
// slow reply cannot leave one project's memory under another's name.
func (a *App) loadProjectMemory(target projectMemoryTarget) {
	m := &a.projectMemory
	if m.target != target {
		m.data = projectMemoryData{}
		m.selected = ""
		m.showList = false
	}
	m.target = target
	a.beginProjectMemoryRequest(projectMemoryRequest{target: target, full: true})
}

// refreshProjectMemory reruns the open page's read. The same target keeps
// its listing and document visible while the new reply is in flight.
func (a *App) refreshProjectMemory() {
	target, ok := a.projectMemoryTarget()
	if !ok {
		a.resetProjectMemory()
		return
	}
	a.loadProjectMemory(target)
}

// beginProjectMemoryRequest invalidates older results and either starts
// the read or queues it behind the one in flight.
func (a *App) beginProjectMemoryRequest(req projectMemoryRequest) {
	m := &a.projectMemory
	m.seq++
	req.seq = m.seq
	m.req = req
	m.loading = true
	if m.busy {
		next := req
		m.pending = &next
		return
	}
	a.startProjectMemoryLoad()
}

// startProjectMemoryLoad runs one lookup, listing or document read. It
// never holds a ui.Element; the result comes back as plain data.
func (a *App) startProjectMemoryLoad() {
	m := &a.projectMemory
	if !a.git.open || m.busy {
		return
	}
	req := m.req
	client := a.projectMemoryClient()
	if client == nil {
		m.pending = nil
		m.loading = false
		a.applyProjectMemoryFailure(req, "hc 未连接")
		return
	}
	m.busy = true
	m.pending = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectMemoryPanelTimeout)
		defer cancel()
		data := fetchProjectMemory(ctx, client, req)
		a.submit(func() {
			m.busy = false
			a.applyProjectMemoryResult(req.seq, data)
			if next := m.pending; next != nil {
				m.pending = nil
				m.req = *next
				a.startProjectMemoryLoad()
			}
		})
	}()
}

// applyProjectMemoryFailure installs a failure that never reached a
// machine. A document read keeps the listing it came from.
func (a *App) applyProjectMemoryFailure(req projectMemoryRequest, reason string) {
	m := &a.projectMemory
	if req.full {
		m.data = projectMemoryData{err: reason}
		m.loaded = true
		return
	}
	m.data.dir, m.data.file = req.dir, req.file
	m.data.text, m.data.size, m.data.truncated = "", 0, false
	m.data.err = reason
}

// applyProjectMemoryResult installs a result only when it belongs to the
// newest request, so a project switch or a second click ignores the old
// reply.
func (a *App) applyProjectMemoryResult(seq int, data projectMemoryData) {
	m := &a.projectMemory
	if seq != m.seq {
		return
	}
	m.loading = false
	if m.req.full {
		m.data = data
		m.loaded = true
		switch {
		case data.err != "":
		case data.empty || len(data.entries) == 0:
			m.data.empty = true
			m.selected = ""
			m.showList = true
		default:
			m.selected = data.file
			m.showList = false
		}
		return
	}
	// A document read updates the body only: the listing still stands, so
	// a failed file can be retried or another chosen.
	m.data.dir = m.req.dir
	m.data.file = data.file
	m.data.text = data.text
	m.data.size = data.size
	m.data.truncated = data.truncated
	m.data.err = data.err
	m.loaded = true
}

// resetProjectMemory drops the projection and invalidates an in-flight
// read. seq stays monotonic so an old reply can never match a new request
// whose counter restarted at the same value.
func (a *App) resetProjectMemory() {
	m := &a.projectMemory
	if m.target.key == "" && !m.loading && !m.busy {
		return
	}
	seq, rpc := m.seq, m.rpc
	*m = projectMemoryPanelState{seq: seq, rpc: rpc}
}

// openProjectMemoryFile reads one file already listed. A refused name is
// dropped here before it reaches a machine; the script checks it again.
func (a *App) openProjectMemoryFile(name string) {
	m := &a.projectMemory
	if !validProjectMemoryFileName(name) {
		m.data.err = "文件名无效：" + name
		return
	}
	if m.data.dir == "" {
		return
	}
	if m.selected == name && m.data.file == name && m.data.err == "" {
		m.showList = false
		return
	}
	m.selected = name
	m.showList = false
	m.data.file = name
	m.data.text = ""
	m.data.size = 0
	m.data.truncated = false
	m.data.err = ""
	a.beginProjectMemoryRequest(projectMemoryRequest{
		target: m.target,
		dir:    m.data.dir,
		file:   name,
	})
}

// retryProjectMemory repeats what failed: the listing when no directory is
// known, otherwise the chosen document.
func (a *App) retryProjectMemory() {
	m := &a.projectMemory
	if m.data.dir != "" && m.data.file != "" {
		a.openProjectMemoryFile(m.data.file)
		return
	}
	a.refreshProjectMemory()
}

// validProjectMemoryFileName accepts one file directly inside memoryDir.
// Separators, control bytes and the dot entries would either leave the
// directory or break the tab/newline listing protocol.
func validProjectMemoryFileName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00\n\r\t")
}

// fetchProjectMemory reads one listing or one document on the target
// machine. It is pure data: no App and no ui.Element cross the goroutine.
func fetchProjectMemory(ctx context.Context, client projectMemoryRPC, req projectMemoryRequest) projectMemoryData {
	if req.full {
		return fetchProjectMemoryListing(ctx, client, req)
	}
	return fetchProjectMemoryFile(ctx, client, req.target, req.dir, req.file)
}

func fetchProjectMemoryListing(ctx context.Context, client projectMemoryRPC, req projectMemoryRequest) projectMemoryData {
	configDir, physical, err := resolveRemoteProjectMemoryPaths(ctx, client, req.target.on, req.target.path)
	if err != nil {
		return projectMemoryData{err: "定位记忆目录失败：" + err.Error()}
	}
	dir := filepath.Join(configDir, "projects", encodeProjectDir(physical), "memory")
	data := projectMemoryData{dir: dir}
	entries, empty, failure := listProjectMemoryFiles(ctx, client, req.target, dir)
	if failure != "" {
		data.err = failure
		return data
	}
	data.entries = entries
	if empty || len(entries) == 0 {
		data.empty = true
		return data
	}
	name := projectMemoryDefaultFile(entries)
	data.file = name
	content := fetchProjectMemoryFile(ctx, client, req.target, dir, name)
	data.text, data.size = content.text, content.size
	data.truncated, data.err = content.truncated, content.err
	return data
}

func listProjectMemoryFiles(ctx context.Context, client projectMemoryRPC, target projectMemoryTarget, dir string) ([]projectMemoryEntry, bool, string) {
	result, err := client.Exec(ctx, hc.ExecSpec{
		On:      target.on,
		Cwd:     target.path,
		Env:     map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir},
		Line:    projectMemoryListScript,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		return nil, false, "无法列出记忆文件：" + err.Error()
	}
	switch {
	case result.TimedOut:
		return nil, false, fmt.Sprintf("列出记忆文件超时（%s）", projectMemoryTimeout)
	case result.Code == nil:
		return nil, false, "无法列出记忆文件：命令未返回退出码"
	case *result.Code == 0:
		entries := parseProjectMemoryEntries(result.Stdout)
		return entries, len(entries) == 0, ""
	case *result.Code == projectMemoryMissingExit:
		return nil, true, ""
	case *result.Code == projectMemoryDeniedExit:
		return nil, false, "无法进入记忆目录"
	default:
		return nil, false, "无法列出记忆文件：" + projectMemoryExitReason(result)
	}
}

// fetchProjectMemoryFile reads one document at most
// projectMemoryPanelMaxFileBytes long and annotates a cut in the text
// itself, so the person sees why it ends early.
func fetchProjectMemoryFile(ctx context.Context, client projectMemoryRPC, target projectMemoryTarget, dir, name string) projectMemoryData {
	data := projectMemoryData{dir: dir, file: name}
	if !validProjectMemoryFileName(name) {
		data.err = "文件名无效：" + name
		return data
	}
	result, err := client.Exec(ctx, hc.ExecSpec{
		On:      target.on,
		Cwd:     target.path,
		Env:     map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir, "JIJM_PROJECT_MEMORY_FILE": name},
		Line:    projectMemoryReadScript,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		data.err = "无法读取记忆文件：" + err.Error()
		return data
	}
	switch {
	case result.TimedOut:
		data.err = fmt.Sprintf("读取记忆文件超时（%s）", projectMemoryTimeout)
		return data
	case result.Code == nil:
		data.err = "无法读取记忆文件：命令未返回退出码"
		return data
	case *result.Code != 0:
		switch *result.Code {
		case projectMemoryMissingExit:
			data.err = "记忆目录不存在"
		case projectMemoryDeniedExit:
			data.err = "无法进入记忆目录"
		case projectMemoryNameExit:
			data.err = "文件名无效：" + name
		case projectMemoryFileExit:
			data.err = "记忆文件不存在：" + name
		default:
			data.err = "无法读取记忆文件：" + projectMemoryExitReason(result)
		}
		return data
	}
	data.size, data.text = parseProjectMemoryDocument(result.Stdout)
	if data.size < int64(len(data.text)) {
		data.size = int64(len(data.text))
	}
	truncated := result.Truncated || data.size > projectMemoryPanelMaxFileBytes ||
		len(data.text) > projectMemoryPanelMaxFileBytes
	if len(data.text) > projectMemoryPanelMaxFileBytes {
		data.text = data.text[:projectMemoryPanelMaxFileBytes]
		// Do not cut a UTF-8 rune in half at the boundary.
		for len(data.text) > 0 {
			r, size := utf8.DecodeLastRuneInString(data.text)
			if r != utf8.RuneError || size > 1 {
				break
			}
			data.text = data.text[:len(data.text)-1]
		}
	}
	if truncated {
		data.truncated = true
		data.text = strings.TrimRight(data.text, "\n") + fmt.Sprintf(
			"\n\n[已截断：文件共 %s，仅显示前 %d KiB]",
			formatBytes(int(data.size)), projectMemoryPanelMaxFileBytes/1024)
	}
	return data
}

// projectMemoryExitReason keeps the remote's own words when it wrote any;
// otherwise the exit code is all there is to report.
func projectMemoryExitReason(result hc.ExecResult) string {
	if msg := strings.TrimSpace(result.Stderr); msg != "" && result.Code != nil {
		return fmt.Sprintf("退出码 %d：%s", *result.Code, msg)
	}
	if result.Code != nil {
		return fmt.Sprintf("退出码 %d", *result.Code)
	}
	return "未知错误"
}

// parseProjectMemoryEntries reads the listing's "name<TAB>size" lines.
// The panel enforces MEMORY.md first and byte order itself rather than
// trusting the remote shell, so the order is the same everywhere.
func parseProjectMemoryEntries(stdout string) []projectMemoryEntry {
	seen := make(map[string]bool)
	entries := make([]projectMemoryEntry, 0, 8)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		name, rawSize, ok := strings.Cut(line, "\t")
		if !ok || !validProjectMemoryFileName(name) || seen[name] {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(rawSize), 10, 64)
		if err != nil || size < 0 {
			continue
		}
		seen[name] = true
		entries = append(entries, projectMemoryEntry{name: name, size: size})
	}
	sort.Slice(entries, func(i, j int) bool {
		iIndex := entries[i].name == "MEMORY.md"
		jIndex := entries[j].name == "MEMORY.md"
		if iIndex != jIndex {
			return iIndex
		}
		return entries[i].name < entries[j].name
	})
	return entries
}

// projectMemoryDefaultFile is the page the panel opens on: the index when
// it exists, otherwise the first listing row.
func projectMemoryDefaultFile(entries []projectMemoryEntry) string {
	for _, entry := range entries {
		if entry.name == "MEMORY.md" {
			return entry.name
		}
	}
	if len(entries) > 0 {
		return entries[0].name
	}
	return ""
}

// parseProjectMemoryDocument splits the read script's size header from the
// bytes. A reply without the header is still shown: the header is an
// optimization for the truncation note, not the only source of content.
func parseProjectMemoryDocument(stdout string) (int64, string) {
	header, rest, ok := strings.Cut(stdout, "\n")
	if !ok || !strings.HasPrefix(header, "JIJM_SIZE=") {
		return int64(len(stdout)), stdout
	}
	size, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(header, "JIJM_SIZE=")), 10, 64)
	if err != nil || size < 0 {
		return int64(len(rest)), rest
	}
	return size, rest
}

func projectMemoryTruncationTip() string {
	return fmt.Sprintf("只读预览：超过 %d KiB", projectMemoryPanelMaxFileBytes/1024)
}

// projectMemoryPanelView is the inspector's read-only Project memory tab.
// Wide shows the file list beside the document; narrow drills from the
// list into one document with a Back control.
func (a *App) projectMemoryPanelView(c *ui.Context) {
	a.syncProjectMemoryPanel()
	m := &a.projectMemory
	target, hasProject := a.projectMemoryTarget()
	a.projectMemoryHeader(c, target, hasProject)
	hairline(c, c.Theme().Border, false)
	switch {
	case !hasProject:
		projectMemoryNotice(c, iconMemory, "选择一个项目", "项目记忆跟随当前选中的项目")
		return
	case m.data.err != "" && len(m.data.entries) == 0 && !m.loading:
		a.projectMemoryError(c)
		return
	case m.data.empty:
		projectMemoryNotice(c, iconMemory, "这个项目还没有记忆", "MEMORY.md 和 *.md 文件会显示在这里")
		return
	case m.loading && len(m.data.entries) == 0 && m.data.file == "":
		t := c.Theme()
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			a.spinner(c, "project memory loading", t.TextMuted)
			ui.Text(c, "正在读取项目记忆…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	if a.inspectorWide(c) {
		a.projectMemoryWideView(c)
		return
	}
	a.projectMemoryNarrowView(c)
}

// projectMemoryHeader names the page and carries the file total beside the
// refresh, the design's one 42 DIP row. The machine and directory the read
// follows ride the title's tooltip instead of a second row.
func (a *App) projectMemoryHeader(c *ui.Context, target projectMemoryTarget, hasProject bool) {
	m := &a.projectMemory
	t := c.Theme()
	where := "选择一个项目"
	if hasProject {
		dir := m.data.dir
		if dir == "" {
			dir = target.path
		}
		where = projectMemoryHost(target) + ":" + dir
	}
	ui.Row(c).Label("project memory header").Description(where).Gap(7).Height(inspectorHeaderHeight).Padding(0, 16).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Text(c, "项目记忆").FontSize(textSize(textInterface, 0)).FontWeight(600).
			SingleLine().Shrink(0).Tooltip(where)
		ui.Text(c, "· memory").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().Shrink(0).Tooltip(where)
		ui.Spacer(c)
		if hasProject && len(m.data.entries) > 0 {
			ui.Text(c, strconv.Itoa(len(m.data.entries))+" 文件").Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
		}
		if m.loading {
			a.spinner(c, "project memory", t.TextMuted)
		}
		if m.data.truncated {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
				Tooltip(projectMemoryTruncationTip())
		}
		reason := ""
		switch {
		case !hasProject:
			reason = "选择一个项目"
		case m.loading:
			reason = "正在加载"
		}
		filesIconButtonReason(c, iconRefresh, "refresh project memory", "刷新", reason,
			!hasProject || m.loading, a.refreshProjectMemory)
	})
}

func (a *App) projectMemoryError(c *ui.Context) {
	t := c.Theme()
	text := a.projectMemory.data.err
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Grow(1).MinWidth(0).Tooltip(text)
		iconButton(c, iconRefresh, "retry project memory", "重试", false, a.retryProjectMemory)
	})
}

func projectMemoryNotice(c *ui.Context, ic *ui.SVG, title, detail string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, ic).FontSize(26).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text)
		ui.Text(c, detail).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func (a *App) projectMemoryWideView(c *ui.Context) {
	t := c.Theme()
	width := a.inspectorWidth(c)
	// The design keeps the file index a fixed 190 of the 516 DIP panel.
	list := min(float32(190), width*.38)
	ui.Row(c).Gap(0).Grow(1).MinHeight(0).Children(func() {
		ui.Scroll(c).Width(list).AlignSelf(ui.Stretch).Children(func() { a.projectMemoryList(c) })
		hairline(c, t.Border, true)
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).AlignSelf(ui.Stretch).
			Children(func() { a.projectMemoryDocument(c) })
	})
}

func (a *App) projectMemoryNarrowView(c *ui.Context) {
	m := &a.projectMemory
	if m.showList || len(m.data.entries) == 0 {
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().
			Children(func() { a.projectMemoryList(c) })
		return
	}
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(2, 8).Children(func() {
		ui.Row(c).Padding(0, 0, 2, 0).Shrink(0).Children(func() {
			iconButton(c, iconArrowLeft, "memory back", "返回列表", false, func() {
				m.showList = true
			})
		})
		a.projectMemoryDocument(c)
	})
}

func projectMemoryEmptyLine(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Padding(3, 8)
}

// projectMemoryList draws the pages of the index directory: name and size,
// the index first. A row chooses the document.
func (a *App) projectMemoryList(c *ui.Context) {
	m := &a.projectMemory
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(2).Padding(10, 10).Children(func() {
		if len(m.data.entries) == 0 {
			projectMemoryEmptyLine(c, "还没有记忆文件")
		}
		for _, entry := range m.data.entries {
			name := entry.name
			selected := m.selected == name
			height := float32(24)
			if selected {
				height = 26
			}
			row := ui.ButtonBase(c).FillWidth().Height(height).Padding(0, 8).Radius(4).
				Label("memory file " + name).Tooltip(name)
			if selected {
				row.Background(t.SurfaceHover)
			} else if row.Hovered() {
				row.Background(t.Surface)
			}
			row.Children(func() {
				ui.Text(c, name).Font("monospace").FontSize(textSize(textCode, -2)).
					TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				if selected {
					ui.Text(c, formatBytes(int(entry.size))).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).Shrink(0)
				}
			})
			if row.Clicked() {
				a.openProjectMemoryFile(name)
			}
		}
	})
}

// projectMemoryDocument is the read-only body: the file's name and size,
// then its text as sent. No Markdown is rendered; line breaks and the
// truncation note stay visible.
func (a *App) projectMemoryDocument(c *ui.Context) {
	m := &a.projectMemory
	t := c.Theme()
	name := m.data.file
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("project memory document").
		Padding(14, 15, 0, 15).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, name).FontSize(textSize(textInterface, 0)).FontWeight(600).SingleLine().
				Grow(1).MinWidth(0).Tooltip(name)
			if m.loading {
				a.spinner(c, "project memory file", t.TextMuted)
			}
			if m.data.truncated {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip(projectMemoryTruncationTip())
			}
			if m.data.size > 0 {
				ui.Text(c, formatBytes(int(m.data.size))).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.TextMuted).Shrink(0)
			}
		})
		switch {
		case m.data.err != "":
			ui.Row(c).Gap(6).Padding(6, 2).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
				ui.Text(c, m.data.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
					Grow(1).MinWidth(0).Tooltip(m.data.err)
				iconButton(c, iconRefresh, "retry project memory file", "重试", false, a.retryProjectMemory)
			})
		case m.loading && m.data.text == "":
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				a.spinner(c, "project memory file", t.TextMuted)
				ui.Text(c, "正在读取文件…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		case m.data.text == "":
			ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
				ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted).Tooltip("空文件")
				ui.Text(c, "空文件").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		default:
			if cards, ok := projectMemoryCards(m.data.text); ok && !m.data.truncated {
				a.projectMemoryCards(c, cards)
				return
			}
			text := m.data.text
			ui.TextArea(c, &text).ReadOnly(true).Grow(1).FillWidth().MinHeight(0).
				Font("monospace").FontSize(textSize(textCode, 0)).Label("project memory text")
		}
	})
}

// projectMemoryCard is one index line read as a card: the memory's name and
// the one sentence that explains when it applies.
type projectMemoryCard struct {
	title string
	body  string
}

// projectMemoryCards reads MEMORY.md's index, where every entry is a linked
// name and an em dash before its description. A file that is anything else
// stays raw text, as do truncated reads (a half-read index would lie about
// what the memory holds).
func projectMemoryCards(text string) ([]projectMemoryCard, bool) {
	var cards []projectMemoryCard
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "- [") {
			return nil, false
		}
		close := strings.Index(line, "](")
		if close < 0 {
			return nil, false
		}
		title := line[3:close]
		rest := line[close:]
		end := strings.Index(rest, ")")
		if end < 0 {
			return nil, false
		}
		after := strings.TrimSpace(rest[end+1:])
		body := ""
		if after != "" {
			if !strings.HasPrefix(after, "—") && !strings.HasPrefix(after, "-") {
				return nil, false
			}
			body = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(after, "—"), "-"))
		}
		cards = append(cards, projectMemoryCard{title: title, body: body})
	}
	return cards, len(cards) > 0
}

// projectMemoryCards draws the index as the design's paper cards: a name, a
// sentence, and a hairline around each.
func (a *App) projectMemoryCards(c *ui.Context, cards []projectMemoryCard) {
	t := c.Theme()
	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Label("project memory cards").Children(func() {
		ui.Column(c).FillWidth().Gap(10).Padding(10, 0).Children(func() {
			for i, card := range cards {
				ui.Column(c).FillWidth().Padding(11).Gap(4).Radius(8).
					Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
					Label("memory card " + strconv.Itoa(i)).Children(func() {
					ui.Text(c, card.title).FontSize(textSize(textInterface, 0)).FontWeight(600).
						TextColor(t.Text).SingleLine()
					if card.body != "" {
						ui.Text(c, card.body).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					}
				})
			}
		})
	})
}
