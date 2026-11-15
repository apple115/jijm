package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// Path fields the picker can write back. The picker never edits a field
// directly: it names its target, and only confirm applies the result.
//
// The settings fields are local files, not directories: the picker starts
// in the file's directory, lists it from this process's filesystem (hc is
// not needed to correct the hc path) and lets one file be chosen. Every
// field still goes through the one picker, its one footer and its one set
// of errors.
const (
	pathPickerNewWorkerCwd = "new-worker.cwd"
	pathPickerProjectPath  = "project.path"
	pathPickerHCPath       = "settings.hc"
	pathPickerNodePath     = "settings.node"
	pathPickerSidecarPath  = "settings.sidecar"
	pathPickerGitHubPath   = "settings.github.gh"
	pathPickerGitHubRepos  = "settings.github.repos"
)

// pathPickerMode is what confirming writes: a directory on hc's machine,
// one local file, or one local directory.
type pathPickerMode int

const (
	pathPickerModeDir pathPickerMode = iota
	pathPickerModeFile
	pathPickerModeLocalDir
)

// pathPickerRecent is one remembered directory. Paths are absolute on
// their own machine, so the machine is part of the identity: the same
// path can name different places on two hosts.
type pathPickerRecent struct {
	on   string
	path string
}

// pathPickerModeFor is the mode a field confirms in.
func pathPickerModeFor(field string) pathPickerMode {
	if field == pathPickerGitHubRepos {
		return pathPickerModeLocalDir
	}
	if pathPickerTarget(field) != "" {
		return pathPickerModeFile
	}
	return pathPickerModeDir
}

// pathPickerTarget maps a settings field to the settings path target, or
// "" for the directory fields.
func pathPickerTarget(field string) string {
	switch field {
	case pathPickerHCPath:
		return pathTargetHC
	case pathPickerNodePath:
		return pathTargetNode
	case pathPickerSidecarPath:
		return pathTargetSidecar
	case pathPickerGitHubPath:
		return pathTargetGitHub
	case pathPickerGitHubRepos:
		return pathTargetGitHubRepos
	}
	return ""
}

// pathPickerField maps a settings target to its picker field.
func pathPickerField(target string) string {
	switch target {
	case pathTargetNode:
		return pathPickerNodePath
	case pathTargetSidecar:
		return pathPickerSidecarPath
	case pathTargetGitHub:
		return pathPickerGitHubPath
	case pathTargetGitHubRepos:
		return pathPickerGitHubRepos
	default:
		return pathPickerHCPath
	}
}

// pathEntry is one child of the directory the picker shows. Name is the
// base name without the trailing slash ls adds for a directory.
type pathEntry struct {
	Name string
	Dir  bool
}

// pathPickerState is the picker's whole state, owned by the UI thread.
// seq drops a listing that finished after the person moved elsewhere.
type pathPickerState struct {
	open    bool
	field   string // pathPickerNewWorkerCwd or pathPickerProjectPath
	on      string // "" is this machine
	hostID  string // a paired jijm host; takes precedence over on
	path    string // absolute path being shown
	start   string // first readable directory, retained as a location
	entries []pathEntry
	loading bool
	err     string
	seq     uint64

	// mode says what confirm writes. picked is the file a file-mode picker
	// will write; fieldErr is a refused confirm's reason, shown in place
	// without replacing the listing.
	mode     pathPickerMode
	picked   string
	fieldErr string

	// recent keeps directories this picker used, newest first, across
	// opens. Entries carry their machine so a remote path never appears as
	// a local location.
	recent []pathPickerRecent

	// rows caches the List's rows for this listing, and rowsSeq is the
	// listing's seq, so a frame does not join every child path again.
	rows    []pathPickerRow
	rowsSeq uint64

	// list is the rows' place and choice. selected is the row it chose,
	// -1 for none, kept as a field so the List can hold it across the
	// layout passes of a frame.
	list      ui.ListState
	selected  int
	scrollTop bool
	// builtRows counts the rows the List built in the last frame, so a
	// test can prove a huge directory is not built whole.
	builtRows int
}

