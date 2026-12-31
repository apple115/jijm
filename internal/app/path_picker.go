package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/model"
)

const (
	pathPickerNewWorkerCwd = "new-worker.cwd"
	pathPickerProjectPath  = "project.path"
	pathPickerHCPath       = "settings.hc"
	pathPickerClaudePath   = "settings.claude"
	pathPickerGitHubPath   = "settings.github.gh"
	pathPickerGitHubRepos  = "settings.github.repos"
)

type pathPickerMode int

const (
	pathPickerModeDir pathPickerMode = iota
	pathPickerModeFile
	pathPickerModeLocalDir
)

type pathPickerRecent struct {
	on   string
	path string
}

func pathPickerModeFor(field string) pathPickerMode {
	if field == pathPickerGitHubRepos {
		return pathPickerModeLocalDir
	}
	if pathPickerTarget(field) != "" {
		return pathPickerModeFile
	}
	return pathPickerModeDir
}

func pathPickerTarget(field string) string {
	switch field {
	case pathPickerHCPath:
		return pathTargetHC
	case pathPickerClaudePath:
		return pathTargetClaude
	case pathPickerGitHubPath:
		return pathTargetGitHub
	case pathPickerGitHubRepos:
		return pathTargetGitHubRepos
	}
	return ""
}

func pathPickerField(target string) string {
	switch target {
	case pathTargetClaude:
		return pathPickerClaudePath
	case pathTargetGitHub:
		return pathPickerGitHubPath
	case pathTargetGitHubRepos:
		return pathPickerGitHubRepos
	default:
		return pathPickerHCPath
	}
}

type pathEntry struct {
	Name string
	Dir  bool
	Size int64
}

type pathPickerState struct {
	open    bool
	field   string
	on      string
	hostID  string
	env     string
	path    string
	start   string
	entries []pathEntry
	loading bool
	err     string
	seq     uint64

	mode     pathPickerMode
	picked   string
	fieldErr string

	recent []pathPickerRecent

	rows    []pathPickerRow
	rowsSeq uint64
	list    *ui.ListElement[pathPickerRow, string]

	pathPickerViewState
	selected  int
	scrollTop bool

	builtRows int
}

func pathPickerOn(machine string) string {
	machine = strings.TrimSpace(machine)
	if machine == "local" {
		return ""
	}
	return machine
}

func pickerMachineLabel(on string) string {
	if on == "" {
		return "local"
	}
	return on
}

func localPickerStart(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && filepath.IsAbs(value) {
		clean := filepath.Clean(value)
		return filepath.Dir(clean)
	}
	return localPickerHome()
}

