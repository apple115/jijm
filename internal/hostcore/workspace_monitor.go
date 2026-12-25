package hostcore

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

const (
	workspaceMonitorFileBytes   = 512 * 1024
	workspaceMonitorMaxFiles    = 5000
	workspaceMonitorMaxBytes    = 64 * 1024 * 1024
	workspaceMonitorDebounce    = 80 * time.Millisecond
	workspaceMonitorMaxDebounce = 400 * time.Millisecond
	workspaceMonitorPatchBytes  = 120 * 1024
	workspaceMonitorRescan      = 2 * time.Second
)

type workspaceFileVersion struct {
	ok     bool
	exists bool
	data   []byte
}

type workspaceChange struct {
	abs       string
	rel       string
	before    workspaceFileVersion
	after     workspaceFileVersion
	beforeRef string
	afterRef  string
}

type filesFieldPersist struct {
	running bool
	chatID  string
	itemID  string
	refs    []core.ChatFileRef
}

type workspaceMonitor struct {
	rt         *ChatRuntime
	root       string
	mu         sync.Mutex
	known      map[string]workspaceFileVersion
	knownBytes int
	seeded     bool

	complete      bool
	closed        bool
	stop          func()
	pending       map[string]bool
	deferredEmpty map[string]bool
	rescan        bool
	flushing      bool
	timer         *time.Timer
	debounceSince time.Time
}

type preparedMonitoredChange struct {
	root       string
	abs        string
	rel        string
	chatID     string
	itemID     string
	confidence string
	added      int
	deleted    int
	patch      string
	beforeRef  string
	afterRef   string
	beforeText string
	afterText  string
}

func (r *ChatRuntime) localTurnCwd(meta core.Chat) (string, bool) {
	if r == nil || core.ChatRoleOf(meta) == core.ChatRoleBot {
		return "", false
	}
	cwd := strings.TrimSpace(r.cfg.Cwd)
	if r.cfg.Docs != nil && strings.TrimSpace(meta.ProjectID) != "" {
		var project *core.Project
		for _, p := range r.cfg.Docs.ProjectList() {
			if p.ID == meta.ProjectID {
				cp := p
				project = &cp
				break
			}
		}

		if project != nil && runtimeProjectLocal(*project, r.cfg.Docs.DeviceID()) && strings.TrimSpace(project.Path) != "" {
			cwd = strings.TrimSpace(core.ChatWorkspaceCwd(project, meta))
		}
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", false
	}

	return filepath.Clean(cwd), true
}

func (r *ChatRuntime) workspaceMonitorAllowed(root string) bool {
	if r == nil || root == "" || !filepath.IsAbs(root) {
		return false
	}
	clean := workspaceCanonicalPath(root)
	if clean == "" || !filepath.IsAbs(clean) || filepath.Dir(clean) == clean {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if clean == workspaceCanonicalPath(home) {
			return false
		}
	}
	for _, blocked := range []string{
		"/Users", "/home", "/var", "/private/var", "/tmp", "/private/tmp",
		"/System", "/Library", "/Applications", "/opt", "/usr", "/etc",
	} {
		if clean == workspaceCanonicalPath(blocked) {
			return false
		}
	}
	rejectDataDir := func(dir string) bool {
		if dir == "" {
			return false
		}
		dataDir := workspaceCanonicalPath(dir)
		return filesInsideDir(clean, dataDir) || filesInsideDir(dataDir, clean)
	}
	if settings := r.settingsPath(); settings != "" && rejectDataDir(filepath.Dir(settings)) {
		return false
	}
	if r.cfg.Docs != nil && rejectDataDir(r.cfg.Docs.Dir()) {
		return false
	}
	return true
}

