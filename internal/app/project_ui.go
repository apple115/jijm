package app

import (
	"context"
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
}

// applyReloadedProjects merges a document read after a reconnect or a
// version change with the local list, preserving unsaved local changes.
// The remote copy is the baseline for the next write.
func (a *App) applyReloadedProjects(remote []Project, version uint64) {
	merged, conflicts := mergeDocList(a.projectsBaseline, a.projects, remote, projectID)
	a.projectsBaseline = cloneProjects(remote)
	a.applyProjects(merged, version)
	if conflicts > 0 {
		a.notify("项目列表已与远端合并，冲突项以远端为准", false)
	}
	if !sameDocList(merged, remote, projectID) {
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
	epoch := a.projectsEpoch

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		result, err := SaveProjects(ctx, store, next, version, baseline)
		a.submit(func() {
			if a.projectsEpoch != epoch {
				// A reconnect superseded this write; its result carries the
				// old server's version and must not become the new state.
				return
			}
			a.projectSaving = false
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
	// A project path change moves the shell target, and a removed project
	// moves the active chat back to its chat scope. Neither may retarget the
	// running terminal, so the previous scope's shell is parked here.
	a.syncShellScope()
	a.syncOrchestratorProject()
	a.syncGitPanel()
	a.syncFilesPanel()
}

// openProjectModal shows the list and form, loading the document if the
// connection did not deliver it yet.
func (a *App) openProjectModal() {
	a.closeProjectPathEdit()
	a.projectCreating = false
	if a.projectForm.Machine == "" {
		a.projectForm.Machine = "local"
	}
	a.projectModalOpen = true
	a.loadProjects()
}

// projectPathEditState is the projects modal's path editor. The path being
// edited lives in projectForm.Path, which the project.path picker writes;
// stash keeps the create form it replaced so closing restores it.
type projectPathEditState struct {
	open    bool
	id      string
	machine string
	err     string
	stash   projectForm
}

// openProjectPathEdit starts editing one project's path. The project's
// machine is fixed: a path only means something on the machine it was
// checked on.
func (a *App) openProjectPathEdit(p Project) {
	if a.projectSaving {
		return
	}
	if a.projectPathEdit.open {
		a.closeProjectPathEdit()
	}
	machine := formMachine(p.Machine)
	stash := a.projectForm
	a.projectForm = projectForm{Name: p.Name, Machine: machine, Path: p.Path}
	a.projectPathEdit = projectPathEditState{
		open:    true,
		id:      p.ID,
		machine: machine,
		stash:   stash,
	}
}

// closeProjectPathEdit drops the editor and gives the create form back.
func (a *App) closeProjectPathEdit() {
	if !a.projectPathEdit.open {
		return
	}
	a.projectForm = a.projectPathEdit.stash
	a.projectPathEdit = projectPathEditState{}
}

// openProjectPathPicker browses the edited project's machine, never this
// machine for a remote project.
func (a *App) openProjectPathPicker() {
	a.openPathPicker(pathPickerProjectPath, pathPickerOn(a.projectPathEdit.machine))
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
	client := a.projectExec()
	if client == nil || a.docStore() == nil {
		d.err = "hc 未连接"
		return
	}

	id := p.ID
	on := pathPickerOn(d.machine)
	// Counted before the save: workers whose cwd is the old path stop
	// matching the project once the new path is installed.
	workers := a.liveWorkersForProject(p)
	a.projectSaving = true
	epoch := a.projectsEpoch
	store := a.docStore()
	d.err = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(),
			projectExecTimeout+readTimeout)
		defer cancel()
		err := ValidateProject(ctx, client, Project{ID: id, Machine: on, Path: path})
		a.submit(func() {
			if a.projectsEpoch != epoch {
				// A reconnect superseded this check; the new server's list
				// must not receive the old server's project list.
				return
			}
			a.projectSaving = false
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

// projectPathEditPanel is the modal's body while a path is edited: the
// fixed machine, a read-only path with the directory chooser, and the
// error the last save showed. The path is never typed by hand.
func (a *App) projectPathEditPanel(c *ui.Context) {
	t := c.Theme()
	d := &a.projectPathEdit
	p, _ := a.projectByID(d.id)

	ui.Column(c).Gap(10).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconPencil).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("编辑路径")
			ui.Text(c, p.Name).FontSize(12).SingleLine().MinWidth(0).Grow(1).Tooltip(p.Name)
			ui.Icon(c, iconServer).FontSize(11).TextColor(t.TextMuted).Shrink(0).Tooltip("机器")
			ui.Text(c, d.machine).FontSize(12).TextColor(t.TextMuted).
				SingleLine().MaxWidth(100).Tooltip(d.machine)
		})
		a.projectDirectoryRow(c, "project edit path", "browse project edit path", d.machine, a.openProjectPathPicker)
		if d.err != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger).
					SingleLine().MinWidth(0).Grow(1).Label("project path error").Tooltip(d.err)
			})
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel project path", "取消",
				a.projectSaving, a.closeProjectPathEdit)
			iconButton(c, iconCheck, "save project path", "保存",
				a.projectSaving || a.hc == nil ||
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
	if ch := a.active(); ch == nil || ch.meta.ProjectID != id {
		a.selectProjectChat(id)
	}
	a.closeProjectPathEdit()
	a.projectModalOpen = false
	a.syncGitPanel()
	a.syncFilesPanel()
	a.syncShellScope()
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
		a.notify("hc 未连接", true)
		return
	}

	next := projectsWithout(a.projects, id)
	a.saveProjectsList(next, func() {
		// The project is gone from the document, so its scope can never be
		// active again; its parked terminal would otherwise live until quit.
		a.closeParkedShells(shellScopePrefix("project:" + p.ID + ":" + p.Machine + ":" + p.Path))
	})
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
	client := a.projectExec()
	if client == nil || a.docStore() == nil {
		a.notify("hc 未连接", true)
		return
	}

	f := &a.projectForm
	path := strings.TrimSpace(f.Path)
	if path == "" {
		a.notify("项目路径不能为空", true)
		return
	}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = filepath.Base(filepath.Clean(path))
	}
	machine := strings.TrimSpace(f.Machine)
	if machine == "local" {
		machine = ""
	}
	p := Project{
		ID:      newProjectID(),
		Name:    name,
		Machine: machine,
		Path:    path,
		Created: time.Now().Unix(),
	}

	// The list is not copied here: the check runs off the UI thread while a
	// reconcile may install projects another instance added. The write
	// builds its list from a.projects when the check succeeds.
	a.projectSaving = true
	epoch := a.projectsEpoch
	store := a.docStore()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(),
			projectExecTimeout+readTimeout)
		defer cancel()
		if err := ValidateProject(ctx, client, p); err != nil {
			a.submit(func() {
				if a.projectsEpoch != epoch {
					return
				}
				a.projectSaving = false
				a.notify("项目验证失败："+err.Error(), true)
			})
			return
		}
		a.submit(func() {
			if a.projectsEpoch != epoch {
				// A reconnect superseded this check; the new server's list
				// must not receive the old server's project list.
				return
			}
			a.projectSaving = false
			if a.docStore() != store {
				return
			}
			// Read the list now, with the baseline and version that belong
			// to it: writing the snapshot taken before the check would
			// silently drop an entry a reconcile installed meanwhile.
			next := append(append([]Project{}, a.projects...), p)
			a.saveProjectsList(next, func() {
				a.projectForm = projectForm{Machine: "local"}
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

// projectPane keeps project management beside the visible project/chat tree.
func (a *App) projectPane(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(4, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Padding(5, 8).Radius(6).
			Label("project section").Tooltip("管理项目").Children(func() {
			ui.Icon(c, iconProjects).FontSize(13).TextColor(t.TextMuted)
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.openProjectModal()
		}
		iconButton(c, iconPlus, "new project sidebar", "新建项目", a.projectSaving, func() {
			a.openProjectModal()
			a.projectCreating = true
		})
	})
}

// projectsView keeps the list primary; the create form opens explicitly.
func (a *App) projectsView(c *ui.Context) {
	managementDialog(c, &a.projectModalOpen, "projects dialog", func(width, height float32, panel ui.Element) {
		t := c.Theme()
		creating := &a.projectCreating
		wasSaving := ui.Local(panel, "saving", func() bool { return false })
		if *wasSaving && !a.projectSaving && a.projectForm.Path == "" && a.projectForm.Name == "" {
			*creating = false
		}
		*wasSaving = a.projectSaving
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, iconFolder).FontSize(17).TextColor(t.TextMuted).Label("projects").Tooltip("项目")
			ui.Spacer(c)
			iconButton(c, iconPlus, "new project", "新建项目", a.projectSaving || *creating || a.projectPathEdit.open,
				func() { *creating = true })
			iconButton(c, iconEsc, "close projects", "关闭", false,
				func() { a.projectModalOpen = false })
		})
		dialogRule(c)

		editing := a.projectPathEdit.open || *creating
		listHeight := min(float32(300), height-48)
		if editing {
			listHeight = min(listHeight, max(float32(56), height-232))
		}
		ui.Scroll(c).FillWidth().MaxHeight(listHeight).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				projects := a.filteredProjects()
				if len(projects) == 0 {
					ui.Column(c).Height(64).Center().Children(func() {
						switch {
						case a.projectsLoading:
							a.spinner(c, "projects", t.TextMuted)
						case cleanName(a.sidebarFilter) != "":
							ui.Icon(c, iconSearch).FontSize(20).TextColor(t.TextMuted).Label("no matching projects")
						default:
							ui.Icon(c, iconFolder).FontSize(20).TextColor(t.TextMuted).Label("empty projects")
						}
					})
				}
				for _, p := range projects {
					a.projectModalRow(c, p)
				}
			})
		})

		if a.projectPathEdit.open {
			dialogRule(c)
			a.projectPathEditPanel(c)
		} else if *creating {
			dialogRule(c)
			ui.Column(c).Gap(10).FillWidth().Shrink(0).Label("new project form").Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconHash).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("名称")
					ui.TextInput(c, &a.projectForm.Name).Label("project name").Tooltip("名称；留空使用目录名").
						FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).AutoFocus().Disabled(a.projectSaving)
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconServer).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("机器")
					// A directory is only valid on the machine it was chosen on.
					if ui.Select(c, &a.projectForm.Machine, a.projectMachineOptions()).
						Label("machine").Tooltip("机器").FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).
						Disabled(a.projectSaving).Changed() {
						a.projectForm.Path = ""
					}
				})
				a.projectDirectoryRow(c, "project path", "browse project path", a.projectForm.Machine, func() {
					a.openPathPicker(pathPickerProjectPath, pathPickerOn(a.projectForm.Machine))
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if a.projectSaving {
						a.spinner(c, "saving-project", t.TextMuted)
					}
					ui.Spacer(c)
					iconButton(c, iconEsc, "cancel new project", "取消新建", a.projectSaving,
						func() { *creating = false })
					iconButton(c, iconCheck, "create project", "新建项目",
						a.hc == nil || a.projectSaving || a.projectsLoading || strings.TrimSpace(a.projectForm.Path) == "",
						a.createProject)
				})
			})
		}
	})
}

