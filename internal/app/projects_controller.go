package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"

	"jijm/internal/i18n"
)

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

func (a *App) selectedProject() (Project, bool) {
	return a.projectByID(a.selectedProjectID)
}

func machineStatusWord(state string) string {
	switch state {
	case "connected":
		return i18n.T("Connected", "已连接")
	case "connecting":
		return i18n.T("Connecting", "连接中")
	case "needs_login":
		return i18n.T("Sign-in needed", "需要登录")
	case "unreachable":
		return i18n.T("Unreachable", "不可达")
	case "disconnected":
		return i18n.T("Not connected", "未连接")
	case "unknown", "":
		return i18n.T("Unknown status", "状态未知")
	}
	return i18n.T("Unknown", "未知")
}

func machineStateLabel(state string) string { return machineStatusWord(state) }

func (a *App) machineStatus(machine string) (label, tip string) {
	name := formMachine(machine)
	if name == "local" {
		return i18n.T("This Mac", "本机"), i18n.T("local · This Mac", "local · 本机")
	}
	for _, m := range a.machines {
		if m.Name == name {
			return machineStatusWord(m.State), machineTip(m)
		}
	}
	return i18n.T("Unknown", "未知"), name + "\n未在机器列表中找到"
}

func (a *App) machineSummary(machine string) string {
	name := formMachine(machine)
	label, _ := a.machineStatus(machine)
	return name + " · " + label
}

func (a *App) remoteProjectHostID(machine, hostID string) string {
	if strings.TrimSpace(hostID) == "" || hostID == a.localDeviceID() {
		hostID = a.localExecutionHostID()
	}
	return projectHostBinding(machine, hostID, a.localDeviceID())
}

func projectPathIsLocal(machine, hostID, localDeviceID string) bool {
	machine = strings.TrimSpace(machine)
	if machine != "" && machine != "local" {
		return false
	}
	return projectHostBinding(machine, hostID, localDeviceID) == ""
}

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

func projectHostName(hostID string, nameOf func(string) string) string {
	if nameOf != nil {
		if name := strings.TrimSpace(nameOf(hostID)); name != "" {
			return name
		}
	}
	return hostID
}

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
			return i18n.T("Online", "在线"), name + "\n已连接", true
		}
		tip = name + "\n未连接"
		if err := strings.TrimSpace(state.LastError); err != "" {
			tip += "\n" + err
		}
		return i18n.T("Offline", "离线"), tip, true
	}
	return i18n.T("Not paired", "未配对"), name + "\n" + projectHostUnpairedModalTip, true
}

func projectHostSummary(hostID, localID string, nameOf func(string) string, states []RemoteHostState) (label, tip string, ok bool) {
	word, tip, ok := projectHostStatus(hostID, localID, nameOf, states)
	if !ok {
		return "", "", false
	}
	return projectHostName(hostID, nameOf) + " · " + word, tip, true
}

func (a *App) projectTargetSummary(machine, hostID string) (label, tip string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		label, tip, _ := projectHostSummary(id, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return label, tip
	}
	label, tip = a.machineStatus(machine)
	return formMachine(machine) + " · " + label, tip
}

func (a *App) projectTargetStatus(machine, hostID string) (label, tip string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		word, tip, _ := projectHostStatus(id, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return word, tip
	}
	return a.machineStatus(machine)
}

func (a *App) projectTargetReady(machine, hostID string) (bool, string) {
	if id := a.remoteProjectHostID(machine, hostID); id != "" {
		reason := a.projectHostActionReason(id)
		return reason == "", reason
	}
	if a.hc == nil {
		return false, i18n.T("hc not connected", "hc 未连接")
	}
	return true, ""
}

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

func (a *App) projectCreateNameError() string {
	name := cleanName(a.projectForm.Name)
	switch {
	case name == "":
		return i18n.T("Name cannot be empty", "名称不能为空")
	case len([]rune(name)) > maxProjectNameRunes:
		return fmt.Sprintf(i18n.T("Name is at most %d characters", "名称最多 %d 个字符"), maxProjectNameRunes)
	case projectNameTaken(a.projects, name, ""):
		return i18n.T("A project with this name already exists", "项目名称已存在")
	}
	return a.projectPathEdit.createNameErr
}

func (a *App) projectCreatePathError() string {
	path := strings.TrimSpace(a.projectForm.Path)
	switch {
	case path == "":
		return i18n.T("Path cannot be empty", "路径不能为空")
	case !filepath.IsAbs(path):
		return i18n.T("Path must be absolute", "路径必须是绝对路径")
	}
	return a.projectPathEdit.createErr
}