func (m *workspaceMonitor) setKnownLocked(rel string, v workspaceFileVersion) bool {
	if old, ok := m.known[rel]; ok {
		if !v.exists {
			m.knownBytes -= len(old.data)
			if m.complete {
				delete(m.known, rel)
			} else {
				m.known[rel] = workspaceFileVersion{ok: true}
			}
			return true
		}
		next := m.knownBytes - len(old.data) + len(v.data)
		if next > workspaceMonitorMaxBytes {
			delete(m.known, rel)
			m.knownBytes -= len(old.data)
			m.complete = false
			return false
		}
		m.known[rel] = v
		m.knownBytes = next
		return true
	}
	if !v.exists {
		return true
	}
	if len(m.known) >= workspaceMonitorMaxFiles || m.knownBytes+len(v.data) > workspaceMonitorMaxBytes {
		m.complete = false
		return false
	}
	m.known[rel] = v
	m.knownBytes += len(v.data)
	return true
}

func (r *ChatRuntime) ensureWorkspaceMonitorAsync(root string) {
	if r == nil || r.stopped.Load() || !r.workspaceMonitorAllowed(root) {
		return
	}
	canonical := workspaceCanonicalPath(root)
	r.monitorMu.Lock()
	exists := r.monitors != nil && r.monitors[canonical] != nil
	r.monitorMu.Unlock()
	if exists {
		return
	}
	go r.ensureWorkspaceMonitor(canonical)
}

func (r *ChatRuntime) ensureWorkspaceMonitor(root string) *workspaceMonitor {
	if r == nil || r.stopped.Load() || !r.workspaceMonitorAllowed(root) {
		return nil
	}
	root = workspaceCanonicalPath(root)
	r.monitorMu.Lock()
	if r.stopped.Load() {
		r.monitorMu.Unlock()
		return nil
	}
	if r.monitors == nil {
		r.monitors = make(map[string]*workspaceMonitor)
	}
	if existing := r.monitors[root]; existing != nil {
		r.monitorMu.Unlock()
		return existing
	}
	m := &workspaceMonitor{
		rt: r, root: root, known: make(map[string]workspaceFileVersion), pending: make(map[string]bool), deferredEmpty: make(map[string]bool),
	}

	if r.cfg.WatchPaths == nil {
		r.monitorMu.Unlock()
		return nil
	}
	stop, err := r.cfg.WatchPaths([]string{root}, m.onEvents)
	if err != nil {
		r.monitorMu.Unlock()
		return nil
	}
	m.stop = stop
	r.monitors[root] = m
	r.monitorMu.Unlock()

	r.seedWorkspace(m)
	m.mu.Lock()
	if !m.closed {
		m.seeded = true
		if len(m.pending) > 0 {
			m.scheduleLocked()
		}
	}
	m.mu.Unlock()
	return m
}

func (r *ChatRuntime) seedWorkspace(m *workspaceMonitor) {
	complete := true
	_ = workspaceWalk(m.root, func(rel string, full string) bool {
		m.mu.Lock()
		closed := m.closed
		fullCap := len(m.known) >= workspaceMonitorMaxFiles || m.knownBytes >= workspaceMonitorMaxBytes
		m.mu.Unlock()
		if closed {
			return false
		}
		if fullCap {
			complete = false
			return false
		}
		st := workspaceReadFile(full)
		if !st.ok {
			return true
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return false
		}
		ok := m.setKnownLocked(rel, st)
		m.mu.Unlock()
		if !ok {
			complete = false
			return false
		}
		return true
	})
	m.mu.Lock()
	m.complete = complete
	m.mu.Unlock()
}

func (r *ChatRuntime) stopWorkspaceMonitors() {
	if r == nil {
		return
	}
	r.monitorMu.Lock()
	monitors := make([]*workspaceMonitor, 0, len(r.monitors))
	for root, m := range r.monitors {
		monitors = append(monitors, m)
		delete(r.monitors, root)
	}
	r.monitorMu.Unlock()
	for _, m := range monitors {
		m.close()
	}
}

