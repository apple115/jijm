package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// projectByID finds a loaded project. Restoring selected_project from
// settings sets only the id; the project itself arrives with doc.get.
func (a *App) projectByID(id string) (Project, bool) {
	if id == "" {
		return Project{}, false
	}
	for _, p := range a.projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

// selectedProject is the active project, if one is both chosen and loaded.
func (a *App) selectedProject() (Project, bool) {
	return a.projectByID(a.selectedProjectID)
}

// inlineFieldError draws one field's failure directly under the field, so
// a refused submit explains itself where the value lives. An empty text
// draws nothing.
func inlineFieldError(c *ui.Context, label, text string) {
	if text == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Label(label).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().
			MinWidth(0).Grow(1).Tooltip(text)
	})
}

// machineStatusWord is a machine's wire state in words. The sidebar and
// every dialog read the same table, so one host never reads as connected
// in one place and something else in another.
func machineStatusWord(state string) string {
	switch state {
	case "connected":
		return "已连接"
	case "connecting":
		return "连接中"
	case "needs_login":
		return "需要登录"
	case "unreachable":
		return "不可达"
	case "disconnected":
		return "未连接"
	case "unknown", "":
		return "状态未知"
	}
	return "未知"
}

// machineStateLabel is the name the sidebar's machine row uses. It stays a
// separate declaration while view.go owns that row, so this file never
// guesses which spelling the row will settle on.
func machineStateLabel(state string) string { return machineStatusWord(state) }

// machineStatus is the state shown beside a machine name. This machine is
// always reachable through jijm itself, so it says 本机 rather than
// borrowing hc's local connection state.
func (a *App) machineStatus(machine string) (label, tip string) {
	name := formMachine(machine)
	if name == "local" {
		return "本机", "local · 本机"
	}
	for _, m := range a.machines {
		if m.Name == name {
			return machineStatusWord(m.State), machineTip(m)
		}
	}
	return "未知", name + "\n未在机器列表中找到"
}

// machineSummary is the one line both the project form and the path
// picker show: the same machine name followed by the same state.
func (a *App) machineSummary(machine string) string {
	name := formMachine(machine)
	label, _ := a.machineStatus(machine)
	return name + " · " + label
}

// machineStatusColor gives the state the same weight the sidebar uses.
func (a *App) machineStatusColor(t *ui.Theme, machine string) ui.Color {
	name := formMachine(machine)
	if name == "local" {
		return t.TextMuted
	}
	for _, m := range a.machines {
		if m.Name == name {
			return machineColor(t, m)
		}
	}
	return t.TextMuted
}

// remoteProjectHostID is the paired host a project row is bound to. It is
// empty for this device and for a legacy hc-machine row: a named machine
// describes where the path lives, so it keeps the hc flow.
func (a *App) remoteProjectHostID(machine, hostID string) string {
	return projectHostBinding(machine, hostID, a.localDeviceID())
}

// projectPathIsLocal reports whether a project's Path names a directory on
// this machine. A paired host keeps Machine empty (or "local") and carries the
// host id, so its path lives there; a legacy hc row names its machine instead
// and its path lives on that machine. Neither path exists here.
func projectPathIsLocal(machine, hostID, localDeviceID string) bool {
	machine = strings.TrimSpace(machine)
	if machine != "" && machine != "local" {
		return false
	}
	return projectHostBinding(machine, hostID, localDeviceID) == ""
}

// projectHostBinding is remoteProjectHostID with the device id passed in, so a
// helper without an App (the legacy transcript migration) shares the rule:
// "local" is the forms' name for this machine, not an hc machine.
func projectHostBinding(machine, hostID, localDeviceID string) string {
	machine = strings.TrimSpace(machine)
	if machine != "" && machine != "local" {
		return ""
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == strings.TrimSpace(localDeviceID) {
		return ""
	}
	return hostID
}

// projectHostName names one paired host for the project surfaces. The raw id
// is the last resort, as in hostDisplayName.
func projectHostName(hostID string, nameOf func(string) string) string {
	if nameOf != nil {
		if name := strings.TrimSpace(nameOf(hostID)); name != "" {
			return name
		}
	}
	return hostID
}

// projectHostStatus is the host half of a project's target summary: the
// paired host's state in the same words every project surface uses, or ok
// false when the binding is local.
func projectHostStatus(hostID, localID string, nameOf func(string) string, states []RemoteHostState) (word, tip string, ok bool) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == localID {
		return "", "", false
	}
	name := projectHostName(hostID, nameOf)
	for _, state := range states {
		if state.HostID != hostID {
			continue
		}
		if state.Connected {
			return "在线", name + "\n已连接", true
		}
		tip = name + "\n未连接"
		if err := strings.TrimSpace(state.LastError); err != "" {
			tip += "\n" + err
		}
		return "离线", tip, true
	}
	return "未配对", name + "\n" + projectHostUnpairedModalTip, true
}

// projectHostSummary is one line for a project bound to a paired host:
// "name · 在线", "name · 离线" or "name · 未配对".
func projectHostSummary(hostID, localID string, nameOf func(string) string, states []RemoteHostState) (label, tip string, ok bool) {
	word, tip, ok := projectHostStatus(hostID, localID, nameOf, states)
	if !ok {
		return "", "", false
	}
	return projectHostName(hostID, nameOf) + " · " + word, tip, true
}

// projectTargetSummary is the one line every project surface shows for a
// project's execution target: the local/hc machine it always showed, or the
// paired jijm host its workspace row binds.
func (a *App) projectTargetSummary(machine, hostID string) (label, tip string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		label, tip, _ := projectHostSummary(id, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return label, tip
	}
	label, tip = a.machineStatus(machine)
	return formMachine(machine) + " · " + label, tip
}

// projectTargetStatus is the status word drawn beside a project form's
// target: the hc machine's state, or the paired host's 在线/离线/未配对.
func (a *App) projectTargetStatus(machine, hostID string) (label, tip string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		word, tip, _ := projectHostStatus(id, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return word, tip
	}
	return a.machineStatus(machine)
}

// projectTargetStatusColor keeps a host status as quiet as a local one and
// an hc machine's as loud as the sidebar draws it.
func (a *App) projectTargetStatusColor(t *ui.Theme, machine, hostID string) ui.Color {
	if a.remoteProjectHostID(machine, hostID) != "" {
		return t.TextMuted
	}
	return a.machineStatusColor(t, machine)
}

// projectTargetReady reports whether a project form can browse and check a
// path on its target, with the reason a disabled control shows.
func (a *App) projectTargetReady(machine, hostID string) (bool, string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		reason := a.projectHostActionReason(id)
		return reason == "", reason
	}
	if a.hc == nil {
		return false, "hc 未连接"
	}
	return true, ""
}

