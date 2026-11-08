package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The project and multi-chat workflow: filtering the sidebar, renaming a
// chat or project, and confirming a delete. The dialogs are data holders
// on the UI thread; the writes go through the same documents the rest of
// the app uses (jijm.chats, jijm.projects).

const (
	// maxChatTitleRunes is how much of a typed chat name is kept. A name
	// past it is truncated rather than refused, so a paste cannot fail.
	maxChatTitleRunes = 64
	// maxProjectNameRunes is the same limit for a project name.
	maxProjectNameRunes = 64

	renameChatKind    = "chat"
	renameProjectKind = "project"

	deleteChatKind    = "chat"
	deleteProjectKind = "project"
)

// renameDialog is the rename form; name is what the person is typing.
type renameDialogState struct {
	open bool
	kind string
	id   string
	name string
}

// confirmDialogState is a delete confirmation. It names the thing and says
// what else it affects, so a delete is never a surprise click. anchor is
// the sidebar close button when the confirmation came from a chat row; a
// confirmation with an anchor opens beside it, and one without (a context
// menu) falls back to the window modal.
type confirmDialogState struct {
	open   bool
	kind   string
	id     string
	name   string
	impact string
	anchor *ui.Handle
}

// docStore is the document storage: hc in production, and a test seam when
// docsOverride is set.
func (a *App) docStore() DocStore {
	if a.docsOverride != nil {
		return a.docsOverride
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

// cleanName trims a typed name and collapses runs of whitespace. It never
// returns a name with a newline.
func cleanName(name string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
}

// truncateRunes keeps at most limit runes.
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}

// filterMatch reports whether every word in query appears in one of the
// fields. An empty query matches everything.
func filterMatch(query string, fields ...string) bool {
	q := strings.ToLower(cleanName(query))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join(fields, "\n"))
	for _, word := range strings.Fields(q) {
		if !strings.Contains(hay, word) {
			return false
		}
	}
	return true
}

// filteredProjects is the project modal's list under the sidebar filter.
func (a *App) filteredProjects() []Project {
	if cleanName(a.sidebarFilter) == "" {
		return a.projects
	}
	out := make([]Project, 0, len(a.projects))
	for _, p := range a.projects {
		if filterMatch(a.sidebarFilter, p.Name) {
			out = append(out, p)
		}
	}
	return out
}

// filteredChats is the sidebar chat list under the filter.
func (a *App) filteredChats() []*chatState {
	if cleanName(a.sidebarFilter) == "" {
		return a.chats
	}
	out := make([]*chatState, 0, len(a.chats))
	for _, c := range a.chats {
		if filterMatch(a.sidebarFilter, c.meta.Title) {
			out = append(out, c)
		}
	}
	return out
}

// filteredRuns is the run list under the filter: the address, the run's
// name, its id and its cwd all count.
func (a *App) filteredRuns() []Run {
	if cleanName(a.sidebarFilter) == "" {
		return a.runs
	}
	out := make([]Run, 0, len(a.runs))
	for _, r := range a.runs {
		if filterMatch(a.sidebarFilter, r.Terminal, r.Title(), r.ID, r.Cwd) {
			out = append(out, r)
		}
	}
	return out
}

// filterPane is the sidebar search box. Esc clears it, and a non-empty
// query narrows the chats, runs and project list.
func (a *App) filterPane(c *ui.Context) {
	t := c.Theme()
	row := ui.Row(c).Label("filter field").Height(30).Gap(7).
		Margin(10, 10, 2, 10).Padding(0, 8).Radius(7).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		AlignItems(ui.Center)
	var in ui.Element
	row.Children(func() {
		ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Tooltip("过滤")
		in = ui.TextInput(c, &a.sidebarFilter).Label("filter").Grow(1).
			BorderWidth(0).Background(ui.Transparent).Padding(2, 0).FontSize(12).
			Placeholder("过滤项目、聊天、运行")
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape {
				return false
			}
			k.SetText("")
			a.sidebarFilter = ""
			return true
		})
		if a.sidebarFilter != "" {
			iconButton(c, iconEsc, "clear filter", "清空过滤", false,
				func() { a.sidebarFilter = "" })
		}
	})
	if in.Focused() {
		row.BorderColor(t.Accent)
	}
}

