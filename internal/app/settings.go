package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"jijm/internal/claude"
	githubpkg "jijm/internal/github"
	"jijm/internal/hc"
	"jijm/internal/i18n"
)

// findHCPath, findClaudePath and findGitHubPath are the autodetect probes
// with test seams: detect and reset use them and never read a configured path.
var (
	findHCPath     = hc.FindPath
	findClaudePath = func() string { p, _ := claude.Find(); return p }
	findGitHubPath = func() string { p, _ := githubpkg.FindGH(""); return p }
)

// The read-only path fields and their picker's target.
const (
	pathTargetHC          = "hc"
	pathTargetClaude      = "claude"
	pathTargetGitHub      = "github"
	pathTargetGitHubRepos = "github-repos"
)

var (
	settingsModelOptions = []string{"default", "haiku", "sonnet", "opus", "custom"}
	settingsThemeOptions = []string{"system", "light", "dark"}
)

// settingsFormState is the modal's editing state, owned by the UI thread.
// cfg holds the values that are actually applied and saved; the form only
// holds what the person is choosing.
type settingsFormState struct {
	modelChoice string
	// modelCustom is the draft model id the field is editing. It becomes
	// the applied model only when the field is submitted or loses the
	// focus: a half-typed id must never restart the idle sidecars.
	modelCustom string
	// modelFocused is whether the custom field held the focus on the last
	// frame; the first frame without it is the blur that commits.
	modelFocused bool
	// modelErr is why the last custom id was refused. The modal stays open
	// and the applied model is untouched while it shows.
	modelErr       string
	theme          string
	language       string
	textSizeDrafts [4]string
	textSizeFocus  [4]bool
	notifications  bool
	barkInput      string
	barkErr        string
	barkStatus     string
	barkFocused    bool
	barkTesting    bool
	barkCompletion bool
	picker         filePickerState
	// mobilePort is the port field's draft; mobileErr is the last listen or
	// validation failure shown under the mobile section. mobilePortFocused
	// tells the frame the field lost the focus, which commits the draft
	// like every other field; openLastFrame lets the frame after a close
	// commit a draft the close button did not see.
	mobilePort         string
	mobileErr          string
	mobilePortFocused  bool
	mobileRelayURL     string
	mobileRelayErr     string
	mobileRelayFocused bool
	relayResetOpen     bool
	// mobileOffConfirm is the 移动端 switch's pending off confirmation. The
	// listener keeps running until the person accepts the warning.
	mobileOffConfirm bool
	// hosts is the 远端 host section's add/remove state.
	hosts settingsHostsForm
	// section is the page shown in the content frame.
	section       settingsSection
	openLastFrame bool
}

// filePickerState is the local executable chooser. Every path is chosen
// with the pointer; the field it writes is read-only.
type filePickerState struct {
	// target is the settings field the chosen file writes: hc, node or
	// sidecar.
	target string
	open   bool
	// linked means the shared path picker is drawing this choice; the
	// fields below mirror its state for callers that still read the old
	// local chooser's state. An unlinked picker is the local fallback the
	// tests drive directly.
	linked   bool
	dir      string
	entries  []pathEntry
	selected string
	err      string
	// loading is a listing on its way; seq drops one that finishes after
	// the person moved elsewhere or closed the chooser.
	loading bool
	seq     uint64
	// filePickerViewState holds list, the entries' place and choice, so a huge
	// directory builds only the rows in view.
	filePickerViewState
	selectedRow int
	scrollTop   bool
	// builtRows counts the rows the List built in the last frame, so a
	// test can prove a huge directory is not built whole.
	builtRows int
}