// projectNameFromPath is the name a directory suggests: its base name. An
// unusable base (the root) suggests nothing.
func projectNameFromPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	base := filepath.Base(filepath.Clean(path))
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return cleanName(base)
}

// projectNameTaken reports a loaded project with the same name, ignoring
// case and the project being renamed.
func projectNameTaken(projects []Project, name, exceptID string) bool {
	name = cleanName(name)
	if name == "" {
		return false
	}
	for _, p := range projects {
		if p.ID == exceptID {
			continue
		}
		if strings.EqualFold(cleanName(p.Name), name) {
			return true
		}
	}
	return false
}

// projectCreateNameError is the create form's live name validation. The
// name is required; the form fills it from the directory when possible,
// but an empty field is still refused.
func (a *App) projectCreateNameError() string {
	name := cleanName(a.projectForm.Name)
	switch {
	case name == "":
		return "名称不能为空"
	case len([]rune(name)) > maxProjectNameRunes:
		return fmt.Sprintf("名称最多 %d 个字符", maxProjectNameRunes)
	case projectNameTaken(a.projects, name, ""):
		return "项目名称已存在"
	}
	return a.projectPathEdit.createNameErr
}

// projectCreatePathError is the create form's live path validation. Path
// existence is checked on the target machine only when create is chosen;
// that answer is createErr.
func (a *App) projectCreatePathError() string {
	path := strings.TrimSpace(a.projectForm.Path)
	switch {
	case path == "":
		return "路径不能为空"
	case !filepath.IsAbs(path):
		return "路径必须是绝对路径"
	}
	return a.projectPathEdit.createErr
}

// projectCreateReason is why 新建项目 is disabled, in the order the form
// fills. It is drawn beside the button, so the reason is never only a
// tooltip.
func (a *App) projectCreateReason() string {
	switch {
	case !a.projectsLoaded:
		return "项目列表尚未加载"
	case a.projectsLoading:
		return "正在读取项目列表"
	case a.projectSaving:
		return "正在创建项目"
	}
	f := &a.projectForm
	if id := a.remoteProjectHostID(f.Machine, f.HostID); id != "" {
		// A paired host needs only the document store and its own link.
		if a.docStore() == nil {
			return "文档服务未就绪"
		}
		if reason := a.projectHostActionReason(id); reason != "" {
			return reason
		}
	} else if a.hc == nil {
		return "hc 未连接"
	}
	if err := a.projectCreateNameError(); err != "" {
		return err
	}
	return a.projectCreatePathError()
}

// prefillProjectCreateName suggests the directory's base name until the
// person edits the field. It is skipped while the focused field is empty,
// so clearing the name is an edit, not a value to overwrite on the next
// frame.
func (a *App) prefillProjectCreateName() {
	st := &a.projectPathEdit
	path := strings.TrimSpace(a.projectForm.Path)
	if st.createNameTouched || path == "" || strings.TrimSpace(a.projectForm.Name) != "" {
		st.createPathSeen = path
		return
	}
	if path != st.createPathSeen || !st.createNameFocused {
		a.projectForm.Name = projectNameFromPath(path)
		st.createNameErr = ""
	}
	st.createPathSeen = path
}

// projectRenameError is the inline name check for renaming one project.
func (a *App) projectRenameError() string {
	st := &a.projectPathEdit
	name := cleanName(st.renameName)
	switch {
	case name == "":
		return "名称不能为空"
	case len([]rune(name)) > maxProjectNameRunes:
		return fmt.Sprintf("名称最多 %d 个字符", maxProjectNameRunes)
	case projectNameTaken(a.projects, name, st.renameID):
		return "项目名称已存在"
	}
	return ""
}

// projectRenameReason is why 保存 is disabled while renaming.
func (a *App) projectRenameReason() string {
	st := &a.projectPathEdit
	switch {
	case !a.projectsLoaded:
		return "项目列表尚未加载"
	case a.projectsLoading:
		return "正在读取项目列表"
	case a.projectSaving:
		return "正在保存"
	case a.docStore() == nil:
		// A paired host's project only needs the document store to rename.
		if p, ok := a.projectByID(st.renameID); ok &&
			a.remoteProjectHostID(p.Machine, p.HostID) != "" {
			return "文档服务未就绪"
		}
		return "hc 未连接"
	}
	return a.projectRenameError()
}

// docLoadMode says when a document read should replace the loaded state.
type docLoadMode int

const (
	// loadOnce is the first load: an already loaded list is not read
	// again by this path.
	loadOnce docLoadMode = iota
	// loadOnChange is the 30s reconcile: read always, install only when
	// the document version moved.
	loadOnChange
	// loadAlways is a reconnect: install even when the version is
	// unchanged.
	loadAlways
)

// loadProjects reads jijm.projects in the background once a connection is
// up. The result lands on the UI thread through submit; a failure leaves
// the flag clear so the 30s reconcile retries.
func (a *App) loadProjects() { a.fetchProjects(loadOnce) }

// refreshProjects is the 30s reconcile path: reload only when another
// writer moved the document version.
func (a *App) refreshProjects() { a.fetchProjects(loadOnChange) }

// reloadProjects re-reads after a reconnect even when the version is
// unchanged.
func (a *App) reloadProjects() { a.fetchProjects(loadAlways) }

// fetchProjects reads jijm.projects in the background. mode decides
// whether an already loaded list is read again and whether an unchanged
// version is installed anyway.
func (a *App) fetchProjects(mode docLoadMode) {
	if a.projectsLoading {
		return
	}
	client := a.docStore()
	if client == nil || (mode == loadOnce && a.projectsLoaded) {
		return
	}
	a.projectsLoading = true
	epoch := a.projectsEpoch

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		projects, version, err := LoadProjects(ctx, client)
		a.submit(func() {
			if a.projectsEpoch != epoch {
				// A reconnect superseded this read; the new read owns the
				// loading flag and the document state.
				return
			}
			a.projectsLoading = false
			if a.docStore() != client {
				// The hc client changed while the read ran. This document
				// and its version belong to the old server; installing
				// them would make the next write carry old state.
				return
			}
			if err != nil {
				// One notice per failure streak; projectsLoaded stays false,
				// so the 30s reconcile tries again.
				if !a.projectsLoadErrShown {
					a.projectsLoadErrShown = true
					a.notify("读取项目列表失败："+err.Error(), true)
				}
				return
			}
			a.projectsLoadErrShown = false
			switch {
			case !a.projectsLoaded:
				a.projectsLoaded = true
				a.projectsBaseline = cloneProjects(projects)
				a.applyProjects(projects, version)
			case mode == loadAlways || version != a.projectsVersion:
				a.applyReloadedProjects(projects, version)
			}
		})
	}()
}