// chatSidebarRow is one chat: a click switches to it, a double click or
// the context menu renames it.
func (a *App) chatSidebarRow(c *ui.Context, chat *chatState) {
	t := c.Theme()
	active := chat.meta.ID == a.activeChatID
	var b ui.Element
	row := ui.Row(c).FillWidth().Radius(6).AlignItems(ui.Center)
	row.Children(func() {
		b = ui.ButtonBase(c).Grow(1).MinWidth(0).Padding(8, 8, 8, 20).Radius(6).Gap(8).
			Label("chat row " + chat.meta.Title).Tooltip(chat.meta.Title).
			Children(func() {
				ui.Icon(c, iconChat).FontSize(12).TextColor(t.TextMuted).Shrink(0)
				title := ui.Text(c, chat.meta.Title).FontSize(13).TextColor(t.Text).
					SingleLine().MinWidth(0).Grow(1)
				if active {
					title.FontWeight(500)
				}
				if chat.orchWorking {
					a.spinner(c, "side:"+chat.meta.ID, t.TextMuted)
				}
				if tip, lost := chatOrchAlert(chat); lost {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger).
						Label("chat error " + chat.meta.Title).Tooltip(tip)
				}
			})
		closeBtn := iconButton(c, iconEsc, "close chat "+chat.meta.Title, "关闭聊天", false,
			func() { a.requestDeleteChat(chat.meta.ID, &chat.closeHandle) })
		closeBtn.Bind(&chat.closeHandle)
	})
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("重命名").Chosen() {
			a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		}
		m.Separator()
		if m.Item("删除").Chosen() {
			a.requestDeleteChat(chat.meta.ID, nil)
		}
	})
	if active {
		row.Background(t.SurfacePressed)
	} else if b.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if b.DoubleClicked() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		return
	}
	if b.Clicked() {
		a.selectChat(chat.meta.ID)
	}
}

// newWorkerView keeps configuration beside the task, stacking in small windows.
func (a *App) newWorkerView(c *ui.Context) {
	dialogPanel(c, &a.newWorkerOpen, "new worker dialog", 500, func(width, height float32) {
		f := &a.newWorker
		dialogHeader(c, iconBot, "new worker", "", "cancel", func() { a.newWorkerOpen = false })
		if width < 560 || height < 340 {
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).Gap(12).FillWidth().Children(func() {
					a.newWorkerConfig(c)
					dialogRule(c)
					a.newWorkerTask(c).Height(140)
				})
			})
		} else {
			ui.Row(c).Grow(1).MinHeight(0).Gap(20).Children(func() {
				ui.Scroll(c).Width(230).Shrink(0).FillHeight().
					BorderWidth(0, 0.5, 0, 0).BorderColor(c.Theme().Border).Padding(0, 16, 0, 0).Children(func() {
					a.newWorkerConfig(c)
				})
				a.newWorkerTask(c).Grow(1).FillHeight()
			})
		}
		dialogRule(c)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			a.newWorkerTemplateStatus(c)
			ui.Spacer(c)
			iconButton(c, iconSend, "start", "启动",
				strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Task) == "" || a.sending,
				a.startWorker)
		})
	})
}

func (a *App) newWorkerConfig(c *ui.Context) {
	t, f := c.Theme(), &a.newWorker
	ui.Column(c).Gap(12).FillWidth().Label("worker configuration").Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconHash).FontSize(12).TextColor(t.TextMuted).Tooltip("name")
			ui.TextInput(c, &f.Name).Label("name").FontSize(12).MinWidth(0).Grow(1).AutoFocus()
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconTemplate).FontSize(12).TextColor(t.TextMuted).Tooltip("kind")
			ui.Select(c, &f.Kind, []string{"claude", "codex", "pi"}).Label("kind").MinWidth(0).Grow(1)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconServer).FontSize(12).TextColor(t.TextMuted).Tooltip("host")
			if ui.Select(c, &f.On, a.workerMachineOptions()).Label("host").MinWidth(0).Grow(1).Changed() {
				f.Cwd = ""
			}
		})
		a.pathField(c, pathPickerNewWorkerCwd, "cwd", f.On, &f.Cwd)
	})
}

func (a *App) newWorkerTask(c *ui.Context) ui.Element {
	return ui.TextArea(c, &a.newWorker.Task).Label("task").FontSize(13).Lines(4, 8).
		MinWidth(0).MinHeight(0).FillWidth().Padding(12).Background(c.Theme().Surface).BorderWidth(0).Radius(7)
}

func (a *App) newWorkerTemplateStatus(c *ui.Context) {
	key := pathPickerOn(a.newWorker.On)
	if key == "" {
		key = localTemplateKey
	}
	state := a.templates[key]
	if state == nil {
		return
	}
	if state.loading || state.installing {
		a.spinner(c, "worker-template", c.Theme().TextMuted)
		return
	}
	if !state.checked {
		return
	}
	for _, status := range state.precheck.Statuses {
		if string(status.Kind) == a.newWorker.Kind {
			glyph, color, tip := templateStatusAppearance(c.Theme(), status, state.homeErr)
			ui.Icon(c, glyph).FontSize(12).TextColor(color).Tooltip(tip)
			ui.Text(c, "jijm-"+string(status.Kind)).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().MinWidth(0)
			return
		}
	}
}