// isAbsPath reports whether path is absolute in the picker's target
// environment. A Windows host path (C:\...) is not absolute to
// filepath on macOS, so host/dir modes must use env-aware checks.
func (p *pathPickerState) isAbsPath(path string) bool {
	if p.hostID != "" {
		return model.IsEnvAbs(p.env, path) || path == `\`
	}
	if p.mode == pathPickerModeFile || p.mode == pathPickerModeLocalDir {
		return filepath.IsAbs(path)
	}
	return model.ValidDirListPath(path)
}

func (p *pathPickerState) cleanPath(path string) string {
	if p.hostID != "" {
		return model.CleanEnvPath(p.env, path)
	}
	if model.IsWindowsAbs(path) {
		return model.CleanEnvPath("windows", path)
	}
	return filepath.Clean(path)
}

// pickerPathChain returns root..path by walking parents, env-aware
// (POSIX, Windows drive and UNC separators all handled by pickerParentPath).
func pickerPathChain(path string) []string {
	if path == "" {
		return nil
	}
	var rev []string
	for cur := path; ; {
		rev = append(rev, cur)
		if model.IsWindowsAbs(cur) && len(strings.TrimRight(cur, `\`)) == 2 {
			break // drive root (C:\); stop before the bare `\` parent
		}
		parent := pickerParentPath(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	chain := make([]string, len(rev))
	for i, v := range rev {
		chain[len(rev)-1-i] = v
	}
	return chain
}

func (p *pathPickerState) rememberRecent(on, path string) {
	path = strings.TrimSpace(path)
	if path == "" || !model.ValidDirListPath(path) {
		return
	}
	if model.IsWindowsAbs(path) {
		path = model.CleanEnvPath("windows", path)
	} else {
		path = filepath.Clean(path)
	}
	next := make([]pathPickerRecent, 0, len(p.recent)+1)
	next = append(next, pathPickerRecent{on: on, path: path})
	for _, recent := range p.recent {
		if recent.on == on && recent.path == path {
			continue
		}
		next = append(next, recent)
	}
	if len(next) > 6 {
		next = next[:6]
	}
	p.recent = next
}

func (a *App) seedRecents(on string) {
	for _, project := range a.projects {
		if pathPickerOn(project.Machine) != on || project.Path == "" {
			continue
		}
		a.pathPicker.rememberRecent(on, project.Path)
	}
}

func (p *pathPickerState) recentKey() string {
	if p.hostID != "" {
		return "host:" + p.hostID
	}
	return p.on
}

func (a *App) seedHostRecents(hostID string) {
	for _, project := range a.projects {
		if project.Path == "" ||
			a.remoteProjectHostID(project.Machine, project.HostID) != hostID {
			continue
		}
		a.pathPicker.rememberRecent("host:"+hostID, project.Path)
	}
}

func pickerOpenHostPath(ctx context.Context, caller projectHostCaller, env, value string) (string, []pathEntry, error) {
	value = strings.TrimSpace(value)
	start, entries, err := listHostPathDir(ctx, caller, env, value)
	if err == nil || value == "" {
		return start, entries, err
	}
	home, entries, herr := listHostPathDir(ctx, caller, env, "")
	if herr != nil {
		return "", nil, herr
	}
	return home, entries, nil
}

func pickerOpenPath(ctx context.Context, exec execCaller, on, value string) (string, []pathEntry, error) {
	value = strings.TrimSpace(value)
	start, err := pickerStartPath(ctx, exec, on, value)
	if err != nil {
		return "", nil, err
	}
	entries, err := listPathDir(ctx, exec, on, start)
	if err == nil || value == "" {
		return start, entries, err
	}

	home, herr := pickerStartPath(ctx, exec, on, "")
	if herr != nil {
		return "", nil, herr
	}
	if home == start {
		return "", nil, err
	}
	entries, herr = listPathDir(ctx, exec, on, home)
	if herr != nil {
		return "", nil, herr
	}
	return home, entries, nil
}

func pickerChildPath(dir, name string) string {
	if model.IsWindowsAbs(name) {
		return model.CleanEnvPath("windows", name)
	}
	if dir == `\` {
		if model.IsWindowsAbs(name) {
			return model.CleanEnvPath("windows", name)
		}
		if len(name) == 2 && name[1] == ':' {
			return strings.ToUpper(name[:1]) + `:\`
		}
	}
	if model.IsWindowsAbs(dir) {
		return model.CleanEnvPath("windows", strings.TrimRight(dir, `\/`)+`\`+name)
	}
	if model.IsPOSIXAbs(dir) {
		return model.CleanEnvPath("wsl:default", strings.TrimRight(dir, "/")+"/"+name)
	}
	return filepath.Join(dir, name)
}

func pickerParentPath(path string) string {
	if path == `\` {
		return `\`
	}
	if model.IsWindowsAbs(path) {
		clean := model.CleanEnvPath("windows", path)
		trimmed := strings.TrimRight(clean, `\`)
		if len(trimmed) == 2 && trimmed[1] == ':' {
			return `\`
		}
		if idx := strings.LastIndexByte(trimmed, '\\'); idx >= 0 {
			parent := trimmed[:idx]
			if len(parent) == 2 && parent[1] == ':' {
				return parent + `\`
			}
			return parent
		}
		return `\`
	}
	if model.IsPOSIXAbs(path) {
		clean := model.CleanEnvPath("wsl:default", path)
		if clean == "/" {
			return "/"
		}
		if idx := strings.LastIndexByte(clean, '/'); idx > 0 {
			return clean[:idx]
		}
		return "/"
	}
	return filepath.Dir(path)
}

func pickerCanGoUp(path string) bool {
	return path != "" && pickerParentPath(path) != path
}

func (a *App) pathPickerValue(field string) string {
	switch field {
	case pathPickerNewWorkerCwd:
		return a.newWorker.Cwd
	case pathPickerProjectPath:
		return a.projectForm.Path
	case pathPickerHCPath:
		return a.cfg.HCPath
	case pathPickerClaudePath:
		return a.cfg.ClaudePath
	case pathPickerGitHubPath:
		return a.cfg.GitHubPath
	case pathPickerGitHubRepos:
		return a.cfg.GitHubReposDir
	}
	return ""
}

func (a *App) setPathPickerValue(field, value string) {
	switch field {
	case pathPickerNewWorkerCwd:
		a.newWorker.Cwd = value
	case pathPickerProjectPath:
		a.projectForm.Path = value
		a.projectPathEdit.createErr = ""
		a.projectPathEdit.createPathSeen = ""
		if a.projectCreating && !a.projectPathEdit.open && !a.projectPathEdit.createNameTouched {
			a.projectForm.Name = projectNameFromPath(value)
			a.projectPathEdit.createNameErr = ""
		}
	}
}

func (a *App) loadHostPathPicker(value string) {
	p := &a.pathPicker
	if !p.open || p.hostID == "" {
		return
	}
	p.seq++
	seq := p.seq
	p.loading = true
	p.err = ""
	p.fieldErr = ""
	p.entries = nil

	caller := a.projectHostCallerFor(p.hostID)
	if caller == nil {
		p.loading = false
		p.err = a.projectHostActionReason(p.hostID)
		if p.err == "" {
			p.err = i18n.T("Host offline", "主机离线")
		}
		return
	}
	env := p.env
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		start, entries, err := pickerOpenHostPath(ctx, caller, env, value)
		a.submit(func() { a.applyPathListing(seq, start, entries, err) })
	}()
}

func (a *App) openLocalFilePicker(value string) {
	p := &a.pathPicker
	p.on = ""
	p.hostID = ""
	a.seedRecents("")
	p.path = localPickerStart(value)
	if value != "" && !filepath.IsAbs(value) {
		p.fieldErr = fmt.Sprintf(i18n.T("Not absolute: %q", "非绝对路径：%q"), value)
	} else if value != "" {
		p.picked = filepath.Clean(value)
	}
	seq, dir := p.seq, p.path
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyPathListing(seq, dir, entries, err) })
	}()
}

func (a *App) openLocalDirPicker(value string) {
	p := &a.pathPicker
	p.on = ""
	a.seedRecents("")
	p.path = localDirPickerStart(value)
	if value != "" && !filepath.IsAbs(value) {
		p.fieldErr = fmt.Sprintf(i18n.T("Not absolute: %q", "非绝对路径：%q"), value)
	}
	seq, dir := p.seq, p.path
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyPathListing(seq, dir, entries, err) })
	}()
}

func localDirPickerStart(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return localPickerHome()
}

func (a *App) pathPickerRowsReset() {
	a.pathPicker.rows = nil
}

func (a *App) enterPathPickerDir(name string) {
	if name == "" {
		return
	}
	a.pathPicker.path = pickerChildPath(a.pathPicker.path, name)
	a.pathPicker.selected = -1
	a.pathPicker.picked = ""
	a.pathPicker.fieldErr = ""
	a.pathPicker.scrollTop = true
	a.loadPathPicker()
}

func (a *App) pathPickerUp() {
	if !pickerCanGoUp(a.pathPicker.path) {
		return
	}
	a.pathPicker.path = pickerParentPath(a.pathPicker.path)
	a.pathPicker.selected = -1
	a.pathPicker.picked = ""
	a.pathPicker.fieldErr = ""
	a.pathPicker.scrollTop = true
	a.loadPathPicker()
}

func (a *App) loadPathPicker() {
	p := &a.pathPicker
	if !p.open {
		return
	}
	p.seq++
	seq := p.seq
	p.loading = true
	p.err = ""
	p.fieldErr = ""
	p.entries = nil

	path := strings.TrimSpace(p.path)
	if p.hostID != "" {
		a.loadHostPathPicker(path)
		return
	}
	if path == "" || !p.isAbsPath(path) {
		p.loading = false
		p.err = fmt.Sprintf(i18n.T("Not absolute: %q", "非绝对路径：%q"), path)
		return
	}
	if p.mode == pathPickerModeFile || p.mode == pathPickerModeLocalDir {
		go func() {
			entries, err := readLocalDir(path)
			a.submit(func() { a.applyPathListing(seq, path, entries, err) })
		}()
		return
	}
	client := a.hc
	if client == nil {
		p.loading = false
		p.err = i18n.T("hc offline", "hc 离线")
		return
	}

	on := p.on
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		entries, err := listPathDir(ctx, client, on, path)
		a.submit(func() { a.applyPathListing(seq, path, entries, err) })
	}()
}

func (a *App) retryPathPicker() {
	p := &a.pathPicker
	if p.hostID != "" {

		a.retryProjectHostLink(p.hostID)
		if p.path == "" {
			a.openHostPathPicker(p.field, p.hostID, p.env)
			return
		}
		a.loadHostPathPicker(p.path)
		return
	}
	if p.path == "" {
		a.openPathPicker(p.field, p.on)
		return
	}
	a.loadPathPicker()
}

func (a *App) applyPathListing(seq uint64, path string, entries []pathEntry, err error) {
	p := &a.pathPicker
	if !p.open || p.seq != seq {
		return
	}

	p.rows = nil
	p.path = path
	p.loading = false
	if err != nil {
		p.err = err.Error()
		p.entries = nil
		return
	}
	p.err = ""
	p.entries = entries
}

func (a *App) pathPickerConfirmReason() string {
	p := &a.pathPicker
	switch {
	case p.loading:
		return i18n.T("Loading…", "加载中…")
	case p.fieldErr != "":
		return i18n.T("Fix path", "修正路径")
	case p.err != "":
		if p.hostID != "" {
			if reason := a.projectHostActionReason(p.hostID); reason != "" {
				return reason
			}
		}
		return i18n.T("Retry first", "先重试读取")
	case p.mode == pathPickerModeFile && p.picked == "":
		return i18n.T("Select file", "选择文件")
	case p.path == "":
		return i18n.T("Path required", "须填路径")
	case !p.isAbsPath(p.path):
		return i18n.T("Abs path", "须绝对路径")
	}
	return ""
}

func (a *App) confirmPathPicker() {
	p := &a.pathPicker
	if !p.open || p.loading || p.err != "" {
		return
	}
	if p.mode == pathPickerModeFile || p.mode == pathPickerModeLocalDir {
		target := pathPickerTarget(p.field)
		chosen := p.picked
		if p.mode == pathPickerModeLocalDir {
			chosen = p.path
		}
		if err := validatePathTarget(target, chosen); err != nil {
			p.fieldErr = err.Error()
			return
		}
		if !a.applyPath(target, chosen) {
			p.fieldErr = i18n.T("Path unavailable", "路径不可用")
			return
		}
		p.fieldErr = ""
		recent := chosen
		if p.mode == pathPickerModeFile {
			recent = filepath.Dir(chosen)
		}
		p.rememberRecent(p.recentKey(), recent)
		p.open = false
		a.clearSettingsPickerMirror()
		a.releaseProjectHostLinkIfUnused()
		return
	}
	if p.path == "" || !p.isAbsPath(p.path) {
		return
	}
	a.setPathPickerValue(p.field, p.path)
	p.rememberRecent(p.recentKey(), p.path)
	p.open = false
	a.releaseProjectHostLinkIfUnused()
}

func (a *App) pathPickerIsSettingsField() bool {
	return a.settingsOpen && pathPickerTarget(a.pathPicker.field) != ""
}

func (a *App) closePathPicker() {
	a.pathPicker.open = false
	a.releaseProjectHostLinkIfUnused()
}

func (p *pathPickerState) pickedOrPath() string {
	if p.mode == pathPickerModeFile && p.picked != "" {
		return p.picked
	}
	return p.path
}

func (a *App) navigatePathPicker(path string) {
	p := &a.pathPicker
	if path == "" || !p.isAbsPath(path) {
		return
	}
	p.path, p.selected, p.scrollTop = p.cleanPath(path), -1, true
	p.fieldErr = ""
	a.loadPathPicker()
}

type pathPickerRow struct {
	name    string
	dir     bool
	up      bool
	enabled bool
	path    string
}

func (a *App) pathPickerRows() []pathPickerRow {
	p := &a.pathPicker
	if p.rows != nil && p.rowsSeq == p.seq {
		return p.rows
	}
	up := pickerCanGoUp(p.path)
	parent := p.path
	if up {
		parent = pickerParentPath(p.path)
	}
	rows := make([]pathPickerRow, 0, len(p.entries)+1)
	rows = append(rows, pathPickerRow{
		name:    "..",
		dir:     true,
		up:      true,
		enabled: up,
		path:    parent,
	})
	for _, entry := range p.entries {
		rows = append(rows, pathPickerRow{
			name:    entry.Name,
			dir:     entry.Dir,
			enabled: entry.Dir || p.mode == pathPickerModeFile,
			path:    pickerChildPath(p.path, entry.Name),
		})
	}
	p.rows, p.rowsSeq = rows, p.seq
	return rows
}