// pathPickerOn turns a form's machine choice into machine.exec's on. Both
// the project Select's "local" and an empty new-worker host mean here.
func pathPickerOn(machine string) string {
	machine = strings.TrimSpace(machine)
	if machine == "local" {
		return ""
	}
	return machine
}

// pickerStartPath keeps a non-empty field value and uses the machine's
// home only when the field is empty. A relative value is an error; it is
// never joined with a guess.
func pickerStartPath(ctx context.Context, exec execCaller, on, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		if !filepath.IsAbs(value) {
			return "", fmt.Errorf("路径 %q 不是绝对路径", value)
		}
		return filepath.Clean(value), nil
	}
	if on == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return cleanHome(home)
	}
	return remoteHome(ctx, exec, on)
}

// parseDirEntries reads ls -1Ap's or -1ApL's answer. Names ending in "/"
// are directories; the slash is dropped for display. Every entry shows,
// hidden ones included, sorted by name.
func parseDirEntries(result hc.ExecResult, err error) ([]pathEntry, error) {
	if err != nil {
		return nil, err
	}
	if result.TimedOut {
		return nil, errors.New("列出目录超时")
	}
	if result.Code == nil {
		return nil, errors.New("ls 未返回退出码")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return nil, fmt.Errorf("ls 退出 %d: %s", *result.Code, msg)
		}
		return nil, fmt.Errorf("ls 退出 %d", *result.Code)
	}

	entries := make([]pathEntry, 0, strings.Count(result.Stdout, "\n")+1)
	for _, line := range strings.Split(result.Stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		dir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if name == "" {
			continue
		}
		entries = append(entries, pathEntry{Name: name, Dir: dir})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// listPathDir lists one absolute directory on the target machine through
// hc, never through this process's filesystem.
//
// ls -p marks a real directory with a trailing slash but leaves a symlink
// to one unmarked, so a second listing follows links to tell the two
// apart. Following links also hides a symlink that points nowhere (BSD ls),
// so the plain listing is the one returned and the followed listing only
// upgrades entries it still shows; if following fails, the plain answer
// stands on its own.
func listPathDir(ctx context.Context, exec execCaller, on, path string) ([]pathEntry, error) {
	if err := checkPathDir(ctx, exec, on, path); err != nil {
		return nil, err
	}
	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:   on,
		Argv: []string{"ls", "-1Ap", "--", path},
	})
	entries, err := parseDirEntries(result, err)
	if err != nil {
		return nil, filesListingError(err)
	}

	// Only an entry ls left unmarked can be a symlink to a directory, so
	// an empty or all-directory listing needs no second run.
	unmarked := false
	for _, entry := range entries {
		if !entry.Dir {
			unmarked = true
			break
		}
	}
	if !unmarked {
		return entries, nil
	}

	result, err = exec.Exec(ctx, hc.ExecSpec{
		On:   on,
		Argv: []string{"ls", "-1ApL", "--", path},
	})
	followed, ferr := parseDirEntries(result, err)
	if ferr != nil {
		return entries, nil
	}
	dirs := make(map[string]struct{}, len(followed))
	for _, entry := range followed {
		if entry.Dir {
			dirs[entry.Name] = struct{}{}
		}
	}
	for i := range entries {
		if _, ok := dirs[entries[i].Name]; ok {
			entries[i].Dir = true
		}
	}
	return entries, nil
}

// checkPathDir proves path is a directory before its contents are listed.
// `ls` also succeeds and prints a regular file's name, so the listing alone
// says nothing about the operand's type. `test -d` is silent on success;
// unexpected output means the check did not run as a plain directory probe,
// so the answer is not trusted. When the operand is not a directory, ls is
// given a trailing separator so it names the reason: a file reports Not a
// directory, a missing path No such file or directory.
func checkPathDir(ctx context.Context, exec execCaller, on, path string) error {
	result, err := exec.Exec(ctx, hc.ExecSpec{On: on, Argv: []string{"test", "-d", path}})
	if err != nil {
		return err
	}
	switch {
	case result.TimedOut:
		return errors.New("检查目录超时")
	case result.Code == nil:
		return errors.New("test 未返回退出码")
	case strings.TrimSpace(result.Stdout) != "" || strings.TrimSpace(result.Stderr) != "":
		return errors.New("无法确认路径是目录")
	case *result.Code == 0:
		return nil
	}
	result, err = exec.Exec(ctx, hc.ExecSpec{On: on, Argv: []string{"ls", "-1Ap", "--", dirListingOperand(path)}})
	if err != nil {
		return err
	}
	if _, lerr := parseDirEntries(result, err); lerr != nil {
		return filesListingError(lerr)
	}
	return errors.New("路径不是目录")
}