// openSettings shows the modal with the form filled from the live config.
func (a *App) openSettings() {
	a.retractWorkbenchPeek()
	if a.settingsOpen {
		a.leaveProjectSettings()
	}
	a.settingsOpen = true
	a.closeArchive()
	f := &a.settingsForm
	f.section = settingsSectionAppearance
	f.modelChoice, f.modelCustom = modelSelection(a.cfg.Model)
	f.modelFocused = false
	f.modelErr = ""
	f.theme = a.cfg.themePreference()
	f.language = a.cfg.languagePreference()
	for _, category := range []textCategory{textInterface, textBody, textCode, textTerminal} {
		f.textSizeDrafts[category] = formatTextSize(textSizeWith(a.cfg.Sizes, category, 0))
		f.textSizeFocus[category] = false
	}
	f.notifications = a.cfg.notificationsEnabled()
	f.barkInput = barkInputValue(a.cfg.Bark)
	f.barkErr = ""
	f.barkStatus = ""
	f.barkFocused = false
	f.barkTesting = false
	f.barkCompletion = a.cfg.Bark == nil || a.cfg.Bark.CompletionEnabled()
	f.picker = filePickerState{}
	f.mobilePort = strconv.Itoa(a.mobile.Port)
	f.mobileErr = ""
	f.mobilePortFocused = false
	f.mobileRelayURL = a.mobile.Relay.URL
	f.mobileRelayErr = ""
	f.mobileRelayFocused = false
	f.relayResetOpen = false
	a.resetSettingsHostsForm()
	f.openLastFrame = true
	a.refreshNotificationStatus()
	a.refreshLocalMobile()
	a.focusWorkbenchSettings()
}

// modelSelection turns a stored model id into the Select's choice and
// the custom field. An unknown id is "custom".
func modelSelection(model string) (choice, custom string) {
	switch model {
	case "":
		return "default", ""
	case "haiku", "sonnet", "opus":
		return model, ""
	default:
		return "custom", model
	}
}

// modelFromForm is the id to save: empty means the CLI's own default.
func modelFromForm(choice, custom string) string {
	switch choice {
	case "default":
		return ""
	case "haiku", "sonnet", "opus":
		return choice
	case "custom":
		return strings.TrimSpace(custom)
	}
	return ""
}

// validateModelID rejects a custom id the CLI cannot use: none at all, one
// with whitespace in it, or one carrying a control character.
func validateModelID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("模型 id 不能为空")
	}
	for _, r := range id {
		switch {
		case unicode.IsControl(r):
			return errors.New("模型 id 不能包含控制字符")
		case unicode.IsSpace(r):
			return errors.New("模型 id 不能包含空格")
		}
	}
	return nil
}

// applySettingsModel saves a model choice and replaces idle sidecars so
// the next turn uses it. A running turn keeps its model until turn_end. A
// custom id is validated first: an unusable one is refused with the reason
// left for the view to show, and neither the applied model nor any sidecar
// changes.
func (a *App) applySettingsModel() bool {
	f := &a.settingsForm
	if f.modelChoice == "custom" {
		id := strings.TrimSpace(f.modelCustom)
		if err := validateModelID(id); err != nil {
			f.modelErr = err.Error()
			return false
		}
		f.modelCustom = id
	}
	f.modelErr = ""
	model := modelFromForm(f.modelChoice, f.modelCustom)
	if model == a.cfg.Model {
		return true
	}
	a.cfg.Model = model
	queueSettings(func(s *settingsState) { s.Model = model })
	a.syncAllChatModels()
	return true
}

// onModelChoiceChanged handles the model Select. A concrete option is an
// explicit commit. "custom" only reveals the id field: a custom id is
// committed by that field (Enter, blur or the check glyph), never by the
// mere choice, whose draft is empty and would otherwise clear the model
// and restart every idle sidecar with the CLI default.
func (a *App) onModelChoiceChanged() {
	f := &a.settingsForm
	f.modelFocused = false
	f.modelErr = ""
	if f.modelChoice != "custom" {
		a.applySettingsModel()
	}
}

// modelChoiceApplied reports whether the form holds the model that is in
// force, so the apply glyph can say so. An invalid custom draft is never
// "applied", even when it trims to the current id.
func (a *App) modelChoiceApplied() bool {
	f := &a.settingsForm
	if f.modelChoice == "custom" && validateModelID(f.modelCustom) != nil {
		return false
	}
	return modelFromForm(f.modelChoice, f.modelCustom) == a.cfg.Model
}