// resetProjectDocuments forgets what was read from the previous document
// server. A path change points hc at a different server with its own
// jijm.projects; keeping projectsLoaded or the old version and merge base
// would let a write carry old-server projects and a stale CAS token into
// it. The epoch supersedes reads and writes still in flight.
func (a *App) resetProjectDocuments() {
	a.projectsLoaded = false
	a.projectsVersion = 0
	a.projectsBaseline = nil
	a.projectsLoading = false
	a.projectSaving = false
	a.projectsLoadErrShown = false
	a.projectsEpoch++
	// A write or check still in flight belongs to the old server; its
	// completion must not release the next round's busy flag.
	a.projectSaveSeq++
}

// applyReloadedProjects merges a document read after a reconnect or a
// version change with the local list, preserving unsaved local changes.
// The remote copy is the baseline for the next write.
func (a *App) applyReloadedProjects(remote []Project, version uint64) {
	merged, conflicts := mergeProjects(a.projectsBaseline, a.projects, remote)
	a.projectsBaseline = cloneProjects(remote)
	a.applyProjects(merged, version)
	if conflicts > 0 {
		a.notify("项目列表已与远端合并，冲突项以远端为准", false)
	}
	if !sameDocList(merged, remote, projectID, sameProject) {
		a.saveProjectsList(merged, nil)
	}
}

// saveProjectsList writes next with the loaded version and baseline. A
// CAS conflict is merged by SaveProjects so entries the other instance
// added survive; the merged list is installed on success.
func (a *App) saveProjectsList(next []Project, onSaved func()) {
	if a.projectSaving {
		// One write at a time; the caller's own next write carries this
		// list. A reconcile must never race a user save.
		return
	}
	store := a.docStore()
	if store == nil {
		a.notify("hc 未连接", true)
		return
	}
	version := a.projectsVersion
	baseline := cloneProjects(a.projectsBaseline)
	a.projectSaving = true
	seq := a.projectSaveSeq + 1
	a.projectSaveSeq = seq
	epoch := a.projectsEpoch

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		result, err := SaveProjects(ctx, store, next, version, baseline)
		a.submit(func() {
			if a.projectSaveSeq != seq {
				// A reconnect or a newer round owns the busy flag now; this
				// result must not clear or overwrite it.
				return
			}
			// This round is still current, so its completion releases the
			// flag before the checks that discard the result: a superseded
			// write must never leave every project action disabled.
			a.projectSaving = false
			if a.projectsEpoch != epoch {
				// A reconnect superseded this write; its result carries the
				// old server's version and must not become the new state.
				return
			}
			if a.docStore() != store {
				// The hc client changed under the write. Keep the local
				// list; the new server's document is read after reconnect.
				return
			}
			if err != nil {
				a.notify("保存项目失败："+err.Error(), true)
				return
			}
			a.projectsBaseline = cloneProjects(result.Items)
			a.applyProjects(result.Items, result.Version)
			if result.Conflicts > 0 {
				a.notify("项目列表已与远端合并，冲突项以远端为准", false)
			}
			if onSaved != nil {
				onSaved()
			}
		})
	}()
}

// applyProjects installs a fetched list. A saved selection whose project
// disappeared is cleared and forgotten, so the sidebar does not keep
// naming a project that is gone.
func (a *App) applyProjects(projects []Project, version uint64) {
	a.projects = projects
	a.projectsVersion = version
	if a.selectedProjectID != "" {
		if _, ok := a.projectByID(a.selectedProjectID); !ok {
			a.selectedProjectID = ""
			queueSettings(func(s *settingsState) { s.SelectedProject = "" })
		}
	}
	a.syncOrchestratorProject()
	a.syncGitPanel()
	a.syncFilesPanel()
	a.syncProjectMemoryPanel()
	// Each loaded project gets its bot chat once, so the project group has its
	// PM entry. This is idempotent and reads no transcript. A reconnect
	// re-reads the projects and chats documents independently, and a project
	// list that lands while the chat read is still in flight must not create
	// chats: the document being read may already hold this project's bot chat,
	// and the merge keeps both rows, leaving two same-named entries. The chat
	// apply runs this once the list has landed (applyLoadedChats,
	// applyReloadedChats, and the settled read in fetchChatsThen).
	if a.botChatsReady() {
		a.ensureProjectBotChats()
	} else if a.chatsLoaded {
		// The chat read is in flight; the chat apply runs the pass.
		a.botChatsPending = true
	}
}

// openSettingsProjects shows the project manager in Settings, loading the
// document if the connection did not deliver it yet.
func (a *App) openSettingsProjects() {
	if !a.settingsOpen {
		a.openSettings()
	}
	a.settingsForm.section = settingsSectionProjects
	a.prepareProjectSettings()
	a.loadProjects()
}

// prepareProjectSettings starts the page from the full list with no editor
// open. A filter left in the sidebar looked like deleted projects, and an
// editor left from the last visit belongs to a page the person is opening
// fresh.
func (a *App) prepareProjectSettings() {
	a.closeProjectPathEdit()
	a.closeProjectRename()
	a.projectPathEdit.createErr = ""
	a.projectPathEdit.createNameErr = ""
	a.projectPathEdit.createPathSeen = ""
	a.sidebarFilter = ""
	a.projectCreating = false
	if a.projectForm.Machine == "" && a.projectForm.HostID == "" {
		a.projectForm.Machine = "local"
	}
	a.releaseProjectHostLinkIfUnused()
}

// projectSettingsOpen reports whether the project page owns the settings
// content area.
func (a *App) projectSettingsOpen() bool {
	return a.settingsOpen && a.settingsForm.section == settingsSectionProjects
}

// leaveProjectSettings drops the inline editor and the host link when the
// page is left for another section or Settings itself is closed.
func (a *App) leaveProjectSettings() {
	a.closeProjectPathEdit()
	a.closeProjectRename()
	a.projectCreating = false
	a.releaseProjectHostLinkIfUnused()
}