func (m *workspaceMonitor) close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	stop := m.stop
	m.stop = nil
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (m *workspaceMonitor) onEvents(names []string, rescan bool, err error) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || err != nil {
		return
	}
	for _, name := range names {
		if rel, ok := workspaceMonitorRel(m.root, name); ok {
			m.pending[rel] = true
		}
	}
	if rescan {
		m.rescan = true
	}
	if m.seeded && len(m.pending) > 0 {
		m.scheduleLocked()
	}
}

func (m *workspaceMonitor) scheduleLocked() {
	if m.closed || m.flushing {
		return
	}
	now := time.Now()
	if m.timer == nil {
		m.debounceSince = now
		m.timer = time.AfterFunc(workspaceMonitorDebounce, m.flush)
		return
	}
	if now.Sub(m.debounceSince) < workspaceMonitorMaxDebounce {
		m.timer.Reset(workspaceMonitorDebounce)
	}
}

func (m *workspaceMonitor) flush() {
	m.mu.Lock()
	if m.closed || !m.seeded || m.flushing || (len(m.pending) == 0 && !m.rescan) {
		m.mu.Unlock()
		return
	}
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.debounceSince = time.Time{}
	m.flushing = true
	paths := make([]string, 0, len(m.pending))
	for rel := range m.pending {
		paths = append(paths, rel)
	}
	clear(m.pending)
	rescan := m.rescan
	m.rescan = false
	m.mu.Unlock()

	set := make(map[string]bool, len(paths))
	for _, rel := range paths {
		set[rel] = true
	}
	if rescan {
		m.mu.Lock()
		complete := m.complete
		for rel := range m.known {
			set[rel] = true
		}
		m.mu.Unlock()
		if complete {
			truncated := false
			_ = workspaceWalk(m.root, func(rel string, _ string) bool {
				if len(set) >= workspaceMonitorMaxFiles {
					truncated = true
					return false
				}
				set[rel] = true
				return true
			})
			if truncated {
				m.mu.Lock()
				m.complete = false
				m.mu.Unlock()
			}
		}
	}

	ordered := make([]string, 0, len(set))
	for rel := range set {
		ordered = append(ordered, rel)
	}
	sort.Strings(ordered)

	defer func() {
		m.mu.Lock()
		m.flushing = false
		if !m.closed && (len(m.pending) > 0 || m.rescan) {
			m.scheduleLocked()
		}
		m.mu.Unlock()
	}()

	type diskRead struct {
		rel   string
		abs   string
		after workspaceFileVersion
	}
	reads := make([]diskRead, 0, len(ordered))
	for _, rel := range ordered {
		abs := filepath.Join(m.root, filepath.FromSlash(rel))
		after := workspaceReadFile(abs)
		if !after.ok {
			continue
		}
		reads = append(reads, diskRead{rel: rel, abs: abs, after: after})
	}

	var changes []workspaceChange
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	for _, rd := range reads {
		before, known := m.known[rd.rel]
		if !known {
			if !m.complete {
				delete(m.deferredEmpty, rd.rel)
				m.setKnownLocked(rd.rel, rd.after)
				continue
			}
			before = workspaceFileVersion{ok: true}
		}
		if before.ok && rd.after.ok && before.exists == rd.after.exists && bytes.Equal(before.data, rd.after.data) {
			delete(m.deferredEmpty, rd.rel)
			m.setKnownLocked(rd.rel, rd.after)
			continue
		}
		if before.ok && before.exists && len(before.data) > 0 && rd.after.ok && rd.after.exists && len(rd.after.data) == 0 && !m.deferredEmpty[rd.rel] {
			if m.deferredEmpty == nil {
				m.deferredEmpty = make(map[string]bool)
			}
			m.deferredEmpty[rd.rel] = true
			m.pending[rd.rel] = true
			continue
		}
		delete(m.deferredEmpty, rd.rel)
		m.setKnownLocked(rd.rel, rd.after)
		if !before.ok || !rd.after.ok {
			continue
		}
		changes = append(changes, workspaceChange{abs: rd.abs, rel: rd.rel, before: before, after: rd.after})
	}
	m.mu.Unlock()
	if len(changes) == 0 {
		return
	}
	now := time.Now()
	claims := m.rt.activeWorkspaceClaims(m.root, now)
	if len(claims) == 0 {
		return
	}
	prepared := m.rt.prepareMonitoredChanges(m.root, changes, claims, now)
	if len(prepared) > 0 {
		m.rt.post(func() { m.rt.applyPreparedMonitoredChanges(prepared) })
	}
}