// applySettingsTheme saves the theme choice; the next frame paints it.
func (a *App) applySettingsTheme() {
	theme := a.settingsForm.theme
	if theme == "system" {
		theme = ""
	}
	if theme == a.cfg.Theme {
		return
	}
	a.cfg.Theme = theme
	queueSettings(func(s *settingsState) { s.Theme = theme })
}

// applySettingsLanguage saves the language choice and updates the active locale.
func (a *App) applySettingsLanguage() {
	lang := a.settingsForm.language
	if lang == "system" {
		lang = ""
	}
	if lang == a.cfg.Language {
		return
	}
	a.cfg.Language = lang
	i18n.Set(i18n.Resolve(lang))
	queueSettings(func(s *settingsState) { s.Language = lang })
}

// applySettingsNotifications saves the switch. The value is a pointer so
// that off is written and a missing field keeps meaning on.
func (a *App) applySettingsNotifications() {
	on := a.settingsForm.notifications
	if on == a.cfg.notificationsEnabled() {
		return
	}
	a.cfg.Notifications = &on
	queueSettings(func(s *settingsState) { s.Notifications = &on })
	a.notificationPreferenceChanged()
}

// closeSettings closes the modal after committing the port draft. An
// invalid draft keeps the form open with its reason instead of losing the
// change.
func (a *App) closeSettings() {
	if !a.settingsOpen {
		return
	}
	if !a.commitMobilePortDraft() || !a.commitMobileRelayURLDraft() {
		err := a.settingsForm.mobileErr
		if err == "" {
			err = a.settingsForm.mobileRelayErr
		}
		a.notify(err, true)
		return
	}
	a.settingsOpen = false
	if tab, ok := a.activeWorkbenchTab(); ok {
		tab.settings = false
		a.workbenchTabs[a.workbenchActiveTab] = tab
	}
	a.leaveProjectSettings()
	a.syncActiveWorkbenchTab()
}

// commitMobilePortDraft applies the port field when it differs from the
// live port. It reports whether nothing is left to apply.
func (a *App) commitMobilePortDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		return true
	}
	a.applyMobilePort()
	return f.mobileErr == ""
}

// commitMobileRelayURLDraft applies the relay URL field on close or blur.
func (a *App) commitMobileRelayURLDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobileRelayURL) == a.mobile.Relay.URL {
		return true
	}
	a.applyMobileRelayURL()
	return f.mobileRelayErr == ""
}

// settingsOverlayOpen reports whether a modal or picker owns Escape above
// the settings frame. Escape must close that overlay first.
func (a *App) settingsOverlayOpen() bool {
	return a.pathPicker.open || a.settingsForm.picker.open ||
		a.mobilePairing.open || a.renameDialog.open || a.confirmDialog.open ||
		a.worker.send.open || a.imagePreview.open || a.settingsForm.hosts.addOpen ||
		a.settingsForm.hosts.removeHostID != "" || a.templateModalOpen
}

func (a *App) closeSettingsFromEscape() {
	if !a.settingsOpen || a.settingsOverlayOpen() {
		return
	}
	a.closeSettings()
}

// mobileRelayError is the tooltip behind a failed relay row.
func (a *App) mobileRelayError() string {
	return a.localMobile.state.RelayError
}

// applyMobilePort parses the port field and applies it. The error stays in
// the form so the settings row can explain a refusal. A draft equal to the
// live port is already applied and does not restart the listener.
func (a *App) applyMobilePort() {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		f.mobileErr = ""
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(f.mobilePort))
	if err != nil {
		f.mobileErr = "端口必须是数字"
		return
	}
	if err := a.setMobilePort(port); err != nil {
		f.mobileErr = err.Error()
		return
	}
	f.mobileErr = ""
}

// applyMobileRelayURL parses the relay URL field and saves it. An invalid
// draft stays in the form so the row can explain the refusal.
func (a *App) applyMobileRelayURL() {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobileRelayURL) == a.mobile.Relay.URL {
		f.mobileRelayErr = ""
		return
	}
	if err := a.setMobileRelayURL(f.mobileRelayURL); err != nil {
		f.mobileRelayErr = err.Error()
		return
	}
	f.mobileRelayErr = ""
}