// projectPathEditState is the project page's path editor. The path being
// edited lives in projectForm.Path, which the project.path picker writes;
// stash keeps the create form it replaced so closing restores it.
type projectPathEditState struct {
	open    bool
	id      string
	machine string
	hostID  string
	err     string
	stash   projectForm

	// createErr is the create form's inline path-check failure, and
	// createNameErr is a name refusal that only the submit path can find.
	// The create form and the path editor never show at once, so one page
	// state can hold both.
	createErr     string
	createNameErr string
	// createNameTouched is set once the person edits the name, so a path
	// change never replaces typed text. createNameFocused remembers the
	// last frame so clearing the field while focused is not read as an
	// empty name waiting to be filled from the directory. createPathSeen
	// is the path the name was last derived from.
	createNameTouched bool
	createNameFocused bool
	createPathSeen    string

	// renameOpen edits one project's name on the project page itself,
	// with its own inline error rather than the shared rename dialog
	// (workflow_ui.go), whose name check cannot know about duplicates.
	renameOpen bool
	renameID   string
	renameName string
	renameErr  string
}

// openProjectPathEdit starts editing one project's path on the project page. The project's
// machine is fixed: a path only means something on the machine it was
// checked on.
func (a *App) openProjectPathEdit(p Project) {
	if a.projectSaving {
		return
	}
	if a.projectPathEdit.open {
		a.closeProjectPathEdit()
	}
	a.closeProjectRename()
	machine := formMachine(p.Machine)
	hostID := a.remoteProjectHostID(p.Machine, p.HostID)
	stash := a.projectForm
	a.projectForm = projectForm{Name: p.Name, Machine: machine, HostID: hostID, Path: p.Path}
	a.projectPathEdit = projectPathEditState{
		open:    true,
		id:      p.ID,
		machine: machine,
		hostID:  hostID,
		stash:   stash,
	}
	if hostID != "" {
		a.ensureProjectHostLink(hostID)
	}
}

// closeProjectPathEdit drops the editor and gives the create form back.
func (a *App) closeProjectPathEdit() {
	if !a.projectPathEdit.open {
		return
	}
	a.projectForm = a.projectPathEdit.stash
	a.projectPathEdit = projectPathEditState{}
	a.releaseProjectHostLinkIfUnused()
}

// openProjectRename edits a project's name on the project page. The
// machine and path are untouched; only the name is checked here.
func (a *App) openProjectRename(p Project) {
	if a.projectSaving {
		return
	}
	a.closeProjectPathEdit()
	st := &a.projectPathEdit
	st.renameOpen = true
	st.renameID = p.ID
	st.renameName = p.Name
	st.renameErr = ""
}

// closeProjectRename drops the inline rename and leaves the list in place.
func (a *App) closeProjectRename() {
	st := &a.projectPathEdit
	if !st.renameOpen {
		return
	}
	st.renameOpen = false
	st.renameID = ""
	st.renameName = ""
	st.renameErr = ""
}

// saveProjectRename writes the checked name through the project list.
func (a *App) saveProjectRename() {
	st := &a.projectPathEdit
	if !st.renameOpen || a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		st.renameErr = "项目列表尚未加载"
		return
	}
	if reason := a.projectRenameReason(); reason != "" {
		st.renameErr = reason
		return
	}
	name := cleanName(st.renameName)
	index := -1
	for i := range a.projects {
		if a.projects[i].ID == st.renameID {
			index = i
			break
		}
	}
	if index < 0 {
		st.renameErr = "项目已不存在"
		return
	}
	if cleanName(a.projects[index].Name) == name {
		a.closeProjectRename()
		return
	}
	id := st.renameID
	next := append([]Project(nil), a.projects...)
	next[index].Name = name
	st.renameErr = ""
	a.saveProjectsList(next, func() {
		if cur := &a.projectPathEdit; cur.renameOpen && cur.renameID == id {
			a.closeProjectRename()
		}
	})
}

// openProjectPathPicker browses the edited project's target, never this
// machine for a remote project: a paired host is browsed over the jijm
// link, an hc machine through machine.exec.
func (a *App) openProjectPathPicker() {
	d := &a.projectPathEdit
	if id := a.remoteProjectHostID(d.machine, d.hostID); id != "" {
		a.openHostPathPicker(pathPickerProjectPath, id)
		return
	}
	a.openPathPicker(pathPickerProjectPath, pathPickerOn(d.machine))
}

// openCreatePathPicker browses the create form's target. A paired host is
// browsed over its own link; hc machines and this machine keep the machine
// picker.
func (a *App) openCreatePathPicker() {
	f := &a.projectForm
	if id := a.remoteProjectHostID(f.Machine, f.HostID); id != "" {
		a.openHostPathPicker(pathPickerProjectPath, id)
		return
	}
	a.openPathPicker(pathPickerProjectPath, pathPickerOn(f.Machine))
}

// projectExec is the machine.exec caller the path check uses: hc in
// production, and execOverride in a test.
func (a *App) projectExec() execCaller {
	if a.execOverride != nil {
		return a.execOverride
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

// saveProjectPath checks the edited path on the project's own machine and
// only then saves the list. A failure keeps the editor open with the error
// and never writes.
func (a *App) saveProjectPath() {
	d := &a.projectPathEdit
	if !d.open || a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		d.err = "项目列表尚未加载"
		return
	}
	path := strings.TrimSpace(a.projectForm.Path)
	switch {
	case path == "":
		d.err = "项目路径不能为空"
		return
	case !filepath.IsAbs(path):
		d.err = "项目路径必须是绝对路径"
		return
	}
	p, ok := a.projectByID(d.id)
	if !ok {
		d.err = "项目已不存在"
		return
	}
	// A paired host is checked over its own link; hc and this machine keep
	// the machine.exec path. A host check never falls back to hc.
	hostID := a.remoteProjectHostID(d.machine, d.hostID)
	var client execCaller
	var caller projectHostCaller
	if hostID != "" {
		if a.docStore() == nil {
			d.err = "文档服务未就绪"
			return
		}
		if reason := a.projectHostActionReason(hostID); reason != "" {
			d.err = reason
			return
		}
		caller = a.projectHostCallerFor(hostID)
	} else {
		client = a.projectExec()
		if client == nil || a.docStore() == nil {
			d.err = "hc 未连接"
			return
		}
	}

	id := p.ID
	on := pathPickerOn(d.machine)
	// Counted before the save: workers whose cwd is the old path stop
	// matching the project once the new path is installed.
	workers := a.liveWorkersForProject(p)
	a.projectSaving = true
	seq := a.projectSaveSeq + 1
	a.projectSaveSeq = seq
	epoch := a.projectsEpoch
	store := a.docStore()
	d.err = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(),
			projectExecTimeout+readTimeout)
		defer cancel()
		var err error
		if caller != nil {
			err = validateProjectPathOnHost(ctx, caller, path)
		} else {
			err = ValidateProject(ctx, client, Project{ID: id, Machine: on, Path: path})
		}
		a.submit(func() {
			if a.projectSaveSeq != seq {
				// A reconnect or a newer round owns the busy flag now.
				return
			}
			a.projectSaving = false
			if a.projectsEpoch != epoch {
				// A reconnect superseded this check; the new server's list
				// must not receive the old server's project list.
				return
			}
			if a.docStore() != store {
				return
			}
			if err != nil {
				if d := &a.projectPathEdit; d.open && d.id == id {
					d.err = "路径验证失败：" + err.Error()
				}
				return
			}
			a.commitProjectPath(id, path, workers)
		})
	}()
}

