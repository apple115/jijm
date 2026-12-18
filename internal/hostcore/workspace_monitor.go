package hostcore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/localstore"
	"jijm/internal/platform"
)

// The Agent changes journal is a real-time file monitor, not a Git view.
// When a local workspace is used, the monitor seeds a content cache of the
// workspace and watches it with the platform's file events (FSEvents on
// macOS, inotify on Linux). Each changed file is read when the event
// settles; its previous cached text and current text become one unified
// diff patch.
//
// A workspace can be shared by several agents at once, so an event is only
// attributed to a tool that named the changed file (Edit/Write paths, or
// paths/globs in a shell command that writes). Manual edits and another
// agent's files therefore stay out of this conversation's journal. When two
// live tools claim the same path concurrently, the event is left
// unattributed instead of being assigned to the wrong agent.
const (
	workspaceMonitorFileBytes  = 512 * 1024
	workspaceMonitorMaxFiles   = 5000
	workspaceMonitorMaxBytes   = 64 * 1024 * 1024
	workspaceMonitorDebounce   = 80 * time.Millisecond
	workspaceMonitorPatchBytes = 120 * 1024
	workspaceMonitorRescan     = 2 * time.Second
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

type workspaceMonitor struct {
	rt     *ChatRuntime
	root   string
	mu     sync.Mutex
	known  map[string]workspaceFileVersion
	seeded bool
	// complete means the initial walk cached the whole workspace within
	// limits. When false, an unlisted event path is an unknown baseline,
	// not a new file; its current text is cached for the next change.
	complete bool
	closed   bool
	stop     func()
	pending  map[string]bool
	rescan   bool
	flushing bool
	timer    *time.Timer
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
		// Mirror prompt(): only a local project with a real path replaces
		// the host's default cwd. Bot-home / pathless projects run the
		// engine in cfg.Cwd, so the monitor must watch that same directory.
		if project != nil && runtimeProjectLocal(*project, r.cfg.Docs.DeviceID()) && strings.TrimSpace(project.Path) != "" {
			cwd = strings.TrimSpace(core.ChatWorkspaceCwd(project, meta))
		}
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", false
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Clean(cwd), true
}

func (r *ChatRuntime) ensureWorkspaceMonitor(root string) *workspaceMonitor {
	if r == nil || root == "" || !filepath.IsAbs(root) {
		return nil
	}
	root = workspaceCanonicalPath(root)
	r.monitorMu.Lock()
	if r.monitors == nil {
		r.monitors = make(map[string]*workspaceMonitor)
	}
	if existing := r.monitors[root]; existing != nil {
		r.monitorMu.Unlock()
		return existing
	}
	m := &workspaceMonitor{
		rt: r, root: root, known: make(map[string]workspaceFileVersion), pending: make(map[string]bool),
	}
	// Watch before seeding: an edit that lands during the initial walk is
	// queued and compared against the seeded content once the walk ends.
	stop, err := platform.WatchPaths([]string{root}, m.onEvents)
	if err != nil {
		r.monitorMu.Unlock()
		return nil
	}
	m.stop = stop
	r.seedWorkspaceLocked(m)
	m.mu.Lock()
	m.seeded = true
	if len(m.pending) > 0 {
		m.scheduleLocked()
	}
	m.mu.Unlock()
	r.monitors[root] = m
	r.monitorMu.Unlock()
	return m
}

func (r *ChatRuntime) seedWorkspaceLocked(m *workspaceMonitor) {
	files, total := 0, 0
	complete := true
	_ = workspaceWalk(m.root, func(rel string, full string) bool {
		if files >= workspaceMonitorMaxFiles {
			complete = false
			return false
		}
		st := workspaceReadFile(full)
		if !st.ok {
			return true
		}
		if total+len(st.data) > workspaceMonitorMaxBytes {
			complete = false
			return false
		}
		m.known[rel] = st
		files++
		total += len(st.data)
		return true
	})
	m.complete = complete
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
	if m.closed || m.flushing || m.timer != nil {
		return
	}
	m.timer = time.AfterFunc(workspaceMonitorDebounce, m.flush)
}

func (m *workspaceMonitor) flush() {
	m.mu.Lock()
	if m.closed || !m.seeded {
		m.timer = nil
		m.mu.Unlock()
		return
	}
	m.timer = nil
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
		for rel := range m.known {
			set[rel] = true
		}
		m.mu.Unlock()
		_ = workspaceWalk(m.root, func(rel string, _ string) bool {
			set[rel] = true
			return true
		})
	}
	// Process paths in a stable order so a rename/create batch has a
	// deterministic patch order.
	ordered := make([]string, 0, len(set))
	for rel := range set {
		ordered = append(ordered, rel)
	}
	sort.Strings(ordered)

	defer func() {
		m.mu.Lock()
		m.flushing = false
		if !m.closed && len(m.pending) > 0 {
			m.scheduleLocked()
		}
		m.mu.Unlock()
	}()

	var changes []workspaceChange
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	for _, rel := range ordered {
		abs := filepath.Join(m.root, filepath.FromSlash(rel))
		after := workspaceReadFile(abs)
		if !after.ok {
			continue
		}
		before, known := m.known[rel]
		if !known {
			if !m.complete {
				// The initial walk did not cache this file; take its current
				// content as the baseline instead of inventing an addition.
				m.known[rel] = after
				continue
			}
			before = workspaceFileVersion{ok: true}
		}
		if before.ok && after.ok && before.exists == after.exists && bytes.Equal(before.data, after.data) {
			m.known[rel] = after
			continue
		}
		m.known[rel] = after
		if !before.ok || !after.ok {
			continue
		}
		changes = append(changes, workspaceChange{abs: abs, rel: rel, before: before, after: after})
	}
	m.mu.Unlock()
	for i := range changes {
		changes[i].beforeRef = m.rt.snapshotRef(changes[i].before)
		changes[i].afterRef = m.rt.snapshotRef(changes[i].after)
	}
	if len(changes) > 0 {
		m.rt.post(func() { m.rt.applyMonitoredChanges(m.root, changes) })
	}
}