// openRename shows the rename form for one chat or project.
func (a *App) openRename(kind, id, name string) {
	a.renameDialog = renameDialogState{
		open: true,
		kind: kind,
		id:   id,
		name: name,
	}
}

// cancelRename closes the form without changing anything.
func (a *App) cancelRename() {
	a.renameDialog = renameDialogState{}
}

// confirmRename validates the typed name and applies it. An empty name is
// refused and the form stays open; a long one is truncated.
func (a *App) confirmRename() {
	d := &a.renameDialog
	name := cleanName(d.name)
	if name == "" {
		a.notify("名称不能为空", true)
		return
	}
	switch d.kind {
	case renameChatKind:
		name = truncateRunes(name, maxChatTitleRunes)
		if !a.renameChat(d.id, name) {
			return
		}
	case renameProjectKind:
		name = truncateRunes(name, maxProjectNameRunes)
		if !a.renameProject(d.id, name) {
			return
		}
	default:
		return
	}
	a.renameDialog = renameDialogState{}
}

// renameChat writes one chat's new title into jijm.chats. The title never
// becomes empty or longer than maxChatTitleRunes.
func (a *App) renameChat(id, name string) bool {
	c := a.chatByID(id)
	if c == nil {
		return false
	}
	name = truncateRunes(cleanName(name), maxChatTitleRunes)
	if name == "" {
		a.notify("聊天名称不能为空", true)
		return false
	}
	if !a.chatsLoaded {
		a.notify("聊天列表尚未加载", true)
		return false
	}
	if c.meta.Title == name {
		return true
	}
	c.meta.Title = name
	a.saveChats()
	return true
}

// renameProject saves a project's new name in jijm.projects. The list is
// copied first so a failed write does not change what the sidebar shows.
func (a *App) renameProject(id, name string) bool {
	if a.projectSaving {
		return false
	}
	if !a.projectsLoaded {
		a.notify("项目列表尚未加载", true)
		return false
	}
	index := -1
	for i, p := range a.projects {
		if p.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return false
	}
	name = truncateRunes(cleanName(name), maxProjectNameRunes)
	if name == "" {
		a.notify("项目名称不能为空", true)
		return false
	}
	if a.docStore() == nil {
		a.notify("hc 未连接", true)
		return false
	}

	next := append([]Project(nil), a.projects...)
	next[index].Name = name
	a.saveProjectsList(next, nil)
	return true
}

// renameView is the rename modal, shared by chats and projects.
func (a *App) renameView(c *ui.Context) {
	d := &a.renameDialog
	ui.Modal(c, &d.open, func() {
		t := c.Theme()
		ui.Icon(c, iconPencil).FontSize(18).TextColor(t.Accent).Label("rename")
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconHash).FontSize(12).TextColor(t.TextMuted).Tooltip("name")
			in := ui.TextInput(c, &d.name).Label("rename name").Grow(1).AutoFocus()
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter {
					a.confirmRename()
					return true
				}
				return false
			})
		})
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel rename", "取消", false, a.cancelRename)
			iconButton(c, iconCheck, "confirm rename", "保存", false, a.confirmRename)
		})
	})
}

// liveWorkersForChat counts the chat's running workers.
func (a *App) liveWorkersForChat(id string) int {
	n := 0
	for _, r := range a.runs {
		if r.ChatID == id && r.State == "live" {
			n++
		}
	}
	return n
}

// liveWorkersForProject counts the project's running workers.
func (a *App) liveWorkersForProject(p Project) int {
	n := 0
	for _, r := range a.runs {
		if r.State == "live" && MatchRun(p, r) {
			n++
		}
	}
	return n
}

// deleteImpact is the one non-obvious consequence of a delete: workers
// live in hc, so closing a chat or removing a project never stops them.
// Nothing running needs no sentence.
func deleteImpact(workers int, what string) string {
	if workers == 0 {
		return ""
	}
	return fmt.Sprintf("%d 个关联 worker 仍在运行；删除%s后它们保留在 hc 中",
		workers, what)
}