// commitProjectPath installs a checked path and saves the list through
// saveProjectsList, so the baseline and the CAS merge protect entries
// another instance added. The project is looked up again: the list may have
// moved while the check ran.
func (a *App) commitProjectPath(id, path string, workers int) {
	index := -1
	for i := range a.projects {
		if a.projects[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		if d := &a.projectPathEdit; d.open && d.id == id {
			d.err = "项目已不存在"
		}
		return
	}
	next := append([]Project(nil), a.projects...)
	next[index].Path = path
	a.saveProjectsList(next, func() {
		a.closeProjectPathEdit()
		a.notify("项目路径已更新", false)
		if workers > 0 {
			a.notify("已运行的 worker 仍使用旧目录", false)
		}
		a.syncProjectCwd(id)
	})
}

// syncProjectCwd makes the chats bound to a project use its new path. An
// idle sidecar restarts at once. A running or starting sidecar is never
// cut: it is marked stale so syncChatOrchestratorProject and
// alignChatProject replace it once ready and its turns end.
func (a *App) syncProjectCwd(id string) {
	if id == "" {
		return
	}
	for _, ch := range a.chats {
		if ch.meta.ProjectID != id {
			continue
		}
		// Mark before the nil skip. A starting sidecar has no ch.orch yet,
		// and its ready callback compares orchProjectID to align itself;
		// clearing it here is what carries the new path there.
		ch.orchProjectID = ""
		if ch.orch == nil || ch.orchWorking || ch.orchStarting {
			continue
		}
		a.restartChatOrchestrator(ch)
	}
}

// projectPathEditPanel is the page body while a path is edited: the
// fixed machine, a read-only path with the directory chooser, and the
// error the last save showed. The path is never typed by hand.
func (a *App) projectPathEditPanel(c *ui.Context) {
	t := c.Theme()
	d := &a.projectPathEdit
	p, _ := a.projectByID(d.id)
	if d.hostID != "" {
		a.ensureProjectHostLink(d.hostID)
	}
	summary, summaryTip := a.projectTargetSummary(d.machine, d.hostID)
	ready, _ := a.projectTargetReady(d.machine, d.hostID)

	ui.Column(c).Gap(10).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconPencil).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("编辑路径")
			ui.Text(c, p.Name).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1).Tooltip(p.Name)
			ui.Icon(c, iconServer).FontSize(11).TextColor(t.TextMuted).Shrink(0).Tooltip("机器")
			ui.Text(c, summary).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().MaxWidth(160).Label("project path machine").
				Tooltip(summaryTip)
		})
		a.projectDirectoryRow(c, "project edit path", "browse project edit path", d.machine, d.hostID, a.openProjectPathPicker)
		if d.err != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
				ui.Text(c, d.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
					SingleLine().MinWidth(0).Grow(1).Label("project path error").Tooltip(d.err)
			})
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel project path", "取消",
				a.projectSaving, a.closeProjectPathEdit)
			iconButton(c, iconCheck, "save project path", "保存",
				a.projectSaving || !ready ||
					strings.TrimSpace(a.projectForm.Path) == "",
				a.saveProjectPath)
		})
	})
}

// selectProject delegates the session change to the project's own chat.
func (a *App) selectProject(id string) {
	if _, ok := a.projectByID(id); !ok {
		return
	}
	// Git/Files belong to the project, so an explicit project choice keeps
	// their column open on the new project's target.
	panelOpen, panelTab := a.git.open, a.inspector.tab
	if ch := a.active(); ch == nil || ch.meta.ProjectID != id {
		a.selectProjectChat(id)
	}
	a.followProjectPanel(panelOpen, panelTab)
	if a.projectSettingsOpen() {
		a.leaveProjectSettings()
		a.settingsOpen = false
	}
	a.syncGitPanel()
	a.syncFilesPanel()
	a.syncProjectMemoryPanel()
}

// projectsWithout copies projects without id. It is pure so the delete
// path can be tested without a document store.
func projectsWithout(projects []Project, id string) []Project {
	out := make([]Project, 0, len(projects))
	for _, p := range projects {
		if p.ID != id {
			out = append(out, p)
		}
	}
	return out
}

// deleteProject removes one entry and saves the list. Deleting the active
// project while a turn runs is refused, like a switch: the orchestrator
// would otherwise keep working under a project that is gone.
func (a *App) deleteProject(id string) {
	if a.projectSaving {
		return
	}
	if !a.projectsLoaded {
		a.loadProjects()
		a.notify("项目列表尚未加载", true)
		return
	}
	p, ok := a.projectByID(id)
	if !ok {
		return
	}
	if id == a.selectedProjectID && (a.orchWorking || a.orchStarting) {
		a.notify("编排器运行中，稍后再删除当前项目", true)
		return
	}
	if a.docStore() == nil {
		if a.remoteProjectHostID(p.Machine, p.HostID) != "" {
			a.notify("文档服务未就绪", true)
		} else {
			a.notify("hc 未连接", true)
		}
		return
	}

	next := projectsWithout(a.projects, id)
	// The person's terminals belong to the sidebar, not to a project: deleting
	// one never ends a running terminal.
	a.saveProjectsList(next, nil)
}