func workspaceMonitorRel(root, name string) (string, bool) {
	root = filepath.Clean(root)
	name = filepath.Clean(name)
	rel, err := filepath.Rel(root, name)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if i < len(parts)-1 {
			if workspaceSkipDir(part) {
				return "", false
			}
		} else if part == "" || workspaceSkipFile(part) {
			return "", false
		}
	}
	return filepath.ToSlash(rel), true
}

func workspaceWalk(root string, fn func(rel, full string) bool) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if workspaceSkipDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if workspaceSkipFile(d.Name()) || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		if !fn(filepath.ToSlash(rel), path) {
			return fs.SkipAll
		}
		return nil
	})
}

func workspaceSkipDir(name string) bool {
	switch name {
	case ".git", ".cache", ".worktrees", ".artifacts", ".alma-snapshots", ".ryugi", ".artideck",
		"node_modules", "DerivedData", "target", "dist", ".next", ".venv", ".idea", ".vscode", "vendor", "build":
		return true
	}
	return strings.HasPrefix(name, "build-") || strings.HasPrefix(name, "build_")
}

func workspaceSkipFile(name string) bool {
	if name == ".DS_Store" {
		return true
	}
	return workspaceBackupTarget(name)
}

func workspaceReadFile(path string) workspaceFileVersion {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return workspaceFileVersion{ok: true}
		}
		return workspaceFileVersion{}
	}
	if !info.Mode().IsRegular() || info.Size() > workspaceMonitorFileBytes {
		return workspaceFileVersion{}
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		return workspaceFileVersion{}
	}
	return workspaceFileVersion{ok: true, exists: true, data: data}
}

type workspaceToolClaim struct {
	root     string
	chatID   string
	itemID   string
	kind     string
	fallback bool
	exact    map[string]bool
	globs    []string
	suffix   []string
	dirs     []string
	start    time.Time
	end      time.Time
	open     bool
}

func (c *workspaceToolClaim) valid(now time.Time) bool {
	if c == nil || now.Before(c.start.Add(-200*time.Millisecond)) {
		return false
	}
	if c.open {
		return true
	}
	return !c.end.IsZero() && now.Sub(c.end) <= workspaceMonitorRescan
}

