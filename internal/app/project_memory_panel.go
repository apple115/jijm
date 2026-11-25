package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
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
