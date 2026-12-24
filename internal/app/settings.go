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

var (
	findHCPath     = hc.FindPath
	findClaudePath = func() string { p, _ := claude.Find(); return p }
	findGitHubPath = func() string { p, _ := githubpkg.FindGH(""); return p }
)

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

type settingsFormState struct {
	modelChoice string

	modelCustom string

	modelFocused bool

	modelErr        string
	theme           string
	language        string
	textSizeDrafts  [4]string
	textSizeFocus   [4]bool
	notifications   bool
	completionSound bool
	barkInput       string
	barkErr         string
	barkStatus      string
	barkFocused     bool
	barkTesting     bool
	barkCompletion  bool
	picker          filePickerState

	mobilePort         string
	mobileErr          string
	mobilePortFocused  bool
	mobileRelayURL     string
	mobileRelayErr     string
	mobileRelayFocused bool
	relayResetOpen     bool

	mobileOffConfirm bool

	hosts settingsHostsForm

	section       settingsSection
	openLastFrame bool
}

type filePickerState struct {
	target string
	open   bool

	linked   bool
	dir      string
	entries  []pathEntry
	selected string
	err      string

	loading bool
	seq     uint64

	filePickerViewState
	selectedRow int
	scrollTop   bool

	builtRows int
}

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
	f.completionSound = !a.cfg.MuteCompletionSound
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
}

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

func validateModelID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New(i18n.T("Model ID cannot be empty", "模型 id 不能为空"))
	}
	for _, r := range id {
		switch {
		case unicode.IsControl(r):
			return errors.New(i18n.T("Model ID cannot contain control characters", "模型 id 不能包含控制字符"))
		case unicode.IsSpace(r):
			return errors.New(i18n.T("Model ID cannot contain spaces", "模型 id 不能包含空格"))
		}
	}
	return nil
}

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
	return true
}

func (a *App) onModelChoiceChanged() {
	f := &a.settingsForm
	f.modelFocused = false
	f.modelErr = ""
	if f.modelChoice != "custom" {
		a.applySettingsModel()
	}
}

func (a *App) modelChoiceApplied() bool {
	f := &a.settingsForm
	if f.modelChoice == "custom" && validateModelID(f.modelCustom) != nil {
		return false
	}
	return modelFromForm(f.modelChoice, f.modelCustom) == a.cfg.Model
}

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

func (a *App) applySettingsNotifications() {
	on := a.settingsForm.notifications
	if on == a.cfg.notificationsEnabled() {
		return
	}
	a.cfg.Notifications = &on
	queueSettings(func(s *settingsState) { s.Notifications = &on })
	a.notificationPreferenceChanged()
}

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
	a.leaveProjectSettings()
}

func (a *App) commitMobilePortDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		return true
	}
	a.applyMobilePort()
	return f.mobileErr == ""
}

func (a *App) commitMobileRelayURLDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobileRelayURL) == a.mobile.Relay.URL {
		return true
	}
	a.applyMobileRelayURL()
	return f.mobileRelayErr == ""
}

func (a *App) settingsOverlayOpen() bool {
	return a.pathPicker.open || a.settingsForm.picker.open ||
		a.mobilePairing.open || a.renameDialog.open || a.confirmDialog.open ||
		a.imagePreview.open || a.settingsForm.hosts.addOpen ||
		a.settingsForm.hosts.removeHostID != "" || a.templateModalOpen
}

func (a *App) closeSettingsFromEscape() {
	if !a.settingsOpen || a.settingsOverlayOpen() {
		return
	}
	a.closeSettings()
}

func (a *App) mobileRelayError() string {
	return a.localMobile.state.RelayError
}

func (a *App) applyMobilePort() {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		f.mobileErr = ""
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(f.mobilePort))
	if err != nil {
		f.mobileErr = i18n.T("Port must be a number", "端口必须是数字")
		return
	}
	if err := a.setMobilePort(port); err != nil {
		f.mobileErr = err.Error()
		return
	}
	f.mobileErr = ""
}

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

func validateGitHubReposPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf(i18n.T("GitHub repositories folder unavailable: %v", "GitHub 仓库文件夹不可用：%v"), err)
	}
	if !info.IsDir() {
		return errors.New(i18n.T("GitHub repositories path is not a folder", "GitHub 仓库路径不是文件夹"))
	}
	return nil
}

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

func (a *App) openHCFilePicker() {
	a.openFilePicker(pathTargetHC)
}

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

func (a *App) applyFilePickerListing(seq uint64, entries []pathEntry, err error) {
	p := &a.settingsForm.picker
	if !p.open || p.seq != seq {
		return
	}
	p.loading = false
	if err != nil {
		p.entries = nil
		p.err = fmt.Sprintf(i18n.T("Failed to read directory: %v", "读取目录失败：%v"), err)
		return
	}
	p.err = ""
	p.entries = entries
}