func (c *workspaceToolClaim) matches(abs, rel string) bool {
	if c == nil {
		return false
	}
	if c.exact[workspaceCanonicalPath(abs)] {
		return true
	}
	for _, pattern := range c.globs {
		if ok, _ := path.Match(pattern, rel); ok {
			return true
		}
		if !strings.Contains(pattern, "/") {
			if ok, _ := path.Match(pattern, path.Base(rel)); ok {
				return true
			}
		}
	}
	for _, dir := range c.dirs {
		if dir == "" || dir == "." || rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	for _, suffix := range c.suffix {
		if suffix != "" && strings.HasSuffix(rel, suffix) {
			return true
		}
	}
	return false
}

func (r *ChatRuntime) noteWorkspaceToolStart(c *runtimeSession, ev model.TurnEvent) {
	if r == nil || c == nil || ev.ToolID == "" || ev.Subagent {
		return
	}
	cwd, ok := r.localTurnCwd(c.meta)
	if !ok {
		return
	}
	root := workspaceCanonicalPath(cwd)
	claim := workspaceClaimForTool(ev.ToolName, ev.Data, root)
	if claim == nil || (!claim.fallback && len(claim.exact) == 0 && len(claim.globs) == 0 && len(claim.suffix) == 0 && len(claim.dirs) == 0) {
		return
	}
	claim.root, claim.chatID, claim.itemID = root, c.meta.ID, workspaceToolItemID(c, ev.ToolID)
	claim.start, claim.open = time.Now(), true
	r.claimsMu.Lock()
	r.pruneWorkspaceClaimsLocked(claim.start)
	r.workspaceClaims = append(r.workspaceClaims, claim)
	r.claimsMu.Unlock()
}

func (r *ChatRuntime) noteWorkspaceToolEnd(c *runtimeSession, ev model.TurnEvent) {
	if r == nil || c == nil || ev.ToolID == "" || ev.Subagent {
		return
	}
	cwd, ok := r.localTurnCwd(c.meta)
	if !ok {
		return
	}
	root := workspaceCanonicalPath(cwd)
	itemID := workspaceToolItemID(c, ev.ToolID)
	now := time.Now()
	r.claimsMu.Lock()
	for i := len(r.workspaceClaims) - 1; i >= 0; i-- {
		claim := r.workspaceClaims[i]
		if claim.open && claim.root == root && claim.chatID == c.meta.ID && claim.itemID == itemID {
			claim.open = false
			claim.end = now
		}
	}
	r.claimsMu.Unlock()
}

func (r *ChatRuntime) pruneWorkspaceClaims(now time.Time) {
	r.claimsMu.Lock()
	r.pruneWorkspaceClaimsLocked(now)
	r.claimsMu.Unlock()
}

func (r *ChatRuntime) pruneWorkspaceClaimsLocked(now time.Time) {
	kept := r.workspaceClaims[:0]
	for _, claim := range r.workspaceClaims {
		if claim.valid(now) {
			kept = append(kept, claim)
		}
	}
	r.workspaceClaims = kept
}

func (r *ChatRuntime) activeWorkspaceClaims(root string, now time.Time) []*workspaceToolClaim {
	if r == nil {
		return nil
	}
	r.claimsMu.Lock()
	defer r.claimsMu.Unlock()
	r.pruneWorkspaceClaimsLocked(now)
	var out []*workspaceToolClaim
	for _, claim := range r.workspaceClaims {
		if claim.root == root && claim.valid(now) {
			cp := *claim
			out = append(out, &cp)
		}
	}
	return out
}

func workspaceClaimForTool(name string, input json.RawMessage, root string) *workspaceToolClaim {
	claim := &workspaceToolClaim{exact: make(map[string]bool), kind: "exact"}
	if kind := core.ClassifyFileTool(name); kind == "edit" || kind == "write" || kind == "patch" {
		for _, p := range workspaceStructuredPaths(name, input, root) {
			claim.exact[p] = true
		}
		return claim
	}
	if !core.IsShellTool(name) {
		return nil
	}
	command := workspaceToolCommand(input)
	cwd := workspaceToolCwd(input)
	scope := workspaceShellWriteScopeInCwd(command, root, cwd)
	for _, target := range scope.targets {
		claim.addTarget(target, root)
	}
	claim.fallback = true
	if len(claim.exact) == 0 && len(claim.globs) == 0 && len(claim.suffix) == 0 && len(claim.dirs) == 0 {
		if !scope.unknown {
			return nil
		}
		claim.kind = "inferred"
	} else {
		claim.kind = "scoped"
	}
	return claim
}

func (c *workspaceToolClaim) addTarget(target, root string) {
	target = strings.TrimSpace(strings.TrimPrefix(target, "./"))
	if target == "" {
		return
	}
	if workspaceBackupTarget(target) {
		return
	}
	if strings.HasSuffix(target, "/") {
		dir := strings.TrimSuffix(target, "/")
		dir = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(dir))), "./")
		if dir == "." || dir == "" {
			c.dirs = append(c.dirs, ".")
			return
		}
		if strings.HasPrefix(dir, "..") || filepath.IsAbs(dir) {
			return
		}
		c.dirs = append(c.dirs, dir)
		return
	}
	if target == "." {
		c.dirs = append(c.dirs, ".")
		return
	}
	if strings.ContainsAny(target, "*?[") {
		c.addToken(target, root)
		return
	}
	if strings.HasPrefix(target, "../") || target == ".." {
		return
	}
	abs := filepath.Join(root, filepath.FromSlash(target))
	abs = workspaceCanonicalPath(abs)
	if !filesInsideDir(root, abs) {
		return
	}
	c.exact[abs] = true
	clean := filepath.ToSlash(filepath.Clean(target))
	clean = strings.TrimPrefix(clean, "./")
	if clean != "" && clean != "." && !strings.HasPrefix(clean, "..") {
		c.suffix = append(c.suffix, "/"+clean)
	}
}

