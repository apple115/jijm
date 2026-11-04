package app

import (
	"context"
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

// renameDialog is the rename form. original is the name shown above the
// input; name is what the person is typing.
type renameDialogState struct {
	open     bool
	kind     string
	id       string
	original string
	name     string
}

// confirmDialogState is a delete confirmation. It names the thing and says
// what else it affects, so a delete is never a surprise click.
type confirmDialogState struct {
	open   bool
	kind   string
	id     string
	name   string
	impact string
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
	ui.Row(c).Gap(6).Padding(2, 10, 6, 10).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconSearch).FontSize(11).TextColor(t.TextMuted).Tooltip("过滤")
		in := ui.TextInput(c, &a.sidebarFilter).Label("filter").
			Placeholder("filter").Grow(1)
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
}

// chatsPane is the sidebar's chat list. It is the place a chat is renamed
// (double click or the context menu) or deleted (with confirmation).
func (a *App) chatsPane(c *ui.Context) {
	t := c.Theme()
	chats := a.filteredChats()
	ui.Column(c).Gap(1).Padding(2, 0, 2, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).Gap(4).Padding(2, 10, 2, 8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconChat).FontSize(10).TextColor(t.TextMuted).Tooltip("chats")
			ui.Spacer(c)
			iconButton(c, iconPlus, "new chat sidebar", "新建聊天", false, a.newChat)
		})
		if len(chats) == 0 {
			ui.Column(c).Padding(4, 0, 6, 0).Center().Children(func() {
				ui.Icon(c, iconSearch).FontSize(14).TextColor(t.TextMuted).
					Label("no matching chats")
			})
			return
		}
		ui.Scroll(c).MaxHeight(140).Children(func() {
			ui.Column(c).Gap(1).Children(func() {
				for _, chat := range chats {
					a.chatSidebarRow(c, chat)
				}
			})
		})
	})
}

// chatSidebarRow is one chat: a click switches to it, a double click or
// the context menu renames it.
func (a *App) chatSidebarRow(c *ui.Context, chat *chatState) {
	t := c.Theme()
	active := chat.meta.ID == a.activeChatID
	color := t.Text
	if active {
		color = t.Accent
	}
	b := ui.ButtonBase(c).FillWidth().Padding(3, 10).Radius(6).Gap(6).
		Label("chat row " + chat.meta.Title).Tooltip(chat.meta.Title).
		Children(func() {
			ui.Icon(c, iconChat).FontSize(10).TextColor(color)
			ui.Text(c, chat.meta.Title).FontSize(11).TextColor(color).
				SingleLine().Grow(1)
			if chat.orchWorking {
				a.spinner(c, "side:"+chat.meta.ID, t.Accent)
			}
		})
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("重命名").Chosen() {
			a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		}
		m.Separator()
		if m.Item("删除").Chosen() {
			a.requestDeleteChat(chat.meta.ID)
		}
	})
	if active {
		b.Background(t.Surface)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.DoubleClicked() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		return
	}
	if b.Clicked() {
		a.selectChat(chat.meta.ID)
	}
}

// openRename shows the rename form for one chat or project.
func (a *App) openRename(kind, id, name string) {
	a.renameDialog = renameDialogState{
		open:     true,
		kind:     kind,
		id:       id,
		original: name,
		name:     name,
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
	store := a.docStore()
	if store == nil {
		a.notify("hc 未连接", true)
		return false
	}

	next := append([]Project(nil), a.projects...)
	next[index].Name = name
	version := a.projectsVersion
	a.projectSaving = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		newVersion, err := SaveProjects(ctx, store, next, version)
		a.submit(func() {
			a.projectSaving = false
			if err != nil {
				a.notify("保存项目失败："+err.Error(), true)
				return
			}
			a.applyProjects(next, newVersion)
		})
	}()
	return true
}

// renameView is the rename modal, shared by chats and projects.
func (a *App) renameView(c *ui.Context) {
	d := &a.renameDialog
	ui.Modal(c, &d.open, func() {
		t := c.Theme()
		ui.Icon(c, iconPencil).FontSize(18).TextColor(t.Accent).Label("rename")
		ui.Text(c, d.original).FontSize(11).TextColor(t.TextMuted).SingleLine()
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconHash).FontSize(12).TextColor(t.TextMuted).Tooltip("name")
			in := ui.TextInput(c, &d.name).Label("rename name").
				Placeholder("name").Grow(1).AutoFocus()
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

// deleteImpact says what a delete leaves behind. Workers live in hc, so
// closing a chat or removing a project never stops them.
func deleteImpact(workers int, what string) string {
	if workers == 0 {
		return "没有关联的 worker 在运行"
	}
	return fmt.Sprintf("%d 个关联 worker 仍在运行；删除%s后它们保留在 hc 中",
		workers, what)
}

// requestDeleteChat opens the confirmation for a chat.
func (a *App) requestDeleteChat(id string) {
	c := a.chatByID(id)
	if c == nil {
		return
	}
	impact := deleteImpact(a.liveWorkersForChat(id), "聊天")
	impact += "；该聊天的消息、草稿和面板将移除"
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteChatKind,
		id:     id,
		name:   c.meta.Title,
		impact: impact,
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
		impact += "；当前项目的编排器正在运行，删除会被拒绝"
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
// two explicit glyph buttons.
func (a *App) confirmDeleteView(c *ui.Context) {
	d := &a.confirmDialog
	ui.Modal(c, &d.open, func() {
		t := c.Theme()
		ui.Icon(c, iconTrash).FontSize(18).TextColor(t.Danger).Label("confirm delete")
		ui.Text(c, d.name).FontSize(13).Bold().SingleLine()
		ui.Text(c, d.impact).FontSize(11).TextColor(t.TextMuted)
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
		if item.Kind == ChatTool {
			delete(a.toolGroups, item.ID)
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