func (a *App) projectCreateReason() string {
	switch {
	case !a.projectsLoaded:
		return i18n.T("Project list not loaded yet", "项目列表尚未加载")
	case a.projectsLoading:
		return i18n.T("Reading project list", "正在读取项目列表")
	case a.projectSaving:
		return i18n.T("Creating project", "正在创建项目")
	}
	f := &a.projectForm
	if id := a.remoteProjectHostID(f.Machine, f.HostID); id != "" {

		if a.docStore() == nil {
			return i18n.T("Document service not ready", "文档服务未就绪")
		}
		if reason := a.projectHostActionReason(id); reason != "" {
			return reason
		}
	} else if a.hc == nil {
		return i18n.T("hc not connected", "hc 未连接")
	}
	if err := a.projectCreateNameError(); err != "" {
		return err
	}
	return a.projectCreatePathError()
}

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

func (a *App) projectRenameError() string {
	st := &a.projectPathEdit
	name := cleanName(st.renameName)
	switch {
	case name == "":
		return i18n.T("Name cannot be empty", "名称不能为空")
	case len([]rune(name)) > maxProjectNameRunes:
		return fmt.Sprintf(i18n.T("Name is at most %d characters", "名称最多 %d 个字符"), maxProjectNameRunes)
	case projectNameTaken(a.projects, name, st.renameID):
		return i18n.T("A project with this name already exists", "项目名称已存在")
	}
	return ""
}

func (a *App) projectRenameReason() string {
	st := &a.projectPathEdit
	switch {
	case !a.projectsLoaded:
		return i18n.T("Project list not loaded yet", "项目列表尚未加载")
	case a.projectsLoading:
		return i18n.T("Reading project list", "正在读取项目列表")
	case a.projectSaving:
		return i18n.T("Saving", "正在保存")
	case a.docStore() == nil:

		if p, ok := a.projectByID(st.renameID); ok &&
			a.remoteProjectHostID(p.Machine, p.HostID) != "" {
			return i18n.T("Document service not ready", "文档服务未就绪")
		}
		return i18n.T("hc not connected", "hc 未连接")
	}
	return a.projectRenameError()
}

type docLoadMode int

const (
	loadOnce docLoadMode = iota

	loadOnChange

	loadAlways
)

func (a *App) loadProjects() { a.fetchProjects(loadOnce) }

func (a *App) refreshProjects() { a.fetchProjects(loadOnChange) }

func (a *App) reloadProjects() { a.fetchProjects(loadAlways) }

func (a *App) fetchProjects(mode docLoadMode) {
	if a.projectsLoading {
		a.projectsLoadAgain = true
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

				return
			}
			a.projectsLoading = false
			defer a.finishProjectsLoad()
			if a.docStore() != client {

				return
			}
			if err != nil {

				if !a.projectsLoadErrShown && !errors.Is(err, errRemoteChatOffline) {
					a.projectsLoadErrShown = true
					a.notify(i18n.T("Failed to read project list: ", "读取项目列表失败：")+err.Error(), true)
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

func (a *App) finishProjectsLoad() {
	if !a.projectsLoadAgain {
		return
	}
	a.projectsLoadAgain = false
	a.fetchProjects(loadOnChange)
}

func (a *App) resetProjectDocuments() {
	a.projectsLoaded = false
	a.projectsVersion = 0
	a.projectsBaseline = nil
	a.projectsLoading = false
	a.projectsLoadAgain = false
	a.projectSaving = false
	a.projectsLoadErrShown = false
	a.projectsEpoch++

	a.projectSaveSeq++
}

func (a *App) applyReloadedProjects(remote []Project, version uint64) {
	merged, conflicts := mergeProjects(a.projectsBaseline, a.projects, remote)
	a.projectsBaseline = cloneProjects(remote)
	a.applyProjects(merged, version)
	if conflicts > 0 {
		a.notify(i18n.T("Project list merged with remote; conflicts take the remote version", "项目列表已与远端合并，冲突项以远端为准"), false)
	}
	if !core.SameDocList(merged, remote, projectID, sameProject) {
		a.saveProjectsList(merged, nil)
	}
}

func (a *App) saveProjectsList(next []Project, onSaved func()) {
	if a.projectSaving {

		return
	}
	store := a.docStore()
	if store == nil {
		a.notify(i18n.T("hc not connected", "hc 未连接"), true)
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

				return
			}

			a.projectSaving = false
			if a.projectsEpoch != epoch {

				return
			}
			if a.docStore() != store {

				return
			}
			if err != nil {
				a.notify(i18n.T("Failed to save project: ", "保存项目失败：")+err.Error(), true)
				return
			}
			a.projectsBaseline = cloneProjects(result.Items)
			a.applyProjects(result.Items, result.Version)
			if result.Conflicts > 0 {
				a.notify(i18n.T("Project list merged with remote; conflicts take the remote version", "项目列表已与远端合并，冲突项以远端为准"), false)
			}
			if onSaved != nil {
				onSaved()
			}
		})
	}()
}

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
}