func workspaceBackupTarget(target string) bool {
	if strings.HasSuffix(target, "/") {
		target = strings.TrimSuffix(target, "/")
	}
	base := strings.ToLower(path.Base(filepath.ToSlash(target)))
	for _, suffix := range []string{".bak", ".orig", ".tmp", ".temp", ".swp", ".swo", "~"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func (c *workspaceToolClaim) addToken(token, root string) {
	token = strings.TrimSpace(strings.Trim(token, "\"'`"))
	if token == "" || strings.Contains(token, "://") || strings.HasPrefix(token, "-") {
		return
	}
	if strings.ContainsAny(token, "*?[") {
		rel := filepath.ToSlash(token)
		if filepath.IsAbs(token) {
			abs := workspaceCanonicalPath(token)
			rel, _ = filepath.Rel(root, abs)
			rel = filepath.ToSlash(rel)
		}
		rel = strings.TrimPrefix(rel, "./")
		if rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return
		}
		c.globs = append(c.globs, rel)
		return
	}
	abs := token
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, filepath.FromSlash(token))
	}
	abs = workspaceCanonicalPath(abs)
	if !filesInsideDir(root, abs) {
		return
	}
	c.exact[abs] = true
	if !filepath.IsAbs(token) {
		clean := filepath.ToSlash(filepath.Clean(token))
		clean = strings.TrimPrefix(clean, "./")
		if clean != "" && clean != "." && !strings.HasPrefix(clean, "..") {
			c.suffix = append(c.suffix, "/"+clean)
		}
	}
}

func workspaceToolCommand(input json.RawMessage) string {
	input = core.UnwrapToolInput(input)
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return ""
	}
	for key, value := range object {
		switch strings.ToLower(key) {
		case "command", "cmd", "commandline", "command_line":
			var text string
			if json.Unmarshal(value, &text) == nil {
				return text
			}
		}
	}
	return ""
}

func workspaceToolCwd(input json.RawMessage) string {
	input = core.UnwrapToolInput(input)
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return ""
	}
	for key, value := range object {
		switch strings.ToLower(key) {
		case "cwd", "workdir":
			var text string
			if json.Unmarshal(value, &text) == nil {
				return strings.TrimSpace(text)
			}
		}
	}
	return ""
}

func workspaceStructuredPaths(name string, input json.RawMessage, root string) []string {
	var out []string
	for _, raw := range core.StructuredToolPaths(name, input) {
		p := raw
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, filepath.FromSlash(p))
		}
		p = workspaceCanonicalPath(p)
		if filesInsideDir(root, p) {
			out = append(out, p)
		}
	}
	return out
}