func workspaceMonitorRel(root, name string) (string, bool) {
	root = filepath.Clean(root)
	name = filepath.Clean(name)
	rel, err := filepath.Rel(root, name)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	// Ignore VCS/build outputs. The monitor reports source changes, not
	// artifacts; the same skip list applies to the initial cache.
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if i < len(parts)-1 {
			if workspaceSkipDir(part) {
				return "", false
			}
		} else if part == "" || strings.HasPrefix(part, ".") {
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
			if workspaceSkipDir(d.Name()) || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !d.Type().IsRegular() {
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
	case ".git", ".cache", ".worktrees", ".artifacts", ".alma-snapshots", ".ryugi",
		"node_modules", "DerivedData", "target", "dist", ".next", "vendor":
		return true
	}
	return strings.HasPrefix(name, "build")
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
	kind     string // exact, scoped or inferred
	fallback bool   // may attribute unclaimed paths when it is the sole claim
	exact    map[string]bool
	globs    []string
	suffix   []string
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
	for _, suffix := range c.suffix {
		if suffix != "" && strings.HasSuffix(rel, suffix) {
			return true
		}
	}
	return false
}

var workspaceClaimToken = regexp.MustCompile(`(?:(?:\./|/)?[A-Za-z0-9_.@*?\[\]-]+/)*[A-Za-z0-9_.@*?\[\]-]+\.(?:go|mod|sum|swift|ts|tsx|js|jsx|mjs|cjs|py|rs|md|json|yaml|yml|toml|sql|css|scss|html|sh|bash|zsh|txt|m|mm|h|hh|c|cc|cpp|java|kt|rb|php|vue|svelte|lock|log|csv|xml|proto|graphql|gql|cfg|conf|ini|env|dart|lua|pl|scala|gradle|groovy|cs|fs|vb|asm)\b`)

// workspaceClaimTokens keeps a match only when it is the complete filename.
// RE2's \b also matches before a dot, so without this check "x.go.bak"
// would yield a false claim on "x.go".
func workspaceClaimTokens(text string) []string {
	var out []string
	for _, loc := range workspaceClaimToken.FindAllStringIndex(text, -1) {
		if loc[1] < len(text) {
			c := text[loc[1]]
			if c == '.' || c == '_' || c == '-' ||
				(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				continue
			}
		}
		out = append(out, text[loc[0]:loc[1]])
	}
	return out
}

func (r *ChatRuntime) noteWorkspaceToolStart(c *runtimeSession, ev engine.Event) {
	if r == nil || c == nil || ev.ToolID == "" || ev.Subagent {
		return
	}
	cwd, ok := r.localTurnCwd(c.meta)
	if !ok {
		return
	}
	root := workspaceCanonicalPath(cwd)
	claim := workspaceClaimForTool(ev.ToolName, ev.Data, root)
	if claim == nil || (!claim.fallback && len(claim.exact) == 0 && len(claim.globs) == 0 && len(claim.suffix) == 0) {
		return
	}
	claim.root, claim.chatID, claim.itemID = root, c.meta.ID, workspaceToolItemID(c, ev.ToolID)
	claim.start, claim.open = time.Now(), true
	r.pruneWorkspaceClaims(claim.start)
	r.workspaceClaims = append(r.workspaceClaims, claim)
}

func (r *ChatRuntime) noteWorkspaceToolEnd(c *runtimeSession, ev engine.Event) {
	if r == nil || c == nil || ev.ToolID == "" || ev.Subagent {
		return
	}
	cwd, ok := r.localTurnCwd(c.meta)
	if !ok {
		return
	}
	root := workspaceCanonicalPath(cwd)
	itemID := workspaceToolItemID(c, ev.ToolID)
	for i := len(r.workspaceClaims) - 1; i >= 0; i-- {
		claim := r.workspaceClaims[i]
		if claim.open && claim.root == root && claim.chatID == c.meta.ID && claim.itemID == itemID {
			claim.open = false
			claim.end = time.Now()
		}
	}
}

func (r *ChatRuntime) pruneWorkspaceClaims(now time.Time) {
	kept := r.workspaceClaims[:0]
	for _, claim := range r.workspaceClaims {
		if claim.valid(now) {
			kept = append(kept, claim)
		}
	}
	r.workspaceClaims = kept
}

func workspaceClaimForTool(name string, input json.RawMessage, root string) *workspaceToolClaim {
	name = strings.ToLower(strings.TrimPrefix(name, "functions."))
	claim := &workspaceToolClaim{exact: make(map[string]bool), kind: "exact"}
	switch name {
	case "edit", "multiedit", "edit_file", "editfile", "replace_file_content", "str_replace",
		"write", "write_file", "writefile", "write_to_file", "writetofile", "create_file",
		"apply_patch", "applypatch", "patch":
		for _, p := range workspaceStructuredPaths(input, root) {
			claim.exact[p] = true
		}
		return claim
	}
	if !workspaceShellTool(name) {
		return nil
	}
	command := workspaceToolCommand(input)
	if !workspaceShellWrites(command) {
		return nil
	}
	tokens := workspaceCommandTokens(command)
	for _, token := range tokens {
		claim.addToken(token, root)
	}
	claim.fallback = true
	if len(claim.exact) == 0 && len(claim.globs) == 0 && len(claim.suffix) == 0 {
		claim.kind = "inferred"
	} else {
		claim.kind = "scoped"
	}
	return claim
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

var workspaceHeredocPattern = regexp.MustCompile(`<<-?\s*['\"]?([A-Za-z_][A-Za-z0-9_]*)['\"]?`)

// workspaceCommandTokens picks path tokens from the parts of a shell command
// that can write files. Read-only commands glued into the same Bash call
// (sed -n, rg, git diff, cat without redirect, ...) must not become claims:
// otherwise an unrelated edit to a file this tool only inspected could be
// attributed to it. Heredoc bodies are scanned only for script interpreters;
// cat/tee heredoc content is the new text, not paths being written.
func workspaceCommandTokens(command string) []string {
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	var tokens []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		tokens = append(tokens, workspaceShellLineTokens(line)...)
		loc := workspaceHeredocPattern.FindStringSubmatch(line)
		if loc == nil {
			continue
		}
		delim := loc[1]
		lower := strings.ToLower(line)
		script := false
		for _, name := range []string{"python", "node", "ruby", "perl", "php", "bash -", "sh -", "zsh -"} {
			if strings.Contains(lower, name) {
				script = true
				break
			}
		}
		var body []string
		for i+1 < len(lines) && strings.TrimRight(lines[i+1], "\r") != delim {
			i++
			body = append(body, lines[i])
		}
		if i+1 < len(lines) {
			i++
		}
		if script {
			for _, bl := range body {
				tokens = append(tokens, workspaceClaimTokens(bl)...)
			}
		}
	}
	return tokens
}

func workspaceShellLineTokens(line string) []string {
	var tokens []string
	for _, segment := range workspaceShellSegments(line) {
		if workspaceSegmentReadOnly(segment) {
			continue
		}
		tokens = append(tokens, workspaceClaimTokens(segment)...)
	}
	return tokens
}

// workspaceShellSegments splits one shell line on ; | && || while keeping
// quoted strings and replacements intact.
func workspaceShellSegments(line string) []string {
	var out []string
	start := 0
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == ';' || c == '|' || c == '&' {
			out = append(out, line[start:i])
			if i+1 < len(line) && line[i+1] == c {
				i++
			}
			start = i + 1
		}
	}
	out = append(out, line[start:])
	return out
}