// dirListingOperand adds the trailing separator that makes ls require a
// directory. The root already has one.
func dirListingOperand(path string) string {
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

// filesListingError names the common reasons ls cannot list a directory, so
// a path that does not exist or cannot be read says so plainly.
func filesListingError(err error) error {
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "no such file or directory"):
		return fmt.Errorf("路径不存在：%s", msg)
	case strings.Contains(lower, "permission denied"):
		return fmt.Errorf("没有访问权限：%s", msg)
	case strings.Contains(lower, "not a directory"):
		return fmt.Errorf("路径不是目录：%s", msg)
	}
	return err
}

// pickerMachineLabel names the picker's target the way the forms do:
// "local" for this machine, the machine name for a remote.
func pickerMachineLabel(on string) string {
	if on == "" {
		return "local"
	}
	return on
}

// localPickerStart is where a local file picker opens: the configured
// file's directory, or this process's home when there is no absolute
// value. It never requires hc, so a wrong hc path can still be corrected.
func localPickerStart(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && filepath.IsAbs(value) {
		clean := filepath.Clean(value)
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			return clean
		}
		return filepath.Dir(clean)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if clean, cerr := cleanHome(home); cerr == nil {
			return clean
		}
	}
	return string(filepath.Separator)
}

// rememberRecent records a used directory for its machine. The newest use
// moves to the front, and the list stays small enough to read at a glance.
func (p *pathPickerState) rememberRecent(on, path string) {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return
	}
	path = filepath.Clean(path)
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

// seedRecents teaches the picker the project directories on this machine,
// so the first open already offers somewhere useful without waiting for a
// confirm.
func (a *App) seedRecents(on string) {
	for _, project := range a.projects {
		if pathPickerOn(project.Machine) != on || project.Path == "" {
			continue
		}
		a.pathPicker.rememberRecent(on, project.Path)
	}
}

// recentKey is the identity recents are remembered under. A paired host is
// a host, never a machine name, so the same path on two targets stays two
// locations.
func (p *pathPickerState) recentKey() string {
	if p.hostID != "" {
		return "host:" + p.hostID
	}
	return p.on
}

// seedHostRecents teaches the picker the projects already bound to hostID.
func (a *App) seedHostRecents(hostID string) {
	for _, project := range a.projects {
		if project.Path == "" ||
			a.remoteProjectHostID(project.Machine, project.HostID) != hostID {
			continue
		}
		a.pathPicker.rememberRecent("host:"+hostID, project.Path)
	}
}

// listHostPathDir lists one absolute directory on a paired host through
// dir.list, never through this process's filesystem.
func listHostPathDir(ctx context.Context, caller projectHostCaller, path string) (string, []pathEntry, error) {
	var res remote.DirListResult
	if err := caller.Call(ctx, "dir.list", map[string]any{"path": path}, &res); err != nil {
		return "", nil, err
	}
	// The host already answers dirs first, then by name; re-sorting by name
	// here would lose that order.
	entries := make([]pathEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		if entry.Name == "" {
			continue
		}
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir})
	}
	return res.Path, entries, nil
}

// pickerOpenHostPath is pickerOpenPath for a paired host: the field's value
// is listed first, and the host's home is listed instead when that fails
// once, so a path from another machine does not strand the picker.
func pickerOpenHostPath(ctx context.Context, caller projectHostCaller, value string) (string, []pathEntry, error) {
	value = strings.TrimSpace(value)
	start, entries, err := listHostPathDir(ctx, caller, value)
	if err == nil || value == "" {
		return start, entries, err
	}
	home, entries, herr := listHostPathDir(ctx, caller, "")
	if herr != nil {
		return "", nil, herr
	}
	return home, entries, nil
}