func (r *ChatRuntime) queueFilesFieldPersist(chatID, itemID string, refs []core.ChatFileRef) {
	if r == nil || chatID == "" || itemID == "" || r.cfg.Docs == nil {
		return
	}
	key := chatID + "\x00" + itemID
	r.filesPersistMu.Lock()
	if r.filesPersist == nil {
		r.filesPersist = make(map[string]*filesFieldPersist)
	}
	st := r.filesPersist[key]
	if st == nil {
		st = &filesFieldPersist{}
		r.filesPersist[key] = st
	}
	st.chatID, st.itemID = chatID, itemID
	st.refs = append([]core.ChatFileRef(nil), refs...)
	if st.running {
		r.filesPersistMu.Unlock()
		return
	}
	st.running = true
	r.filesPersistMu.Unlock()
	go r.flushFilesFieldPersist(key, st)
}

func (r *ChatRuntime) flushFilesFieldPersist(key string, st *filesFieldPersist) {
	for {
		r.filesPersistMu.Lock()
		refs, chatID, itemID := st.refs, st.chatID, st.itemID
		st.refs = nil
		r.filesPersistMu.Unlock()
		if len(refs) > 0 {
			if err := r.cfg.Docs.SetChatItemFields(chatID, itemID, map[string]any{"files": core.ChatFilesFieldValue(refs)}); err != nil {
				r.notice("保存聊天记录失败："+err.Error(), true)
			}
		}
		r.filesPersistMu.Lock()
		if st.refs == nil {
			st.running = false
			delete(r.filesPersist, key)
			r.filesPersistMu.Unlock()
			return
		}
		r.filesPersistMu.Unlock()
	}
}

func (r *ChatRuntime) prepareMonitoredChanges(root string, changes []workspaceChange, claims []*workspaceToolClaim, now time.Time) []preparedMonitoredChange {
	if r == nil || len(changes) == 0 || len(claims) == 0 {
		return nil
	}
	root = workspaceCanonicalPath(root)
	type claimMatch struct {
		claim    *workspaceToolClaim
		inferred bool
	}
	var out []preparedMonitoredChange
	for _, ch := range changes {
		var matches []claimMatch
		for _, claim := range claims {
			if claim.root != root || !claim.valid(now) {
				continue
			}
			if claim.matches(ch.abs, ch.rel) {
				matches = append(matches, claimMatch{claim: claim})
			}
		}
		if len(matches) == 0 {
			for _, claim := range claims {
				if claim.root != root || !claim.fallback || !claim.valid(now) || otherClaimsActiveIn(claims, claim, root, now) {
					continue
				}
				matches = append(matches, claimMatch{claim: claim, inferred: true})
			}
		}
		if len(matches) == 0 {
			continue
		}
		chatID := matches[0].claim.chatID
		ambiguous := false
		for _, m := range matches[1:] {
			if m.claim.chatID != chatID {
				ambiguous = true
				break
			}
		}
		if ambiguous {
			continue
		}
		pickMatch := matches[0]
		for _, m := range matches[1:] {
			if m.claim.start.After(pickMatch.claim.start) {
				pickMatch = m
			}
		}
		pick := pickMatch.claim
		before, after := "", ""
		if ch.before.exists {
			before = string(ch.before.data)
		}
		if ch.after.exists {
			after = string(ch.after.data)
		}
		patch, added, deleted := workspaceLinePatch(ch.rel, before, after)
		if added+deleted == 0 || len(patch) > workspaceMonitorPatchBytes {
			continue
		}
		confidence := pick.kind
		if pickMatch.inferred {
			confidence = "inferred"
		}
		pc := preparedMonitoredChange{
			root:       root,
			abs:        ch.abs,
			rel:        ch.rel,
			chatID:     chatID,
			itemID:     pick.itemID,
			confidence: confidence,
			added:      added,
			deleted:    deleted,
			patch:      patch,
		}
		if len(before) <= changeSnapshotTextLimit && len(after) <= changeSnapshotTextLimit {
			beforeRef := ch.beforeRef
			afterRef := ch.afterRef
			beforeBlob := beforeRef != "" && r.cfg.Docs != nil
			afterBlob := afterRef != "" && r.cfg.Docs != nil
			if beforeRef == "" {
				beforeRef, beforeBlob = r.snapshotRefStored(ch.before)
			}
			if afterRef == "" {
				afterRef, afterBlob = r.snapshotRefStored(ch.after)
			}
			if beforeRef != "" && afterRef != "" {
				pc.beforeRef, pc.afterRef = beforeRef, afterRef
				if !(beforeBlob && afterBlob) {
					pc.beforeText, pc.afterText = before, after
				}
			}
		}
		out = append(out, pc)
	}
	return out
}