func workspaceSegmentReadOnly(segment string) bool {
	fields := strings.Fields(strings.TrimSpace(segment))
	for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "=") {
		key := fields[0][:strings.IndexByte(fields[0], '=')]
		if key == "" || strings.ContainsAny(key, "/-.") {
			break
		}
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(filepath.Base(strings.Trim(fields[0], "'\"()")))
	switch cmd {
	case "sed":
		for _, f := range fields[1:] {
			if f == "-i" || strings.HasPrefix(f, "-i") || f == "--in-place" || strings.HasPrefix(f, "--in-place=") {
				return false
			}
			if f == "-e" || f == "-f" || strings.HasPrefix(f, "--expression") {
				continue
			}
		}
		return !strings.Contains(segment, " -i") && !strings.Contains(segment, "--in-place")
	case "cat", "awk":
		return !strings.Contains(segment, ">")
	case "go":
		return len(fields) < 2 || fields[1] != "fmt"
	case "git":
		if len(fields) < 2 {
			return true
		}
		switch fields[1] {
		case "apply", "checkout", "restore", "reset", "clean":
			return false
		}
		return true
	case "cd", "export", "unset", "sleep", "true", "false", "echo", "printf", "pwd",
		"which", "ls", "find", "rg", "grep", "egrep", "fgrep", "head", "tail",
		"wc", "sort", "uniq", "cut", "tr", "stat", "file", "diff", "test":
		return true
	}
	return false
}