// createProject validates the directory on its target machine, then adds
// the project to the document. The form stays open on a failure so the
// person can correct the path.
func (a *App) createProject() {
	if a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		a.loadProjects()
		a.notify("项目列表尚未加载", true)
		return
	}
	f := &a.projectForm
	hostID := a.remoteProjectHostID(f.Machine, f.HostID)
	var client execCaller
	var caller projectHostCaller
	if hostID != "" {
		// A paired host needs the document store and its own link; hc is
		// not part of this path.
		if a.docStore() == nil {
			a.notify("文档服务未就绪", true)
			return
		}
		if reason := a.projectHostActionReason(hostID); reason != "" {
			a.notify(reason, true)
			return
		}
		caller = a.projectHostCallerFor(hostID)
	} else {
		client = a.projectExec()
		if client == nil || a.docStore() == nil {
			a.notify("hc 未连接", true)
			return
		}
	}

	path := strings.TrimSpace(f.Path)
	if path == "" {
		a.projectPathEdit.createErr = "路径不能为空"
		return
	}
	if !filepath.IsAbs(path) {
		a.projectPathEdit.createErr = "路径必须是绝对路径"
		return
	}
	name := cleanName(f.Name)
	if name == "" {
		// A direct caller may leave the field empty; the directory's base
		// name is the same suggestion the form pre-fills. The form itself
		// never submits an empty name.
		name = projectNameFromPath(path)
	}
	if name == "" {
		a.projectPathEdit.createNameErr = "名称不能为空"
		return
	}
	if len([]rune(name)) > maxProjectNameRunes {
		a.projectPathEdit.createNameErr = fmt.Sprintf("名称最多 %d 个字符", maxProjectNameRunes)
		return
	}
	if projectNameTaken(a.projects, name, "") {
		a.projectPathEdit.createNameErr = "项目名称已存在"
		return
	}
	machine := strings.TrimSpace(f.Machine)
	if machine == "local" {
		machine = ""
	}
	p := Project{
		ID:      newProjectID(),
		Name:    name,
		Machine: machine,
		HostID:  hostID,
		Path:    path,
		Created: time.Now().Unix(),
	}

	// The list is not copied here: the check runs off the UI thread while a
	// reconcile may install projects another instance added. The write
	// builds its list from a.projects when the check succeeds.
	a.projectSaving = true
	seq := a.projectSaveSeq + 1
	a.projectSaveSeq = seq
	epoch := a.projectsEpoch
	store := a.docStore()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(),
			projectExecTimeout+readTimeout)
		defer cancel()
		var err error
		if caller != nil {
			err = validateProjectPathOnHost(ctx, caller, path)
		} else {
			err = ValidateProject(ctx, client, p)
		}
		if err != nil {
			a.submit(func() {
				if a.projectSaveSeq != seq {
					// A reconnect or a newer round owns the busy flag now.
					return
				}
				a.projectSaving = false
				if a.projectsEpoch != epoch {
					return
				}
				// The path row carries the machine's answer; a toast would
				// hide which field to fix.
				a.projectPathEdit.createErr = "路径验证失败：" + err.Error()
			})
			return
		}
		a.submit(func() {
			if a.projectSaveSeq != seq {
				// A reconnect or a newer round owns the busy flag now.
				return
			}
			a.projectSaving = false
			if a.projectsEpoch != epoch {
				// A reconnect superseded this check; the new server's list
				// must not receive the old server's project list.
				return
			}
			if a.docStore() != store {
				return
			}
			// Read the list now, with the baseline and version that belong
			// to it: writing the snapshot taken before the check would
			// silently drop an entry a reconcile installed meanwhile.
			next := append(append([]Project{}, a.projects...), p)
			a.saveProjectsList(next, func() {
				a.projectForm = projectForm{Machine: "local"}
				a.projectPathEdit.createErr = ""
				a.projectPathEdit.createNameErr = ""
				a.projectPathEdit.createNameTouched = false
				a.projectPathEdit.createPathSeen = ""
			})
		})
	}()
}

// projectMismatch reports a run that does not belong to the active
// project. The run is only marked, never stopped or notified.
func (a *App) projectMismatch(r Run) (Project, bool) {
	p, ok := a.selectedProject()
	if !ok || MatchRun(p, r) {
		return Project{}, false
	}
	return p, true
}

// machineOptions is the machine Select's list: this machine, the machines
// hc knows, and any machine a project already names. current stays even
// before machine.list answers, so the Select never hides its own value.
func (a *App) machineOptions(current string) []string {
	opts := []string{"local"}
	seen := map[string]bool{"local": true}
	for _, m := range a.machines {
		if m.Name == "" || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		opts = append(opts, m.Name)
	}
	for _, p := range a.projects {
		if p.Machine != "" && !seen[p.Machine] {
			seen[p.Machine] = true
			opts = append(opts, p.Machine)
		}
	}
	if current != "" && !seen[current] {
		opts = append(opts, current)
	}
	return opts
}

// projectMachineOptions is the project form's machine Select list.
func (a *App) projectMachineOptions() []string {
	return a.machineOptions(a.projectForm.Machine)
}

// projectTargetOption is one choice in the project form's target chooser.
// key carries the identity kind explicitly, so a paired host can never be
// mistaken for an hc machine with the same name.
type projectTargetOption struct {
	key     string
	label   string
	machine string
	hostID  string
}

// projectFormTargetKey is the chooser's value for the current form.
func (a *App) projectFormTargetKey() string {
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		return "host:" + id
	}
	if machine := strings.TrimSpace(a.projectForm.Machine); machine != "" && machine != "local" {
		return "machine:" + machine
	}
	return "local"
}

// projectTargetOptions is the chooser's list: this machine, every paired
// jijm host, then the legacy hc machines. A paired host whose record is
// missing is not offered, and hosts keep their pairing identity rather than
// becoming machine names.
func (a *App) projectTargetOptions() []projectTargetOption {
	opts := []projectTargetOption{{key: "local", label: "本机"}}
	seen := map[string]bool{"local": true}
	for _, state := range a.remoteHostStates() {
		id := strings.TrimSpace(state.HostID)
		if id == "" || id == a.localDeviceID() {
			continue
		}
		key := "host:" + id
		if seen[key] {
			continue
		}
		seen[key] = true
		opts = append(opts, projectTargetOption{
			key: key, label: a.hostDisplayName(id), hostID: id,
		})
	}
	for _, machine := range a.machineOptions("") {
		if machine == "local" {
			continue
		}
		key := "machine:" + machine
		if seen[key] {
			continue
		}
		seen[key] = true
		opts = append(opts, projectTargetOption{key: key, label: machine, machine: machine})
	}
	return opts
}

// projectTargetOption finds one chooser value.
func (a *App) projectTargetOption(key string) (projectTargetOption, bool) {
	for _, opt := range a.projectTargetOptions() {
		if opt.key == key {
			return opt, true
		}
	}
	return projectTargetOption{}, false
}

// projectTargetLabel is what the chooser's trigger shows for key, including
// a current value that is no longer offered.
func (a *App) projectTargetLabel(key string) string {
	if id, ok := strings.CutPrefix(key, "host:"); ok {
		if name := strings.TrimSpace(a.hostDisplayName(id)); name != "" {
			return name
		}
		return id
	}
	if machine, ok := strings.CutPrefix(key, "machine:"); ok {
		return machine
	}
	return "本机"
}