func (a *App) openSettingsProjects() {
	if !a.settingsOpen {
		a.openSettings()
	}
	a.settingsForm.section = settingsSectionProjects
	a.prepareProjectSettings()
	a.loadProjects()
}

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

func (a *App) projectSettingsOpen() bool {
	return a.settingsOpen && a.settingsForm.section == settingsSectionProjects
}

func (a *App) leaveProjectSettings() {
	a.closeProjectPathEdit()
	a.closeProjectRename()
	a.projectCreating = false
	a.releaseProjectHostLinkIfUnused()
}

type projectPathEditState struct {
	open    bool
	id      string
	machine string
	hostID  string
	err     string
	stash   projectForm

	createErr     string
	createNameErr string

	createNameTouched bool
	createNameFocused bool
	createPathSeen    string

	renameOpen bool
	renameID   string
	renameName string
	renameErr  string
}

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

func (a *App) closeProjectPathEdit() {
	if !a.projectPathEdit.open {
		return
	}
	a.projectForm = a.projectPathEdit.stash
	a.projectPathEdit = projectPathEditState{}
	a.releaseProjectHostLinkIfUnused()
}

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

func (a *App) saveProjectRename() {
	st := &a.projectPathEdit
	if !st.renameOpen || a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		st.renameErr = i18n.T("Project list not loaded yet", "项目列表尚未加载")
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
		st.renameErr = i18n.T("Project no longer exists", "项目已不存在")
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

func (a *App) openProjectPathPicker() {
	d := &a.projectPathEdit
	if id := a.remoteProjectHostID(d.machine, d.hostID); id != "" {
		a.openHostPathPicker(pathPickerProjectPath, id)
		return
	}
	a.openPathPicker(pathPickerProjectPath, pathPickerOn(d.machine))
}

func (a *App) openCreatePathPicker() {
	f := &a.projectForm
	if id := a.remoteProjectHostID(f.Machine, f.HostID); id != "" {
		a.openHostPathPicker(pathPickerProjectPath, id)
		return
	}
	a.openPathPicker(pathPickerProjectPath, pathPickerOn(f.Machine))
}

func (a *App) projectExec() execCaller {
	if a.execOverride != nil {
		return a.execOverride
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) saveProjectPath() {
	d := &a.projectPathEdit
	if !d.open || a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		d.err = i18n.T("Project list not loaded yet", "项目列表尚未加载")
		return
	}
	path := strings.TrimSpace(a.projectForm.Path)
	switch {
	case path == "":
		d.err = i18n.T("Project path cannot be empty", "项目路径不能为空")
		return
	case !filepath.IsAbs(path):
		d.err = i18n.T("Project path must be absolute", "项目路径必须是绝对路径")
		return
	}
	p, ok := a.projectByID(d.id)
	if !ok {
		d.err = i18n.T("Project no longer exists", "项目已不存在")
		return
	}

	hostID := a.remoteProjectHostID(d.machine, d.hostID)
	var client execCaller
	var caller projectHostCaller
	if hostID != "" {
		if a.docStore() == nil {
			d.err = i18n.T("Document service not ready", "文档服务未就绪")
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
			d.err = i18n.T("hc not connected", "hc 未连接")
			return
		}
	}

	id := p.ID
	on := pathPickerOn(d.machine)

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

				return
			}
			a.projectSaving = false
			if a.projectsEpoch != epoch {

				return
			}
			if a.docStore() != store {
				return
			}
			if err != nil {
				if d := &a.projectPathEdit; d.open && d.id == id {
					d.err = i18n.T("Path validation failed: ", "路径验证失败：") + err.Error()
				}
				return
			}
			a.commitProjectPath(id, path, workers)
		})
	}()
}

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
			d.err = i18n.T("Project no longer exists", "项目已不存在")
		}
		return
	}
	next := append([]Project(nil), a.projects...)
	next[index].Path = path
	a.saveProjectsList(next, func() {
		a.closeProjectPathEdit()
		a.notify(i18n.T("Project path updated", "项目路径已更新"), false)
		if workers > 0 {
			a.notify(i18n.T("Running workers still use the old directory", "已运行的 worker 仍使用旧目录"), false)
		}
	})
}