// pickerOpenPath decides what the picker starts with. An absolute field
// value is listed first; when the target machine cannot list it (a path
// from another machine, for instance), the machine's home is listed
// instead, once. The field itself is never changed here.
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

// pickerChildPath is the path of name inside dir.
func pickerChildPath(dir, name string) string {
	return filepath.Join(dir, name)
}

// pickerParentPath is the parent of path; it equals path at the root.
func pickerParentPath(path string) string {
	return filepath.Dir(path)
}

func pickerCanGoUp(path string) bool {
	return path != "" && pickerParentPath(path) != path
}

// pathPickerValue is the field the picker will write on confirm.
func (a *App) pathPickerValue(field string) string {
	switch field {
	case pathPickerNewWorkerCwd:
		return a.newWorker.Cwd
	case pathPickerProjectPath:
		return a.projectForm.Path
	case pathPickerHCPath:
		return a.cfg.HCPath
	case pathPickerNodePath:
		return a.cfg.NodePath
	case pathPickerSidecarPath:
		return a.cfg.SidecarPath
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

// openPathPicker starts at the field's absolute value, or at the target
// machine's home when the field is empty. The first listing decides
// whether the starting directory is readable.
func (a *App) openPathPicker(field, on string) {
	p := &a.pathPicker
	p.open = true
	p.field = field
	p.mode = pathPickerModeFor(field)
	p.on = on
	p.hostID = ""
	p.seq++
	p.path = ""
	p.start = ""
	p.entries = nil
	p.err = ""
	p.fieldErr = ""
	p.picked = ""
	p.loading = true
	p.selected = -1
	p.scrollTop = true
	a.pathPickerRowsReset()

	value := strings.TrimSpace(a.pathPickerValue(field))
	if p.mode == pathPickerModeFile {
		a.openLocalFilePicker(value)
		return
	}
	if p.mode == pathPickerModeLocalDir {
		a.openLocalDirPicker(value)
		return
	}
	a.seedRecents(on)
	if value != "" && !filepath.IsAbs(value) {
		p.loading = false
		p.err = fmt.Sprintf("路径 %q 不是绝对路径", value)
		return
	}
	if value != "" {
		p.path = filepath.Clean(value)
	}

	client := a.hc
	if client == nil {
		p.loading = false
		p.err = "hc 未连接"
		return
	}

	seq := p.seq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()

		start, entries, err := pickerOpenPath(ctx, client, on, value)
		a.submit(func() {
			p := &a.pathPicker
			if !p.open || p.seq != seq {
				return
			}
			p.loading = false
			if err != nil {
				// Leaving path empty makes retry repeat the whole open,
				// including the home fallback.
				p.path = ""
				p.entries = nil
				p.err = err.Error()
				return
			}
			p.path, p.start = start, start
			p.err = ""
			p.entries = entries
		})
	}()
}

// openHostPathPicker opens the picker on a paired host. The field's
// absolute value is listed first; when the field is empty dir.list answers
// the host user's home, so this process's home is never substituted.
func (a *App) openHostPathPicker(field, hostID string) {
	p := &a.pathPicker
	p.open = true
	p.field = field
	p.mode = pathPickerModeDir
	p.on = ""
	p.hostID = strings.TrimSpace(hostID)
	p.seq++
	p.path = ""
	p.start = ""
	p.entries = nil
	p.err = ""
	p.fieldErr = ""
	p.picked = ""
	p.loading = true
	p.selected = -1
	p.scrollTop = true
	a.pathPickerRowsReset()

	a.ensureProjectHostLink(p.hostID)
	a.seedHostRecents(p.hostID)
	value := strings.TrimSpace(a.pathPickerValue(field))
	if value != "" && !filepath.IsAbs(value) {
		p.loading = false
		p.err = fmt.Sprintf("路径 %q 不是绝对路径", value)
		return
	}
	if value != "" {
		p.path = filepath.Clean(value)
	}
	a.loadHostPathPicker(value)
}

// loadHostPathPicker lists the current path on the picker's host. A link
// that is not online yet leaves the reason on screen; the link's own
// completion reloads the listing.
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
			p.err = "host 离线"
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		start, entries, err := pickerOpenHostPath(ctx, caller, value)
		a.submit(func() { a.applyPathListing(seq, start, entries, err) })
	}()
}