// validatePathTarget checks one settings file before it is written. The
// path picker uses it to keep a refused choice in place with a reason
// instead of a toast that outlives the row.
func validatePathTarget(target, path string) error {
	switch target {
	case pathTargetClaude:
		return validateExecutablePath("claude", path)
	case pathTargetGitHub:
		return validateExecutablePath("gh", path)
	case pathTargetGitHubRepos:
		return validateGitHubReposPath(path)
	default:
		return validateHCPath(path)
	}
}

// validateGitHubReposPath requires a directory: the panel scans its
// immediate children for .git.
func validateGitHubReposPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("GitHub 仓库文件夹不可用：%v", err)
	}
	if !info.IsDir() {
		return errors.New("GitHub 仓库路径不是文件夹")
	}
	return nil
}

// syncSettingsPickerMirror keeps the linked local chooser state in step
// with the shared picker, including a close from Escape or the backdrop.
func (a *App) syncSettingsPickerMirror() {
	m := &a.settingsForm.picker
	if !m.linked {
		return
	}
	if !a.settingsOpen || !a.pathPicker.open {
		m.open = false
		m.linked = false
		m.selected = ""
		m.err = ""
		return
	}
	m.open = true
	m.dir = a.pathPicker.path
	m.selected = a.pathPicker.picked
	m.err = a.pathPicker.fieldErr
}

// clearSettingsPickerMirror closes the old chooser state after the shared
// picker applied a settings file.
func (a *App) clearSettingsPickerMirror() {
	m := &a.settingsForm.picker
	if !m.linked {
		return
	}
	m.open = false
	m.linked = false
	m.selected = ""
	m.err = ""
}

// openHCFilePicker opens the local chooser for the hc executable.
func (a *App) openHCFilePicker() {
	a.openFilePicker(pathTargetHC)
}

// openFilePicker starts in the current value's directory, or the home
// directory when there is no usable value.
func (a *App) openFilePicker(target string) {
	start := ""
	if path := strings.TrimSpace(a.pathValue(target)); path != "" && filepath.IsAbs(path) {
		start = filepath.Dir(path)
	}
	if start == "" {
		if home, err := os.UserHomeDir(); err == nil {
			start = home
		}
	}
	if start == "" {
		start = string(filepath.Separator)
	}
	p := &a.settingsForm.picker
	p.target = target
	p.open = true
	p.linked = false
	p.dir = start
	p.entries = nil
	p.selected = ""
	p.err = ""
	p.selectedRow = -1
	p.scrollTop = true
	p.initList(&p.selectedRow)
	a.requestFilePickerListing()
}

// requestFilePickerListing lists the current directory off the UI thread:
// a large or slow directory must not freeze the frame. The result lands on
// the UI thread, unless the person moved elsewhere first.
func (a *App) requestFilePickerListing() {
	p := &a.settingsForm.picker
	p.seq++
	seq, dir := p.seq, p.dir
	p.loading = true
	p.err = ""
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyFilePickerListing(seq, entries, err) })
	}()
}

// applyFilePickerListing installs one listing unless the chooser closed or
// moved on since it was asked for.
func (a *App) applyFilePickerListing(seq uint64, entries []pathEntry, err error) {
	p := &a.settingsForm.picker
	if !p.open || p.seq != seq {
		return
	}
	p.loading = false
	if err != nil {
		p.entries = nil
		p.err = fmt.Sprintf("读取目录失败：%v", err)
		return
	}
	p.err = ""
	p.entries = entries
}

// loadFilePicker lists the current directory on this thread and installs
// it at once. The views never call it: they go through
// requestFilePickerListing. It stays the seam tests use to fill the
// chooser without a frame.
func (a *App) loadFilePicker() {
	p := &a.settingsForm.picker
	p.seq++
	entries, err := readLocalDir(p.dir)
	a.applyFilePickerListing(p.seq, entries, err)
}

// loadHCFilePicker is the hc-named alias older tests use.
func (a *App) loadHCFilePicker() { a.loadFilePicker() }