func (a *App) selectProject(id string) {
	if _, ok := a.projectByID(id); !ok {
		return
	}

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

func projectsWithout(projects []Project, id string) []Project {
	out := make([]Project, 0, len(projects))
	for _, p := range projects {
		if p.ID != id {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) deleteProject(id string) {
	if a.projectSaving {
		return
	}
	if !a.projectsLoaded {
		a.loadProjects()
		a.notify(i18n.T("Project list not loaded yet", "项目列表尚未加载"), true)
		return
	}
	p, ok := a.projectByID(id)
	if !ok {
		return
	}
	if a.docStore() == nil {
		if a.remoteProjectHostID(p.Machine, p.HostID) != "" {
			a.notify(i18n.T("Document service not ready", "文档服务未就绪"), true)
		} else {
			a.notify(i18n.T("hc not connected", "hc 未连接"), true)
		}
		return
	}

	next := projectsWithout(a.projects, id)

	a.saveProjectsList(next, nil)
}

func (a *App) createProject() {
	if a.projectSaving || a.projectsLoading {
		return
	}
	if !a.projectsLoaded {
		a.loadProjects()
		a.notify(i18n.T("Project list not loaded yet", "项目列表尚未加载"), true)
		return
	}
	f := &a.projectForm
	hostID := a.remoteProjectHostID(f.Machine, f.HostID)
	var client execCaller
	var caller projectHostCaller
	if hostID != "" {

		if a.docStore() == nil {
			a.notify(i18n.T("Document service not ready", "文档服务未就绪"), true)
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
			a.notify(i18n.T("hc not connected", "hc 未连接"), true)
			return
		}
	}

	path := strings.TrimSpace(f.Path)
	if path == "" {
		a.projectPathEdit.createErr = i18n.T("Path cannot be empty", "路径不能为空")
		return
	}
	if !filepath.IsAbs(path) {
		a.projectPathEdit.createErr = i18n.T("Path must be absolute", "路径必须是绝对路径")
		return
	}
	name := cleanName(f.Name)
	if name == "" {

		name = projectNameFromPath(path)
	}
	if name == "" {
		a.projectPathEdit.createNameErr = i18n.T("Name cannot be empty", "名称不能为空")
		return
	}
	if len([]rune(name)) > maxProjectNameRunes {
		a.projectPathEdit.createNameErr = fmt.Sprintf(i18n.T("Name is at most %d characters", "名称最多 %d 个字符"), maxProjectNameRunes)
		return
	}
	if projectNameTaken(a.projects, name, "") {
		a.projectPathEdit.createNameErr = i18n.T("A project with this name already exists", "项目名称已存在")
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

					return
				}
				a.projectSaving = false
				if a.projectsEpoch != epoch {
					return
				}

				a.projectPathEdit.createErr = i18n.T("Path validation failed: ", "路径验证失败：") + err.Error()
			})
			return
		}
		a.submit(func() {
			if a.projectSaveSeq != seq {

				return
			}
			a.projectSaving = false
			if a.projectsEpoch != epoch {

				return
			}
			if a.docStore() != store {
				return
			}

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

func (a *App) projectMismatch(r Run) (Project, bool) {
	p, ok := a.selectedProject()
	if !ok || MatchRun(p, r) {
		return Project{}, false
	}
	return p, true
}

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

func (a *App) projectMachineOptions() []string {
	return a.machineOptions(a.projectForm.Machine)
}

type projectTargetOption struct {
	key     string
	label   string
	machine string
	hostID  string
}

func (a *App) projectFormTargetKey() string {
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		return "host:" + id
	}
	if machine := strings.TrimSpace(a.projectForm.Machine); machine != "" && machine != "local" {
		return "machine:" + machine
	}
	return "local"
}

func (a *App) projectTargetOptions() []projectTargetOption {
	local := projectTargetOption{key: "local", label: i18n.T("This Mac", "本机")}
	if id := a.localExecutionHostID(); id != "" {
		local.key, local.hostID = "host:"+id, id
	}
	opts := []projectTargetOption{local}
	seen := map[string]bool{local.key: true}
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

func (a *App) projectTargetOption(key string) (projectTargetOption, bool) {
	for _, opt := range a.projectTargetOptions() {
		if opt.key == key {
			return opt, true
		}
	}
	return projectTargetOption{}, false
}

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
	return i18n.T("This Mac", "本机")
}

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

func (a *App) workerMachineOptions() []string {
	return a.machineOptions(a.newWorker.On)
}

func formMachine(machine string) string {
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return "local"
	}
	return machine
}