// openLocalFilePicker is the settings targets' open: this process lists
// the configured file's directory, with no hc round trip. The configured
// file is selected up front, so confirming an unchanged value stays one
// click.
func (a *App) openLocalFilePicker(value string) {
	p := &a.pathPicker
	p.on = ""
	p.hostID = ""
	a.seedRecents("")
	p.path = localPickerStart(value)
	if value != "" && !filepath.IsAbs(value) {
		p.fieldErr = fmt.Sprintf("路径 %q 不是绝对路径", value)
	} else if value != "" {
		p.picked = filepath.Clean(value)
	}
	seq, dir := p.seq, p.path
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyPathListing(seq, dir, entries, err) })
	}()
}

// openLocalDirPicker opens the same directory listing without hc: the
// GitHub repos folder is on this Mac, and the picker itself only reads it.
func (a *App) openLocalDirPicker(value string) {
	p := &a.pathPicker
	p.on = ""
	a.seedRecents("")
	p.path = localDirPickerStart(value)
	if value != "" && !filepath.IsAbs(value) {
		p.fieldErr = fmt.Sprintf("路径 %q 不是绝对路径", value)
	}
	seq, dir := p.seq, p.path
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyPathListing(seq, dir, entries, err) })
	}()
}

// localDirPickerStart prefers the configured directory, then this
// process's home, then the root.
func localDirPickerStart(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && filepath.IsAbs(value) {
		clean := filepath.Clean(value)
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			return clean
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if clean, cerr := cleanHome(home); cerr == nil {
			return clean
		}
	}
	return string(filepath.Separator)
}

// pathPickerRowsReset forgets the rows joined for the previous listing, so
// a reused picker state never paints another directory for one frame.
func (a *App) pathPickerRowsReset() {
	a.pathPicker.rows = nil
}

// enterPathPickerDir moves into one child and lists it. The path changes
// at once so the header shows where the person is going.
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

// pathPickerUp moves to the parent; at the root it does nothing.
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