// Keep directory values selectable and copyable, without an empty input box.
func (a *App) projectDirectoryRow(c *ui.Context, label, browseLabel, machine string, browse func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(34).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconFolder).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0)
		tip := strings.TrimSpace(a.projectForm.Path)
		if tip == "" {
			tip = "选择目录\n" + formMachine(machine)
		}
		ui.TextInputBase(c, &a.projectForm.Path).Label(label).ReadOnly(true).
			FontSize(12).Font("monospace").TextColor(t.TextMuted).Padding(5, 0).
			MinWidth(0).Grow(1).Tooltip(tip)
		iconButton(c, iconFolder, browseLabel, "选择目录\n"+formMachine(machine),
			a.projectSaving || a.hc == nil, browse)
	})
}

// projectModalRow is one project plus its rename and delete glyphs. The
// row itself selects the project; the glyphs are siblings so the clicks
// never nest. The path is shown read-only, and a remote project names its
// machine.
func (a *App) projectModalRow(c *ui.Context, p Project) {
	t := c.Theme()
	selected := p.ID == a.selectedProjectID
	color := t.TextMuted
	if selected {
		color = t.Text
	}

	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Padding(4).Children(func() {
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Padding(6, 4).Radius(4).Gap(10).
			Label("project row " + p.Name).Tooltip(p.Name + "\n" + p.Host() + "\n" + p.Path).Children(func() {
			glyph := iconFolder
			if selected {
				glyph = iconCheck
			}
			ui.Icon(c, glyph).FontSize(14).TextColor(color).Shrink(0)
			ui.Column(c).Gap(5).MinWidth(0).Grow(1).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.Name).FontSize(13).TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
					ui.Text(c, p.Host()).FontSize(12).TextColor(t.TextMuted).
						SingleLine().MaxWidth(100).Tooltip(p.Host())
				})
				ui.Text(c, p.Path).FontSize(12).TextColor(t.TextMuted).
					Font("monospace").SingleLine().MinWidth(0).Tooltip(p.Path)
			})
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("编辑路径").Chosen() {
				a.openProjectPathEdit(p)
			}
			if m.Item("重命名").Chosen() {
				a.openRename(renameProjectKind, p.ID, p.Name)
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
			a.projectSaving, func() { a.openRename(renameProjectKind, p.ID, p.Name) })
		iconButton(c, iconTrash, "delete project "+p.Name, "删除项目",
			a.projectSaving, func() { a.requestDeleteProject(p.ID) })
	})
}