// readLocalDir reads one directory: directories can be entered, files are
// offered for selection. Directories sort first, then by name.
func readLocalDir(dir string) ([]pathEntry, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]pathEntry, 0, len(ents))
	for _, e := range ents {
		name := e.Name()
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil {
				isDir = info.IsDir()
			}
		}
		out = append(out, pathEntry{Name: name, Dir: isDir})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (a *App) filePickerEnter(name string) {
	p := &a.settingsForm.picker
	p.dir = filepath.Join(p.dir, name)
	p.selected = ""
	p.selectedRow = -1
	p.scrollTop = true
	a.requestFilePickerListing()
}

func (a *App) filePickerUp() {
	p := &a.settingsForm.picker
	parent := filepath.Dir(p.dir)
	if parent == p.dir {
		return
	}
	p.dir = parent
	p.selected = ""
	p.selectedRow = -1
	p.scrollTop = true
	a.requestFilePickerListing()
}

func (a *App) filePickerSelect(name string) {
	p := &a.settingsForm.picker
	p.selected = filepath.Join(p.dir, name)
}

// confirmFilePicker applies the chosen file to the picker's target and
// closes only on success; an unusable choice keeps the chooser open for
// another try.
func (a *App) confirmFilePicker() {
	p := &a.settingsForm.picker
	if !p.open || p.selected == "" {
		return
	}
	if !a.applyPath(p.target, p.selected) {
		return
	}
	p.open = false
}

// confirmHCFilePicker is the hc-named alias older tests use.
func (a *App) confirmHCFilePicker() { a.confirmFilePicker() }

// pathValue is the configured value of one target, or "" for autodetect.
func (a *App) pathValue(target string) string {
	switch target {
	case pathTargetClaude:
		return a.cfg.ClaudePath
	case pathTargetGitHub:
		return a.cfg.GitHubPath
	case pathTargetGitHubRepos:
		return a.cfg.GitHubReposDir
	default:
		return a.cfg.HCPath
	}
}

// setPathValue writes one target's configured value.
func (a *App) setPathValue(target, path string) {
	switch target {
	case pathTargetClaude:
		a.cfg.ClaudePath = path
	case pathTargetGitHub:
		a.cfg.GitHubPath = path
	case pathTargetGitHubRepos:
		a.cfg.GitHubReposDir = path
	default:
		a.cfg.HCPath = path
	}
}

// pathName is the target's name in messages.
func pathName(target string) string {
	switch target {
	case pathTargetClaude:
		return "claude"
	case pathTargetGitHub:
		return "gh"
	case pathTargetGitHubRepos:
		return "GitHub 仓库文件夹"
	case "gh":
		return "gh"
	case "repos":
		return "仓库"
	default:
		return "hc"
	}
}

// autodetectPath probes for one target without reading a configured path.
func autodetectPath(target string) string {
	switch target {
	case pathTargetClaude:
		return findClaudePath()
	case pathTargetGitHub:
		return findGitHubPath()
	case pathTargetGitHubRepos:
		return defaultGitHubReposDir()
	default:
		return findHCPath()
	}
}

// defaultGitHubReposDir is the folder the panel scans when nothing is
// configured: ~/Develop.
func defaultGitHubReposDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Develop")
}

// validateExecutablePath requires a regular executable file. A directory or
// a non-executable file cannot be run.
func validateExecutablePath(name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s 路径不可用：%v", name, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 路径是目录，需要可执行文件", name)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s 路径不可执行：%s", name, path)
	}
	return nil
}

// validateHCPath requires a regular executable file. A directory or a
// non-executable file cannot be run as hc.
func validateHCPath(path string) error {
	return validateExecutablePath("hc", path)
}

// applyHCPath saves a chosen hc executable and reconnects at once. It
// reports whether the path was accepted.
func (a *App) applyHCPath(path string) bool {
	return a.applyPath(pathTargetHC, path)
}