// loadPathPicker lists the current path again. A newer request makes an
// older listing land harmlessly.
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
	if path == "" || !filepath.IsAbs(path) {
		p.loading = false
		p.err = fmt.Sprintf("路径 %q 不是绝对路径", path)
		return
	}
	if p.mode == pathPickerModeFile || p.mode == pathPickerModeLocalDir {
		go func() {
			entries, err := readLocalDir(path)
			a.submit(func() { a.applyPathListing(seq, path, entries, err) })
		}()
		return
	}
	if p.hostID != "" {
		a.loadHostPathPicker(path)
		return
	}
	client := a.hc
	if client == nil {
		p.loading = false
		p.err = "hc 未连接"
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

// retryPathPicker repeats the last step. With no path yet the failure was
// the home lookup, so the whole open runs again; otherwise the current
// directory is listed again.
func (a *App) retryPathPicker() {
	p := &a.pathPicker
	if p.hostID != "" {
		// A host that was offline is dialed again on an explicit retry.
		a.retryProjectHostLink(p.hostID)
		if p.path == "" {
			a.openHostPathPicker(p.field, p.hostID)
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

// applyPathListing installs one listing unless the person has moved on or
// closed the picker.
func (a *App) applyPathListing(seq uint64, path string, entries []pathEntry, err error) {
	p := &a.pathPicker
	if !p.open || p.seq != seq {
		return
	}
	// The listing changed even though its request's seq did not, so the
	// rows cached from the previous one must not outlive it.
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

// pathPickerConfirmReason says why the confirm glyph is disabled. The
// reason is drawn beside it, so a disabled control never leaves the why
// to a tooltip.
func (a *App) pathPickerConfirmReason() string {
	p := &a.pathPicker
	switch {
	case p.loading:
		return "正在读取目录"
	case p.fieldErr != "":
		return "先修正所选的路径"
	case p.err != "":
		if p.hostID != "" {
			if reason := a.projectHostActionReason(p.hostID); reason != "" {
				return reason
			}
		}
		return "路径不可用，先重试读取"
	case p.mode == pathPickerModeFile && p.picked == "":
		return "选择一个文件后可确认"
	case p.path == "":
		return "路径不能为空"
	case !filepath.IsAbs(p.path):
		return "路径必须是绝对路径"
	}
	return ""
}

// confirmPathPicker writes the current absolute path back to the field
// and closes. A failed listing or a path that is not absolute is never
// confirmed. A settings file is validated first; a refused file leaves
// the picker open with the reason in place instead of a toast.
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
			p.fieldErr = "路径不可用"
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
	if p.path == "" || !filepath.IsAbs(p.path) {
		return
	}
	a.setPathPickerValue(p.field, p.path)
	p.rememberRecent(p.recentKey(), p.path)
	p.open = false
	a.releaseProjectHostLinkIfUnused()
}

// pathField draws a path the person may not type: a leading glyph, a
// read-only display whose tooltip carries the whole path, and the browse
// button that opens the chooser.
func (a *App) pathField(c *ui.Context, field, label, machine string, value *string) ui.Element {
	t := c.Theme()
	row := ui.Row(c).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		ui.Icon(c, iconFolder).FontSize(12).TextColor(t.TextMuted).Width(16)
		input := ui.TextInput(c, value).Label(label).ReadOnly(true).FontSize(textSize(textInterface, 0)).MinWidth(0).Grow(1)
		if path := strings.TrimSpace(*value); path != "" {
			input.Tooltip(path)
		}
		browseDisabled := a.hc == nil && pathPickerModeFor(field) == pathPickerModeDir
		iconButton(c, iconFolder, "browse "+label, "选择目录", browseDisabled, func() {
			a.openPathPicker(field, pathPickerOn(machine))
		})
	})
	return row
}

// pathPickerIsSettingsField reports whether the picker is serving the
// settings modal. That modal is drawn after the global picker call, so a
// settings picker is drawn at the end of settingsView instead; otherwise
// the settings dialog would cover its own chooser.
func (a *App) pathPickerIsSettingsField() bool {
	return a.settingsOpen && pathPickerTarget(a.pathPicker.field) != ""
}

// pathPickerView keeps locations and navigation on the same target machine.
func (a *App) pathPickerView(c *ui.Context) {
	if a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker(c)
}

// pathPickerInSettings draws the settings file chooser after the settings
// dialog, so it is the modal on top.
func (a *App) pathPickerInSettings(c *ui.Context) {
	if !a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker(c)
}

// pathPickerSummary names the picker's target the way the project
// surfaces do: a paired host with its state, or the machine as the forms
// show it. A host is never called local.
func (a *App) pathPickerSummary() string {
	p := &a.pathPicker
	if p.hostID != "" {
		label, _, _ := projectHostSummary(p.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return label
	}
	return a.machineSummary(p.on)
}

// closePathPicker closes the picker and drops the host connection once no
// project surface still names its host.
func (a *App) closePathPicker() {
	a.pathPicker.open = false
	a.releaseProjectHostLinkIfUnused()
}

func (a *App) drawPathPicker(c *ui.Context) {
	dialogPanel(c, &a.pathPicker.open, "path picker dialog", 420, func(width, height float32) {
		t, p := c.Theme(), &a.pathPicker
		dialogHeader(c, iconFolder, "选择路径", a.pathPickerSummary(), "close path picker",
			a.closePathPicker)
		if width < 560 {
			ui.ScrollHorizontal(c).Height(34).FillWidth().Shrink(0).Children(func() {
				ui.Row(c).Gap(4).Children(func() { a.pathPickerLocations(c) })
			})
			ui.Column(c).Grow(1).MinHeight(0).Gap(10).Children(func() {
				a.pathPickerNavigation(c)
				a.pathPickerDirectory(c)
			})
		} else {
			ui.Row(c).Grow(1).MinHeight(0).Gap(18).Children(func() {
				ui.Scroll(c).Width(150).Shrink(0).FillHeight().Padding(0, 14, 0, 0).
					BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
					ui.Column(c).Gap(4).FillWidth().Children(func() { a.pathPickerLocations(c) })
				})
				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Gap(10).Children(func() {
					a.pathPickerNavigation(c)
					a.pathPickerDirectory(c)
				})
			})
		}
		dialogRule(c)
		if p.mode == pathPickerModeFile && p.picked != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, iconFile).FontSize(12).TextColor(t.TextMuted)
				ui.Text(c, "已选择").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, p.picked).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).
					SingleLine().MinWidth(0).Grow(1).Label("picker selected file").Tooltip(p.picked)
			})
		}
		errText := p.fieldErr
		if errText == "" {
			errText = p.err
		}
		inlineFieldError(c, "path picker error", errText)
		reason := a.pathPickerConfirmReason()
		refreshDisabled := p.loading ||
			(p.mode != pathPickerModeFile && p.hostID == "" && a.hc == nil)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, iconFolder).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, p.path).FontSize(textSize(textCode, 0)).Font("monospace").SingleLine().MinWidth(0).Grow(1).
				Label("confirm path value").Tooltip(a.pathPickerSummary() + ":" + p.path)
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Shrink(0).
					Label("path picker reason").Tooltip(reason)
			}
			iconButton(c, iconRefresh, "refresh path picker", "刷新", refreshDisabled, a.retryPathPicker)
			iconButton(c, iconCheck, "choose path", "选择 "+a.pathPickerSummary()+":"+p.pickedOrPath(),
				reason != "", a.confirmPathPicker)
		})
	})
}