func (r *ChatRuntime) applyPreparedMonitoredChanges(prepared []preparedMonitoredChange) {
	if r == nil || len(prepared) == 0 {
		return
	}
	type dirtyFiles struct {
		chatID string
		itemID string
		chat   *runtimeSession
		idx    int
	}
	dirty := map[string]dirtyFiles{}
	for _, p := range prepared {
		c := r.chats[p.chatID]
		if c == nil {
			continue
		}
		idx := -1
		for i := range c.items {
			if c.items[i].Kind == core.ChatTool && (c.items[i].DocID == p.itemID || c.items[i].ID == p.itemID) {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		ref := core.ChatFileRef{
			Path: p.rel, Tool: true, Counted: true,
			Added: p.added, Deleted: p.deleted, Patch: p.patch,
			Confidence: p.confidence,
		}
		if p.beforeRef != "" && p.afterRef != "" {
			ref.BeforeSnapshot, ref.AfterSnapshot = p.beforeRef, p.afterRef
			ref.BeforeText, ref.AfterText = p.beforeText, p.afterText
		}
		c.items[idx].Files = append(c.items[idx].Files, ref)
		if docID := c.items[idx].DocID; docID != "" && r.cfg.Docs != nil {
			dirty[p.chatID+"\x00"+docID] = dirtyFiles{chatID: p.chatID, itemID: docID, chat: c, idx: idx}
		}
		r.noteObservedPath(c, p.root, p.abs)
		c.rev++
		r.changed()
	}
	for _, d := range dirty {
		if d.idx < 0 || d.idx >= len(d.chat.items) {
			continue
		}
		r.queueFilesFieldPersist(d.chatID, d.chat.items[d.idx].DocID, d.chat.items[d.idx].Files)
	}
	r.pruneWorkspaceClaims(time.Now())
}

func (r *ChatRuntime) applyMonitoredChanges(root string, changes []workspaceChange) {
	if r == nil || len(changes) == 0 {
		return
	}
	now := time.Now()
	claims := r.activeWorkspaceClaims(workspaceCanonicalPath(root), now)
	r.applyPreparedMonitoredChanges(r.prepareMonitoredChanges(root, changes, claims, now))
}

func (r *ChatRuntime) otherClaimsActive(claim *workspaceToolClaim, root string, now time.Time) bool {
	r.claimsMu.Lock()
	defer r.claimsMu.Unlock()
	return otherClaimsActiveIn(r.workspaceClaims, claim, root, now)
}

func otherClaimsActiveIn(claims []*workspaceToolClaim, claim *workspaceToolClaim, root string, now time.Time) bool {
	for _, other := range claims {
		if other == claim || other.root != root {
			continue
		}
		if !other.open && other.chatID == claim.chatID {
			continue
		}
		if other.valid(now) {
			return true
		}
	}
	return false
}

func workspaceToolItemID(c *runtimeSession, toolID string) string {
	if c != nil && c.toolDocIDs != nil {
		if docID := c.toolDocIDs[toolID]; docID != "" {
			return docID
		}
	}
	return "tool:" + toolID
}

func workspaceCanonicalPath(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	if real, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(real, filepath.Base(path))
	}
	return path
}

func filesInsideDir(root, path string) bool {
	root, path = filepath.Clean(root), filepath.Clean(path)
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func workspaceLinePatch(path, oldText, newText string) (string, int, int) {
	return core.UnifiedPatch(path, oldText, newText)
}