func workspaceToolCommand(input json.RawMessage) string {
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return ""
	}
	for key, value := range object {
		switch strings.ToLower(key) {
		case "command", "cmd", "commandline":
			var text string
			if json.Unmarshal(value, &text) == nil {
				return text
			}
		}
	}
	return ""
}

func workspaceShellWrites(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	lower := strings.ToLower(command)
	for _, marker := range []string{
		"cat >", "cat >>", "sed -i", "perl -i", "gofmt -w", "go fmt",
		"tee ", "mv ", "cp ", "rm ", "touch ", "git apply", "patch -p",
		"write_text(", "writefile(", ".write(", "write_bytes(",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if strings.Contains(lower, "open(") && (strings.Contains(lower, "'w'") ||
		strings.Contains(lower, `"w"`) || strings.Contains(lower, "'a'") || strings.Contains(lower, `"a"`)) {
		return true
	}
	return false
}

func workspaceStructuredPaths(input json.RawMessage, root string) []string {
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return nil
	}
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		path := raw
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, filepath.FromSlash(path))
		}
		path = workspaceCanonicalPath(path)
		if filesInsideDir(root, path) {
			out = append(out, path)
		}
	}
	for key, value := range object {
		switch strings.ToLower(key) {
		case "file_path", "filepath", "path", "target_file":
			var text string
			if json.Unmarshal(value, &text) == nil {
				add(text)
			}
		case "patch", "input":
			var patch string
			if json.Unmarshal(value, &patch) == nil {
				for _, line := range strings.Split(patch, "\n") {
					for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
						if rest, ok := strings.CutPrefix(line, prefix); ok {
							add(rest)
						}
					}
				}
			}
		}
	}
	return out
}