// pickedOrPath is what confirm will write, for the button's tooltip.
func (p *pathPickerState) pickedOrPath() string {
	if p.mode == pathPickerModeFile && p.picked != "" {
		return p.picked
	}
	return p.path
}

func (a *App) navigatePathPicker(path string) {
	if path == "" || !filepath.IsAbs(path) {
		return
	}
	p := &a.pathPicker
	p.path, p.selected, p.scrollTop = filepath.Clean(path), -1, true
	p.fieldErr = ""
	a.loadPathPicker()
}

func (a *App) pathPickerLocations(c *ui.Context) {
	p := &a.pathPicker
	// Use only paths already known on this machine, never the local process's home.
	start := p.start
	if start == "" {
		start = p.path
	}
	locations := []string{"/"}
	if filepath.IsAbs(start) && start != "/" {
		if parent := filepath.Dir(start); parent != "/" {
			locations = append(locations, parent)
		}
		locations = append(locations, start)
	}
	seen := make(map[string]bool, len(locations))
	for _, path := range locations {
		if seen[path] {
			continue
		}
		seen[path] = true
		a.pathPickerLocationRow(c, path, "location ")
	}
	recent := 0
	for _, entry := range p.recent {
		if entry.on != p.recentKey() || seen[entry.path] {
			continue
		}
		if recent == 0 {
			ui.Text(c, "最近").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(c.Theme().TextMuted).
				Padding(8, 4, 2, 4).Label("recent paths")
		}
		seen[entry.path] = true
		recent++
		a.pathPickerLocationRow(c, entry.path, "recent location ")
	}
}

// pathPickerLocationRow is one shortcut in the picker's location rail.
func (a *App) pathPickerLocationRow(c *ui.Context, path, label string) {
	p := &a.pathPicker
	b := ui.ButtonBase(c.Key(label + path)).FillWidth().MinWidth(0).Justify(ui.Start).
		Padding(8).Gap(8).Radius(5).Label(label + path).
		Tooltip(a.pathPickerSummary() + ":" + path).Children(func() {
		ui.Icon(c, iconFolder).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Text(c, filepath.Base(path)).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
	})
	if path == p.path || b.Hovered() {
		b.Background(c.Theme().SurfaceHover)
	}
	if b.Clicked() {
		a.navigatePathPicker(path)
	}
}