// applyPath saves one chosen path. hc reconnects at once; claude CLI already
// has running child processes, so it says a restart is needed.
func (a *App) applyPath(target, path string) bool {
	path = filepath.Clean(path)
	switch target {
	case pathTargetClaude:
		if err := validateExecutablePath("claude", path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.ClaudePath = path
		queueSettings(func(s *settingsState) { s.ClaudePath = path })
		a.notify("claude 路径已保存，重启 jijm 后生效", false)
		return true
	case pathTargetGitHub:
		if err := validateExecutablePath("gh", path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.GitHubPath = path
		a.github.ghErr = ""
		a.github.cache = nil
		queueSettings(func(s *settingsState) { s.GitHubPath = path })
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHub(true)
		}
		return true
	case pathTargetGitHubRepos:
		if err := validateGitHubReposPath(path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.GitHubReposDir = path
		a.github.reposLoaded = false
		a.github.selected = githubpkg.Repo{}
		a.github.data = githubData{}
		queueSettings(func(s *settingsState) { s.GitHubReposDir = path })
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHubRepos()
		}
		return true
	default:
		if err := validateHCPath(path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.HCPath = path
		a.hcPath = path
		queueSettings(func(s *settingsState) { s.HCPath = path })
		a.reconnectHC()
		return true
	}
}

// detectHCPath fills the field with the hc found by autodetect.
func (a *App) detectHCPath() { a.detectPath(pathTargetHC) }

// detectPath fills one field with the path autodetect finds. It never reads
// the configured path, so it can recover from a wrong value.
func (a *App) detectPath(target string) {
	path := autodetectPath(target)
	if path == "" {
		a.notify(fmt.Sprintf("未找到 %s：已搜索 JIJM_%s、PATH 与常见安装目录；请在设置里指定 %s 路径",
			pathName(target), strings.ToUpper(pathName(target)), pathName(target)), true)
		return
	}
	a.applyPath(target, path)
}

// resetHCPath goes back to autodetect, both on disk and now.
func (a *App) resetHCPath() { a.resetPath(pathTargetHC) }

// resetPath clears one configured path, including what is on disk.
func (a *App) resetPath(target string) {
	a.setPathValue(target, "")
	switch target {
	case pathTargetClaude:
		queueSettings(func(s *settingsState) { s.ClaudePath = "" })
		a.notify("claude 路径已重置为自动检测，重启 jijm 后生效", false)
	case pathTargetGitHub:
		queueSettings(func(s *settingsState) { s.GitHubPath = "" })
		a.github.ghErr = ""
		a.github.cache = nil
		a.notify("gh 路径已重置为自动检测", false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHub(true)
		}
	case pathTargetGitHubRepos:
		queueSettings(func(s *settingsState) { s.GitHubReposDir = "" })
		a.github.reposLoaded = false
		a.github.selected = githubpkg.Repo{}
		a.github.data = githubData{}
		a.notify("GitHub 仓库文件夹已重置为 ~/Develop", false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHubRepos()
		}
	default:
		a.hcPath = findHCPath()
		queueSettings(func(s *settingsState) { s.HCPath = "" })
		a.reconnectHC()
	}
}

// reconnectHC rebuilds the hc client after a path change. Without a
// running context (before Start, or while stopping) the new path is
// saved for the next launch and the UI says so.
//
// Only the quick state changes run on the UI thread. A shell start in
// flight can take its whole deadline to answer, and ending its terminal
// can take more, so those waits run on a goroutine; the client swap is
// then submitted back to the UI thread. hcReconnecting keeps the panels
// from attaching a shell or terminal to the client being closed.
func (a *App) reconnectHC() {
	if a.runCtx == nil || a.stopping {
		a.notify("hc 路径已保存，重启 jijm 后生效", false)
		return
	}
	if a.hcReconnecting {
		// The switch in flight starts the new client from the current
		// a.hcPath, so it already carries this change.
		a.notify("hc 路径已更新，正在重连", false)
		return
	}
	a.hcReconnecting = true

	// The Terminal tab and the personal terminals are attached to the old
	// daemon. End them before Close: the new server never created their
	// addresses, so its Kill/Rm would leak them and its label lookup could
	// never adopt them. (This is not an app quit: quit leaves terminals for
	// the same daemon to adopt.) A pending start is cancelled here and its
	// goroutine ends its own terminal once hc answers.
	a.stopTerminal()
	starts := append([]*shellStart(nil), a.shell.starts...)
	addresses := a.abandonTerminals()
	addresses = append(addresses, a.takeShellStarts()...)

	old, oldRPC, ctx := a.hc, a.shellClient(), a.runCtx
	a.notify("hc 路径已更新，正在重连", false)
	go func() {
		// A Run gets its full deadline; wait for it plus the cleanup
		// budget so its terminal can still be ended through the old
		// client.
		a.waitShellStarts(starts, shellStartTimeout+shellStopTimeout)
		for _, pending := range addresses {
			a.shellKillRmThrough(oldRPC, pending)
		}
		a.waitShellCleanup(shellStopTimeout)
		a.submit(func() { a.finishHCReconnect(old, oldRPC, ctx) })
	}()
}

// finishHCReconnect claims the starts that answered while the old
// terminals were ending; their addresses still belong to the old client.
// The claim runs here because a start's reply lands on the UI thread.
func (a *App) finishHCReconnect(old *hc.Client, oldRPC shellRPC, ctx context.Context) {
	if a.stopping || a.runCtx != ctx {
		a.hcReconnecting = false
		return
	}
	pending := a.takeShellStarts()
	if len(pending) == 0 {
		a.installHCReconnect(old, ctx)
		return
	}
	go func() {
		for _, address := range pending {
			a.shellKillRmThrough(oldRPC, address)
		}
		a.submit(func() { a.installHCReconnect(old, ctx) })
	}()
}

// installHCReconnect closes the old client and starts the new one. It
// runs on the UI thread: the old client is closed before the new one
// exists, and its handlers check a.hc, so no callback from the old
// daemon can overwrite the new state.
func (a *App) installHCReconnect(old *hc.Client, ctx context.Context) {
	if a.stopping || a.runCtx != ctx {
		a.hcReconnecting = false
		return
	}
	if a.hc != nil && a.hc != old {
		// Someone else installed a client; leave it and this reconnect's
		// guard behind.
		a.hcReconnecting = false
		return
	}
	if a.hc != nil {
		a.hc.Close()
	}
	a.hc = nil
	a.conn = hc.ConnStatus{}
	a.machinesLoaded = false
	// The new hc is a different document server: its chats and projects
	// documents have their own version and merge base, so none of the old
	// server's state may be reused for a write.
	a.resetChatDocuments()
	a.resetProjectDocuments()
	// The new daemon has its own terminals. Until its snapshot replaces
	// a.state, the old projection must not feed terminal adoption.
	a.terminals.stale = true
	a.startHCClient(ctx)
	a.hcReconnecting = false
}

// pickerName labels the chooser's target: hc or claude.
func (a *App) pickerName() string {
	switch a.settingsForm.picker.target {
	case pathTargetClaude:
		return "claude"
	default:
		return "hc"
	}
}

// filePickerEntry is one row of the chooser. path is what the row stands
// for, the child's absolute path or the parent's for "..", which the List
// keys its rows by.
type filePickerEntry struct {
	name    string
	dir     bool
	up      bool
	enabled bool
	path    string
}

// filePickerRows is ".." followed by the listing. The root keeps its ".."
// row, muted, as it always showed it. The rows are plain data; the List
// builds only those in view.
func (a *App) filePickerRows() []filePickerEntry {
	p := &a.settingsForm.picker
	parent := filepath.Dir(p.dir)
	up := parent != p.dir
	rows := make([]filePickerEntry, 0, len(p.entries)+1)
	rows = append(rows, filePickerEntry{
		name:    "..",
		dir:     true,
		up:      true,
		enabled: up,
		path:    parent,
	})
	for _, entry := range p.entries {
		rows = append(rows, filePickerEntry{
			name:    entry.Name,
			dir:     entry.Dir,
			enabled: true,
			path:    filepath.Join(p.dir, entry.Name),
		})
	}
	return rows
}