func (r *ChatRuntime) applyMonitoredChanges(root string, changes []workspaceChange) {
	if r == nil || len(changes) == 0 {
		return
	}
	now := time.Now()
	root = workspaceCanonicalPath(root)
	type claimMatch struct {
		claim    *workspaceToolClaim
		inferred bool
	}
	for _, ch := range changes {
		var matches []claimMatch
		for _, claim := range r.workspaceClaims {
			if claim.root != root || !claim.valid(now) {
				continue
			}
			if claim.matches(ch.abs, ch.rel) {
				matches = append(matches, claimMatch{claim: claim})
			}
		}
		if len(matches) == 0 {
			for _, claim := range r.workspaceClaims {
				if claim.root != root || !claim.fallback || !claim.valid(now) || r.otherClaimsActive(claim, root, now) {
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
			// Two agents claim the same path concurrently: do not guess which
			// one wrote these bytes.
			continue
		}
		pickMatch := matches[0]
		for _, m := range matches[1:] {
			if m.claim.start.After(pickMatch.claim.start) {
				pickMatch = m
			}
		}
		pick := pickMatch.claim
		c := r.chats[chatID]
		if c == nil {
			continue
		}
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
		idx := -1
		for i := range c.items {
			if c.items[i].Kind == core.ChatTool && (c.items[i].DocID == pick.itemID || c.items[i].ID == pick.itemID) {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		confidence := pick.kind
		if pickMatch.inferred {
			confidence = "inferred"
		}
		ref := core.ChatFileRef{
			Path: ch.rel, Tool: true, Counted: true,
			Added: added, Deleted: deleted, Patch: patch,
			Confidence: confidence,
		}
		if len(before) <= changeSnapshotTextLimit && len(after) <= changeSnapshotTextLimit &&
			ch.beforeRef != "" && ch.afterRef != "" {
			ref.BeforeSnapshot, ref.AfterSnapshot = ch.beforeRef, ch.afterRef
			ref.BeforeText, ref.AfterText = before, after
		}
		c.items[idx].Files = append(c.items[idx].Files, ref)
		if docID := c.items[idx].DocID; docID != "" && r.cfg.Docs != nil {
			r.persistFields(c, docID, map[string]any{"files": localstore.ChatFilesFieldValue(c.items[idx].Files)})
		}
		c.rev++
		r.changed()
	}
	r.pruneWorkspaceClaims(now)
}

func (r *ChatRuntime) otherClaimsActive(claim *workspaceToolClaim, root string, now time.Time) bool {
	for _, other := range r.workspaceClaims {
		if other == claim || other.root != root {
			continue
		}
		if other.valid(now) {
			return true
		}
	}
	return false
}

// workspaceToolItemID resolves the persisted document id for a live engine
// tool call. runtime item IDs change from "tool:<call>" to "doc:<id>" after
// a reload, while DocID stays stable across both shapes.
func workspaceToolItemID(c *runtimeSession, toolID string) string {
	if c != nil && c.toolDocIDs != nil {
		if docID := c.toolDocIDs[toolID]; docID != "" {
			return docID
		}
	}
	return "tool:" + toolID
}

func workspaceShellTool(name string) bool {
	switch strings.ToLower(strings.TrimPrefix(name, "functions.")) {
	case "bash", "shell", "exec", "run_command", "codemode", "terminal":
		return true
	default:
		return false
	}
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

// workspaceLinePatch is the same unified diff shape the journal already
// reverses when rendering before/after. It is computed from the monitor's
// cached before text and current after text, never from Git.
func workspaceLinePatch(path, oldText, newText string) (string, int, int) {
	a, b := workspaceSplitLines(oldText), workspaceSplitLines(newText)
	edits := workspaceLineEdits(a, b)
	added, deleted := 0, 0
	for _, e := range edits {
		switch e.kind {
		case '+':
			added++
		case '-':
			deleted++
		}
	}
	var out strings.Builder
	out.WriteString("--- a/" + path + "\n+++ b/" + path + "\n")
	workspaceWriteHunks(&out, edits)
	return out.String(), added, deleted
}

type workspaceLineEdit struct {
	kind byte
	text string
}

func workspaceSplitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func workspaceLineEdits(a, b []string) []workspaceLineEdit {
	const maxLines = 20000
	const maxDistance = 1500
	if len(a)+len(b) > maxLines {
		return workspaceWholeReplacement(a, b)
	}
	n, m := len(a), len(b)
	v := map[int]int{1: 0}
	var trace []map[int]int
	for d := 0; d <= n+m; d++ {
		snapshot := make(map[int]int, len(v))
		for k, x := range v {
			snapshot[k] = x
		}
		trace = append(trace, snapshot)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[k-1] < v[k+1]) {
				x = v[k+1]
			} else {
				x = v[k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[k] = x
			if x >= n && y >= m {
				return workspaceBacktrack(trace, a, b)
			}
		}
		if d > maxDistance {
			break
		}
	}
	return workspaceWholeReplacement(a, b)
}

func workspaceBacktrack(trace []map[int]int, a, b []string) []workspaceLineEdit {
	x, y := len(a), len(b)
	var reversed []workspaceLineEdit
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[k-1] < v[k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			reversed = append(reversed, workspaceLineEdit{kind: ' ', text: a[x-1]})
			x, y = x-1, y-1
		}
		if d == 0 {
			break
		}
		if x == prevX {
			reversed = append(reversed, workspaceLineEdit{kind: '+', text: b[prevY]})
			y--
		} else {
			reversed = append(reversed, workspaceLineEdit{kind: '-', text: a[prevX]})
			x--
		}
	}
	edits := make([]workspaceLineEdit, len(reversed))
	for i := range reversed {
		edits[len(reversed)-1-i] = reversed[i]
	}
	return edits
}

func workspaceWholeReplacement(a, b []string) []workspaceLineEdit {
	edits := make([]workspaceLineEdit, 0, len(a)+len(b))
	for _, line := range a {
		edits = append(edits, workspaceLineEdit{kind: '-', text: line})
	}
	for _, line := range b {
		edits = append(edits, workspaceLineEdit{kind: '+', text: line})
	}
	return edits
}

func workspaceWriteHunks(out *strings.Builder, edits []workspaceLineEdit) {
	const contextLines = 3
	prefixOld := make([]int, len(edits)+1)
	prefixNew := make([]int, len(edits)+1)
	for i, e := range edits {
		prefixOld[i+1], prefixNew[i+1] = prefixOld[i], prefixNew[i]
		switch e.kind {
		case ' ':
			prefixOld[i+1]++
			prefixNew[i+1]++
		case '-':
			prefixOld[i+1]++
		case '+':
			prefixNew[i+1]++
		}
	}
	for i := 0; i < len(edits); {
		if edits[i].kind == ' ' {
			i++
			continue
		}
		start, last, j := i, i, i
		for j < len(edits) {
			if edits[j].kind != ' ' {
				last = j
			}
			if j-last > 2*contextLines {
				break
			}
			j++
		}
		for n := 0; start > 0 && n < contextLines && edits[start-1].kind == ' '; n++ {
			start--
		}
		end := last + 1
		for n := 0; end < len(edits) && n < contextLines && edits[end].kind == ' '; n++ {
			end++
		}
		oldCount := prefixOld[end] - prefixOld[start]
		newCount := prefixNew[end] - prefixNew[start]
		oldFrom, newFrom := prefixOld[start]+1, prefixNew[start]+1
		if oldCount == 0 {
			oldFrom = prefixOld[start]
		}
		if newCount == 0 {
			newFrom = prefixNew[start]
		}
		fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n", oldFrom, oldCount, newFrom, newCount)
		for _, e := range edits[start:end] {
			out.WriteByte(e.kind)
			out.WriteString(e.text)
			out.WriteByte('\n')
		}
		i = end
	}
}