// applyProjectTarget writes one chooser choice into the form. A directory
// only means something on the target it was chosen on, so a change clears
// the path and the name the path suggested.
func (a *App) applyProjectTarget(key string) {
	opt, ok := a.projectTargetOption(key)
	if !ok {
		return
	}
	f := &a.projectForm
	if f.Machine == opt.machine && f.HostID == opt.hostID {
		return
	}
	f.Machine, f.HostID = opt.machine, opt.hostID
	f.Path = ""
	st := &a.projectPathEdit
	st.createErr, st.createNameErr, st.createPathSeen = "", "", ""
	if !st.createNameTouched {
		f.Name = ""
	}
	if opt.hostID != "" {
		a.ensureProjectHostLink(opt.hostID)
		return
	}
	a.releaseProjectHostLinkIfUnused()
}

// workerMachineOptions is the new-worker host Select list.
func (a *App) workerMachineOptions() []string {
	return a.machineOptions(a.newWorker.On)
}

// formMachine is a project's stored machine as a Select shows it: this
// machine is "local", never the empty hc host.
func formMachine(machine string) string {
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return "local"
	}
	return machine
}

// settingsProjects is the project manager page. It keeps the old dialog's
// order — one inline editor, then the list — and the wider settings column
// gives the rows and fields the measure the dialog never had.
func (a *App) settingsProjects(c *ui.Context) {
	t := c.Theme()
	creating := &a.projectCreating
	panel := ui.Column(c).FillWidth().Gap(20).Label("projects page")
	wasSaving := ui.Local(panel, "saving", func() bool { return false })
	if *wasSaving && !a.projectSaving && a.projectForm.Path == "" && a.projectForm.Name == "" {
		*creating = false
	}
	*wasSaving = a.projectSaving
	panel.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d 个项目", len(a.projects))).
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
				Label("project count")
			ui.Spacer(c)
			btn := actionButton(c, actionNeutral, "新建项目", "new project", "新建项目",
				a.projectSaving || *creating || a.projectPathEdit.open || a.projectPathEdit.renameOpen,
				func() { *creating = true })
			btn.BorderWidth(0.5).BorderColor(t.Border)
		})
		switch {
		case a.projectPathEdit.open:
			a.projectEditorCard(c, "编辑路径", func() { a.projectPathEditPanel(c) })
		case a.projectPathEdit.renameOpen:
			a.projectEditorCard(c, "重命名", func() { a.projectRenamePanel(c) })
		case *creating:
			a.projectEditorCard(c, "新建项目", func() { a.projectCreateForm(c, t) })
		}
		a.projectList(c, t)
	})
}

// projectEditorCard frames the one inline form the page shows, so the list
// below keeps its place while a project is created or edited.
func (a *App) projectEditorCard(c *ui.Context, title string, body func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(10).Padding(12).Radius(8).
		Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).
		Label("project editor " + title).Children(func() {
		settingsGroupHeading(c, title)
		body()
	})
}

// projectList draws the rows or the empty state. The settings content is
// already a scroll view, so a long list scrolls with the page.
func (a *App) projectList(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Gap(2).Label("settings project list").Children(func() {
		projects := a.filteredProjects()
		if len(projects) == 0 {
			ui.Column(c).FillWidth().Padding(24, 16).Center().Gap(6).Children(func() {
				switch {
				case a.projectsLoading:
					a.spinner(c, "projects", t.TextMuted)
				case cleanName(a.sidebarFilter) != "":
					ui.Icon(c, iconSearch).FontSize(20).TextColor(t.TextMuted).Label("no matching projects")
					ui.Text(c, "没有匹配的项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					if ui.Button(c, "清空过滤").Label("clear project filter").
						FontSize(textSize(textInterface, 0)).Padding(3, 8).Radius(6).Clicked() {
						a.sidebarFilter = ""
					}
				default:
					ui.Icon(c, iconFolder).FontSize(20).TextColor(t.TextMuted).Label("empty projects")
					ui.Text(c, "还没有项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					ui.Text(c, "点「新建项目」选一个目录开始").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
				}
			})
			return
		}
		for _, p := range projects {
			a.projectSettingsRow(c, p)
		}
	})
}

// projectCreateForm is the create body: name, machine, directory, then the
// one submit that explains itself. Every refusal is under its field; the
// footer repeats the first reason beside the disabled action.
func (a *App) projectCreateForm(c *ui.Context, t *ui.Theme) {
	a.prefillProjectCreateName()
	ui.Column(c).Gap(10).FillWidth().Shrink(0).Label("new project form").Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconHash).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("名称")
				nameInput := ui.TextInput(c, &a.projectForm.Name).Label("project name").
					Tooltip("名称；留空时使用目录名").Placeholder("目录名").
					FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).AutoFocus().Disabled(a.projectSaving)
				if nameInput.Changed() {
					a.projectPathEdit.createNameTouched = true
					a.projectPathEdit.createNameErr = ""
				}
				a.projectPathEdit.createNameFocused = nameInput.Focused()
			})
			inlineFieldError(c, "project name error", a.projectCreateNameError())
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconServer).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("机器")
			a.projectTargetChooser(c, t)
			status, statusTip := a.projectTargetStatus(a.projectForm.Machine, a.projectForm.HostID)
			ui.Text(c, status).FontSize(textSize(textInterface, 0)).
				TextColor(a.projectTargetStatusColor(t, a.projectForm.Machine, a.projectForm.HostID)).
				Shrink(0).SingleLine().Tooltip(statusTip)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			a.projectDirectoryRow(c, "project path", "browse project path",
				a.projectForm.Machine, a.projectForm.HostID, a.openCreatePathPicker)
			inlineFieldError(c, "project path error", a.projectCreatePathError())
		})
		reason := a.projectCreateReason()
		if reason == "" && a.projectSaving {
			reason = "正在创建项目"
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if a.projectSaving {
				a.spinner(c, "saving-project", t.TextMuted)
			}
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
					MinWidth(0).Grow(1).Label("create project reason").Tooltip(reason)
			} else {
				ui.Spacer(c)
			}
			iconButton(c, iconEsc, "cancel new project", "取消新建", a.projectSaving,
				func() { a.projectCreating = false })
			tip := "新建项目"
			if reason != "" {
				tip += "\n" + reason
			}
			iconButton(c, iconCheck, "create project", tip, reason != "", a.createProject)
		})
	})
}