// requestDeleteChat opens the confirmation for a chat. anchor is the
// row's close button when the request came from it; a nil anchor, as from
// the context menu, keeps the centered modal.
func (a *App) requestDeleteChat(id string, anchor *ui.Handle) {
	c := a.chatByID(id)
	if c == nil {
		return
	}
	impact := deleteImpact(a.liveWorkersForChat(id), "聊天")
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteChatKind,
		id:     id,
		name:   c.meta.Title,
		impact: impact,
		anchor: anchor,
	}
}

// requestDeleteProject opens the confirmation for a project, naming its
// running workers and the busy orchestrator when there is one.
func (a *App) requestDeleteProject(id string) {
	p, ok := a.projectByID(id)
	if !ok {
		return
	}
	impact := deleteImpact(a.liveWorkersForProject(p), "项目")
	if id == a.selectedProjectID && (a.orchWorking || a.orchStarting) {
		if impact != "" {
			impact += "；"
		}
		impact += "当前项目的编排器正在运行，删除会被拒绝"
	}
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteProjectKind,
		id:     id,
		name:   p.Name,
		impact: impact,
	}
}

// cancelDelete closes the confirmation and changes nothing.
func (a *App) cancelDelete() {
	a.confirmDialog = confirmDialogState{}
}

// confirmDelete applies the confirmed delete. The dialog is cleared first,
// so a delete that refuses still closes it.
func (a *App) confirmDelete() {
	d := a.confirmDialog
	a.confirmDialog = confirmDialogState{}
	switch d.kind {
	case deleteChatKind:
		a.deleteChat(d.id)
	case deleteProjectKind:
		a.deleteProject(d.id)
	}
}

// confirmDeleteView is the delete confirmation: the name, the impact, and
// two explicit glyph buttons. A chat row's close button anchors it as a
// popover under that row, so the window stays usable; a delete without a
// visible anchor (the context menu, a project) keeps the centered modal.
func (a *App) confirmDeleteView(c *ui.Context) {
	d := &a.confirmDialog
	if d.kind == deleteChatKind && d.anchor != nil {
		if anchor := c.Resolve(*d.anchor); anchor.Valid() {
			a.chatDeletePopover(c, anchor)
			return
		}
	}
	ui.Modal(c, &d.open, func() {
		t := c.Theme()
		ui.Icon(c, iconTrash).FontSize(18).TextColor(t.Danger).Label("confirm delete")
		ui.Text(c, d.name).FontSize(13).Bold().SingleLine()
		if d.impact != "" {
			ui.Text(c, d.impact).FontSize(12).TextColor(t.TextMuted)
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel delete", "取消", false, a.cancelDelete)
			iconButton(c, iconTrash, "confirm delete action", "删除", false,
				a.confirmDelete)
		})
	})
}

// chatDeletePopover is the chat close confirmation as a compact panel
// under the row's X. It is right-aligned to the button and shrinks to stay
// inside the window when the sidebar is narrow.
func (a *App) chatDeletePopover(c *ui.Context, anchor ui.Element) {
	d := &a.confirmDialog
	t := c.Theme()
	width := float32(264)
	// AttachTo keeps the right edges together, then clamps the panel into
	// the window; shrinking first keeps that clamp from moving it off the X.
	if b := anchor.Bounds(); b.W > 0 {
		if room := b.X + b.W - 8; room < width {
			width = max(room, 120)
		}
	}
	ui.PopoverBase(c, anchor, &d.open, func(panel ui.Element) {
		panel.Width(width).Padding(12).Gap(8).Radius(10).
			Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
			Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.18)).
			AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).
			Margin(6, 0, 0, 0).
			Label("close chat confirmation")
		ui.Text(c, d.name).FontSize(13).Bold().SingleLine()
		if d.impact != "" {
			ui.Text(c, d.impact).FontSize(12).TextColor(t.TextMuted)
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel delete", "取消", false, a.cancelDelete)
			iconButton(c, iconTrash, "confirm delete action", "删除", false,
				a.confirmDelete)
		})
	})
}

// forgetChatPanels drops the view state that belongs to one chat before
// its metadata is removed: folded tool groups, an attached terminal panel
// and the composer mirror. The sidecar itself is stopped by stopChat.
func (a *App) forgetChatPanels(c *chatState) {
	if c == nil {
		return
	}
	for _, item := range c.items {
		switch item.Kind {
		case ChatTool:
			delete(a.toolGroups, item.ID)
		case ChatAssistant:
			delete(a.fileMore, item.ID)
		}
	}
	runIDs := make(map[string]bool)
	for _, r := range a.runs {
		if r.ChatID == c.meta.ID {
			runIDs[r.ID] = true
		}
	}
	if a.terminal.runID != "" && runIDs[a.terminal.runID] {
		a.stopTerminal()
	}
}