func (a *App) loadFilePicker() {
	p := &a.settingsForm.picker
	p.seq++
	entries, err := readLocalDir(p.dir)
	a.applyFilePickerListing(p.seq, entries, err)
}

func (a *App) loadHCFilePicker() { a.loadFilePicker() }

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

func (a *App) confirmHCFilePicker() { a.confirmFilePicker() }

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

func pathName(target string) string {
	switch target {
	case pathTargetClaude:
		return "claude"
	case pathTargetGitHub:
		return "gh"
	case pathTargetGitHubRepos:
		return i18n.T("GitHub repositories folder", "GitHub 仓库文件夹")
	case "gh":
		return "gh"
	case "repos":
		return i18n.T("Repositories", "仓库")
	default:
		return "hc"
	}
}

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

func defaultGitHubReposDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Develop")
}

func validateExecutablePath(name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf(i18n.T("%s path unavailable: %v", "%s 路径不可用：%v"), name, err)
	}
	if info.IsDir() {
		return fmt.Errorf(i18n.T("%s path is a directory; an executable file is required", "%s 路径是目录，需要可执行文件"), name)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf(i18n.T("%s path is not executable: %s", "%s 路径不可执行：%s"), name, path)
	}
	return nil
}

func validateHCPath(path string) error {
	return validateExecutablePath("hc", path)
}

func (a *App) applyHCPath(path string) bool {
	return a.applyPath(pathTargetHC, path)
}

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
		a.notify(i18n.T("claude path saved; restart jijm to take effect", "claude 路径已保存，重启 jijm 后生效"), false)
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

func (a *App) detectHCPath() { a.detectPath(pathTargetHC) }

func (a *App) detectPath(target string) {
	path := autodetectPath(target)
	if path == "" {
		a.notify(fmt.Sprintf(i18n.T("%s not found: searched JIJM_%s, PATH and common install locations; set the %s path in Settings", "未找到 %s：已搜索 JIJM_%s、PATH 与常见安装目录；请在设置里指定 %s 路径"),
			pathName(target), strings.ToUpper(pathName(target)), pathName(target)), true)
		return
	}
	a.applyPath(target, path)
}

func (a *App) resetHCPath() { a.resetPath(pathTargetHC) }

func (a *App) resetPath(target string) {
	a.setPathValue(target, "")
	switch target {
	case pathTargetClaude:
		queueSettings(func(s *settingsState) { s.ClaudePath = "" })
		a.notify(i18n.T("claude path reset to auto-detect; restart jijm to take effect", "claude 路径已重置为自动检测，重启 jijm 后生效"), false)
	case pathTargetGitHub:
		queueSettings(func(s *settingsState) { s.GitHubPath = "" })
		a.github.ghErr = ""
		a.github.cache = nil
		a.notify(i18n.T("gh path reset to auto-detect", "gh 路径已重置为自动检测"), false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHub(true)
		}
	case pathTargetGitHubRepos:
		queueSettings(func(s *settingsState) { s.GitHubReposDir = "" })
		a.github.reposLoaded = false
		a.github.selected = githubpkg.Repo{}
		a.github.data = githubData{}
		a.notify(i18n.T("GitHub repositories folder reset to ~/Develop", "GitHub 仓库文件夹已重置为 ~/Develop"), false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHubRepos()
		}
	default:
		a.hcPath = findHCPath()
		queueSettings(func(s *settingsState) { s.HCPath = "" })
		a.reconnectHC()
	}
}

func (a *App) reconnectHC() {
	if a.runCtx == nil || a.stopping {
		a.notify(i18n.T("hc path saved; restart jijm to take effect", "hc 路径已保存，重启 jijm 后生效"), false)
		return
	}
	if a.hcReconnecting {

		a.notify(i18n.T("hc path updated; reconnecting", "hc 路径已更新，正在重连"), false)
		return
	}
	a.hcReconnecting = true
	a.detachChatTerminal()
	old, ctx := a.hc, a.runCtx
	a.notify(i18n.T("hc path updated; reconnecting", "hc 路径已更新，正在重连"), false)
	a.installHCReconnect(old, ctx)
}

func (a *App) installHCReconnect(old *hc.Client, ctx context.Context) {
	if a.stopping || a.runCtx != ctx {
		a.hcReconnecting = false
		return
	}
	if a.hc != nil && a.hc != old {

		a.hcReconnecting = false
		return
	}
	if a.hc != nil {
		a.hc.Close()
	}
	a.hc = nil
	a.conn = hc.ConnStatus{}
	a.machinesLoaded = false

	a.resetChatDocuments()
	a.resetProjectDocuments()
	a.startHCClient(ctx)
	a.hcReconnecting = false
}

func (a *App) pickerName() string {
	switch a.settingsForm.picker.target {
	case pathTargetClaude:
		return "claude"
	default:
		return "hc"
	}
}

type filePickerEntry struct {
	name    string
	dir     bool
	up      bool
	enabled bool
	path    string
}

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