// projectRenamePanel renames one project in place. The name is the only
// field, and its error is drawn under it; the save stays disabled with the
// reason beside it until the name is usable.
func (a *App) projectRenamePanel(c *ui.Context) {
	t := c.Theme()
	st := &a.projectPathEdit
	ui.Column(c).Gap(10).FillWidth().Shrink(0).Label("rename project form").Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconPencil).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("重命名")
				in := ui.TextInput(c, &st.renameName).Label("rename project name").
					Tooltip("项目名称").FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).
					AutoFocus().Disabled(a.projectSaving)
				if in.Changed() {
					st.renameErr = ""
				}
				if in.Submitted() {
					a.saveProjectRename()
				}
			})
			errText := a.projectRenameError()
			if errText == "" {
				errText = st.renameErr
			}
			inlineFieldError(c, "rename project error", errText)
		})
		reason := a.projectRenameReason()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if a.projectSaving {
				a.spinner(c, "saving-project", t.TextMuted)
			}
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
					MinWidth(0).Grow(1).Label("rename project reason").Tooltip(reason)
			} else {
				ui.Spacer(c)
			}
			iconButton(c, iconEsc, "cancel project rename", "取消重命名", a.projectSaving,
				a.closeProjectRename)
			tip := "保存名称"
			if reason != "" {
				tip += "\n" + reason
			}
			iconButton(c, iconCheck, "save project rename", tip, reason != "", a.saveProjectRename)
		})
	})
}

// Keep directory values selectable and copyable, without an empty input box.
// The browse action is only offered where the directory can actually be
// read: this machine, an hc machine, or a paired host that is online.
func (a *App) projectDirectoryRow(c *ui.Context, label, browseLabel, machine, hostID string, browse func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(34).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconFolder).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0)
		summary, summaryTip := a.projectTargetSummary(machine, hostID)
		tip := strings.TrimSpace(a.projectForm.Path)
		if tip == "" {
			tip = "选择目录\n" + summary
		}
		ui.TextInputBase(c, &a.projectForm.Path).Label(label).ReadOnly(true).
			FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).Padding(5, 0).
			MinWidth(0).Grow(1).Tooltip(tip)
		ready, reason := a.projectTargetReady(machine, hostID)
		browseTip := "选择目录\n" + summary
		if detail := strings.TrimSpace(summaryTip); detail != "" {
			browseTip = "选择目录\n" + detail
		}
		if reason != "" {
			browseTip += "\n" + reason
		}
		iconButton(c, iconFolder, browseLabel, browseTip,
			a.projectSaving || !ready, browse)
	})
}

// projectTargetChooser is the create form's target control: this machine,
// every paired jijm host, then legacy hc machines. The choice keeps its
// identity kind, so a host is never stored as a machine name.
func (a *App) projectTargetChooser(c *ui.Context, t *ui.Theme) {
	choice := a.projectFormTargetKey()
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		a.ensureProjectHostLink(id)
	}
	sel := ui.SelectBase(c, &choice)
	trigger := sel.Trigger.Label("machine").Tooltip("项目所在机器或 host").
		FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).Disabled(a.projectSaving)
	trigger.Children(func() {
		ui.Text(c, a.projectTargetLabel(choice)).FontSize(textSize(textInterface, 0)).TextColor(t.Text).
			SingleLine().MinWidth(0).Grow(1)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if trigger.Hovered() && !a.projectSaving {
		trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, opt := range a.projectTargetOptions() {
			item := sel.Item(opt.key).Padding(4, 6).Radius(4).
				Label("project target " + opt.key).Tooltip(opt.label)
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				ui.Icon(c, iconServer).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, opt.label).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
				if opt.hostID != "" {
					word, _, _ := projectHostStatus(opt.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
					ui.Text(c, word).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
				}
			})
		}
	})
	if sel.Trigger.Changed() {
		a.applyProjectTarget(choice)
	}
}

// projectSettingsRow is one project plus its rename and delete glyphs. The
// row itself selects the project; the glyphs are siblings so the clicks
// never nest. The path is shown read-only, and a remote project names its
// machine.
func (a *App) projectSettingsRow(c *ui.Context, p Project) {
	t := c.Theme()
	selected := p.ID == a.selectedProjectID
	color := t.TextMuted
	if selected {
		color = t.Text
	}
	hostLabel := projectHostLabel(p, a.localDeviceID(), a.hostDisplayName)
	unpaired := projectHostUnpaired(p, a.localDeviceID(), a.remoteHostStates())
	hostText, hostTip, hostWidth := hostLabel, hostLabel, float32(100)
	rowTip := p.Name + "\n" + hostLabel
	if unpaired {
		hostText += projectHostUnpairedSuffix
		hostTip = hostText + "\n" + projectHostUnpairedModalTip
		hostWidth = 130
		rowTip += "\n" + projectHostUnpairedModalTip
	}
	if hostID := a.remoteProjectHostID(p.Machine, p.HostID); hostID != "" {
		// The row's visible text keeps its host label; the state is one
		// more line in the tooltip.
		word, tip, _ := projectHostStatus(hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		rowTip += "\n" + word
		if !unpaired {
			hostTip = hostLabel + "\n" + tip
		}
	}
	rowTip += "\n" + p.Path

	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Padding(4).Children(func() {
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Padding(6, 4).Radius(4).Gap(10).
			Label("project row " + p.Name).Tooltip(rowTip).Children(func() {
			glyph := iconFolder
			if selected {
				glyph = iconCheck
			}
			ui.Icon(c, glyph).FontSize(14).TextColor(color).Shrink(0)
			ui.Column(c).Gap(5).MinWidth(0).Grow(1).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.Name).FontSize(textSize(textInterface, 1)).TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
					host := ui.Text(c, hostText).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
						SingleLine().MaxWidth(hostWidth).Tooltip(hostTip)
					// "local" also names the composer's host; give this
					// row's copy its own accessibility handle so it stays
					// scoped to the project.
					if hostText == "local" {
						host.Label("project host " + p.Name)
					}
				})
				ui.Text(c, p.Path).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
					Font("monospace").SingleLine().MinWidth(0).Tooltip(p.Path)
			})
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("编辑路径").Chosen() {
				a.openProjectPathEdit(p)
			}
			if m.Item("重命名").Chosen() {
				a.openProjectRename(p)
			}
			m.Separator()
			if m.Item("删除").Chosen() {
				a.requestDeleteProject(p.ID)
			}
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.selectProject(p.ID)
		}
		iconButton(c, iconFolder, "edit path project "+p.Name, "编辑路径",
			a.projectSaving, func() { a.openProjectPathEdit(p) })
		iconButton(c, iconPencil, "rename project "+p.Name, "重命名项目",
			a.projectSaving, func() { a.openProjectRename(p) })
		iconButton(c, iconTrash, "delete project "+p.Name, "删除项目",
			a.projectSaving, func() { a.requestDeleteProject(p.ID) })
	})
}