func (a *App) pathPickerNavigation(c *ui.Context) {
	p := &a.pathPicker
	ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Height(28).Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				parts := strings.Split(strings.Trim(p.path, "/"), "/")
				paths := []string{"/"}
				if p.path != "" && p.path != "/" {
					for i := range parts {
						paths = append(paths, "/"+strings.Join(parts[:i+1], "/"))
					}
				}
				for _, path := range paths {
					b := ui.ButtonBase(c.Key(path)).Padding(4, 5).Radius(4).
						Label("breadcrumb " + path).Tooltip(path).Disabled(p.path == "").Children(func() {
						ui.Text(c, filepath.Base(path)).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).SingleLine()
					})
					if b.Clicked() {
						a.navigatePathPicker(path)
					}
				}
			})
		})
		iconButton(c, iconUp, "parent directory", "进入上级目录", !pickerCanGoUp(p.path), a.pathPickerUp)
	})
}

func (a *App) pathPickerDirectory(c *ui.Context) {
	t, p := c.Theme(), &a.pathPicker
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Label("picker directory").Children(func() {
		switch {
		case p.loading:
			a.spinner(c, "path-picker", t.TextMuted)
		case p.err != "":
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).Gap(8).FillWidth().Children(func() {
					ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
					ui.Text(c, "目录不可读取").FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						FillWidth().Label("path picker listing failed")
					iconButton(c, iconRefresh, "retry listing", "重试", false, a.retryPathPicker)
				})
			})
		default:
			rows := a.pathPickerRows()
			p.list.Key = func(i int) any { return rows[i].path }
			if p.list.Selected == nil {
				p.selected = -1
				p.list.Selected = &p.selected
			}
			if p.scrollTop {
				p.list.ScrollTo(0, ui.Start)
				p.scrollTop = false
			}
			p.builtRows = 0
			rowTheme := *t
			rowTheme.Accent = t.TextMuted
			ui.Themed(c, sidebarAppearance(t)).Grow(1).MinHeight(0).FillWidth().Background(t.Background).Children(func() {
				list := ui.List(c, &p.list, len(rows), func(i int) {
					p.builtRows++
					row := rows[i]
					selected := p.mode == pathPickerModeFile && i == p.selected && !row.dir && !row.up
					ui.Themed(c, &rowTheme).FillWidth().Background(ui.Transparent).Children(func() {
						pathEntryRow(c, row.name, row.dir, row.enabled, selected)
					})
				}).Grow(1).MinHeight(0).FillWidth().Gap(5)
				if p.mode == pathPickerModeFile {
					// The List owns the choice; a selected file is what the
					// footer confirms. A directory row clears it, because the
					// next listing shows another place.
					if i := p.selected; i >= 0 && i < len(rows) {
						if row := rows[i]; row.up || row.dir {
							if p.picked != "" {
								p.picked, p.fieldErr = "", ""
							}
						} else if p.picked != row.path {
							p.picked, p.fieldErr = row.path, ""
						}
					}
				}
				if list.Submitted() {
					if i := p.selected; i >= 0 && i < len(rows) {
						switch row := rows[i]; {
						case row.up:
							a.pathPickerUp()
						case row.dir:
							a.enterPathPickerDir(row.name)
						case p.mode == pathPickerModeFile:
							p.picked = row.path
							p.fieldErr = ""
						}
					}
				}
			})
		}
	})
}

// pathPickerRow is one row of the picker's list. path is what the row
// stands for, the child's absolute path or the parent's for "..", which
// the List keys its rows by.
type pathPickerRow struct {
	name    string
	dir     bool
	up      bool
	enabled bool
	path    string
}

// pathPickerRows is ".." followed by the listing. The root keeps its ".."
// row, muted, as it always showed it. The rows are plain data, built once
// per listing; the List builds only those in view.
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

// pathEntryRow draws one entry of the Files list or the path picker. The
// List chooses the row and reports the submit; the row only shows the
// entry, so a click selects it and a double click or Enter acts on it.
func pathEntryRow(c *ui.Context, name string, dir, enabled, selected bool) {
	t := c.Theme()
	ic := iconFile
	color := t.TextMuted
	if dir {
		ic = iconFolder
		color = t.Accent
	}
	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.Start).
		Padding(3, 6).Gap(8).Label("path entry " + name).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		text := ui.Text(c, name).FontSize(textSize(textInterface, 0)).SingleLine()
		if selected {
			text.TextColor(t.Accent)
		}
	})
	if !enabled {
		row.Opacity(0.45)
	}
}
