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
	// maxChatTitleRunes is the longest chat name the rename form accepts.
	// The form refuses a longer one with the limit in view; the write
	// helpers truncate as a last data guard.
	maxChatTitleRunes = 64
	// maxProjectNameRunes is the same limit for a project name.
	maxProjectNameRunes = 64

	renameChatKind     = "chat"
	renameProjectKind  = "project"
	renameTerminalKind = "terminal"
	renameBotKind      = "bot"

	deleteChatKind    = "chat"
	deleteProjectKind = "project"
	deleteBotKind     = "bot"
)

// renameDialog is the rename form; name is what the person is typing.
type renameDialogState struct {
	open bool
	kind string
	id   string
	// projectID is the bot's project. The other kinds carry the target id
	// alone, while a bot needs both halves of its (project, bot) identity.
	projectID string
	name      string
	// err is the validation message shown under the field. The form stays
	// open while it shows.
	err string
}

// confirmDialogState is a delete confirmation. It names the thing and says
// what else it affects, so a delete is never a surprise click.
type confirmDialogState struct {
	open      bool
	kind      string
	id        string
	projectID string
	name      string
	impact    string
}

// docStore is the document storage: the private workspace document once
// Start has opened it, hc only as the legacy fallback before that (and for
// the one-time migration), and a test seam when docsOverride is set.
func (a *App) docStore() DocStore {
	if a.docsOverride != nil {
		return a.docsOverride
	}
	if a.localDocs != nil {
		return a.localDocs
	}
	if a.localDocsFailed {
		// The private layer is unavailable; hc is read-only after migration.
		return nil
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

// filteredProjects is the project page's list under the sidebar filter.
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

// chatRowActivity is what a chat row says about its workers.
type chatRowActivity int

const (
	chatRowIdle chatRowActivity = iota
	chatRowWorking
	chatRowBlocked
	chatRowApproval
	chatRowQuestion
)

// chatActivityFor reuses the phone's vocabulary (remoteChatStatus), so a
// chat that waits on a person reads the same in the sidebar and on the
// phone. A pending card is more specific than the run's generic blocked
// status: a question asks for an answer, an approval for a decision.
func (a *App) chatActivityFor(chat *chatState) (chatRowActivity, Run) {
	question, approval := false, false
	for _, item := range chat.items {
		if item.Kind != ChatPermission || item.PermissionState != permissionPending {
			continue
		}
		if len(item.Questions) > 0 {
			question = true
		} else {
			approval = true
		}
	}
	status, _ := remoteChatStatus(chat, a.runs)
	switch {
	case question:
		return chatRowQuestion, Run{}
	case approval:
		return chatRowApproval, Run{}
	case status == "running":
		return chatRowWorking, Run{}
	case status == "blocked":
		for _, r := range a.runs {
			if r.ChatID == chat.meta.ID && r.State == "live" && r.Status == "blocked" {
				return chatRowBlocked, r
			}
		}
		return chatRowBlocked, Run{}
	}
	return chatRowIdle, Run{}
}

// newWorkerView keeps configuration beside the task, stacking in small windows.
func (a *App) newWorkerView(c *ui.Context) {
	dialogPanel(c, &a.newWorkerOpen, "new worker dialog", 500, func(width, height float32) {
		f := &a.newWorker
		dialogHeader(c, iconBot, "新建 worker", "", "cancel", func() { a.newWorkerOpen = false })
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
		// The worker form is tall: its foot hugs the buttons instead of
		// holding the modal's full band, so no field is squeezed away.
		dialogActionsHeight(c, "esc 关闭", 0, func() {
			a.newWorkerTemplateStatus(c)
			ui.Spacer(c)
			actionButton(c, actionPrimary, "创建", "start", "启动 worker",
				strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Task) == "" || a.sending,
				a.startWorker)
		})
	})
}

// newWorkerConfig labels every field in words, so the form reads without
// guessing what a glyph means; the layout keeps configuration in one
// compact column beside the task.
func (a *App) newWorkerConfig(c *ui.Context) {
	t, f := c.Theme(), &a.newWorker
	fieldLabel := func(text string) {
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Width(52).Shrink(0)
	}
	ui.Column(c).Gap(10).FillWidth().Label("worker configuration").Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			fieldLabel("名称")
			ui.TextInput(c, &f.Name).Label("name").FontSize(textSize(textInterface, 0)).MinWidth(0).Grow(1).AutoFocus()
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			fieldLabel("类型")
			ui.Select(c, &f.Kind, []string{"claude", "codex", "pi"}).Label("kind").MinWidth(0).Grow(1)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			fieldLabel("机器")
			if ui.Select(c, &f.On, a.workerMachineOptions()).Label("host").MinWidth(0).Grow(1).Changed() {
				f.Cwd = ""
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			fieldLabel("工作目录")
			a.pathField(c, pathPickerNewWorkerCwd, "cwd", f.On, &f.Cwd).Grow(1)
		})
	})
}

// newWorkerTask is the first message: a labeled area with a placeholder
// that says what belongs in it, sized by its caller.
func (a *App) newWorkerTask(c *ui.Context) ui.Element {
	t := c.Theme()
	task := ui.Column(c).FillWidth().MinHeight(0).Gap(4).Label("worker task")
	task.Children(func() {
		ui.Text(c, "任务").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		ui.TextArea(c, &a.newWorker.Task).Label("task").FontSize(textSize(textBody, 0)).Lines(4, 8).
			Placeholder("描述交给 worker 的第一条消息：要做什么、验收标准").
			MinWidth(0).MinHeight(0).Grow(1).FillWidth().Padding(12).
			Background(t.Surface).BorderWidth(0).Radius(7)
	})
	return task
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
			ui.Text(c, "jijm-"+string(status.Kind)).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).SingleLine().MinWidth(0)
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

// openBotRename shows the same form for one bot, which needs both halves of
// its identity: the project and the bot key.
func (a *App) openBotRename(projectID, botID, name string) {
	a.renameDialog = renameDialogState{
		open:      true,
		kind:      renameBotKind,
		id:        botID,
		projectID: projectID,
		name:      name,
	}
}

// renameLimit is the longest name the open form accepts.
func (a *App) renameLimit() int {
	switch a.renameDialog.kind {
	case renameProjectKind:
		return maxProjectNameRunes
	case renameBotKind:
		return botNameMaxRunes
	case renameTerminalKind:
		return maxTerminalNameRunes
	}
	return maxChatTitleRunes
}

// cancelRename closes the form without changing anything.
func (a *App) cancelRename() {
	a.renameDialog = renameDialogState{}
}

// confirmRename validates the typed name and applies it. An empty or too
// long name is refused with the reason under the field, and the form stays
// open; nothing is silently cut.
func (a *App) confirmRename() {
	d := &a.renameDialog
	name := cleanName(d.name)
	limit := a.renameLimit()
	switch {
	case name == "":
		d.err = "名称不能为空"
		return
	case len([]rune(name)) > limit:
		d.err = fmt.Sprintf("名称最多 %d 个字符", limit)
		return
	}
	d.err = ""
	switch d.kind {
	case renameChatKind:
		if !a.renameChat(d.id, name) {
			return
		}
	case renameProjectKind:
		if !a.renameProject(d.id, name) {
			return
		}
	case renameBotKind:
		if _, err := a.RenameBotByID(d.projectID, d.id, name); err != nil {
			d.err = err.Error()
			return
		}
	case renameTerminalKind:
		if !a.renameTerminal(d.id, name) {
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
	// A chosen name makes the chat real, so a held startup chat is written
	// and a loaded document keeps it.
	c.noteUsed()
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

// renameView is the rename modal, shared by chats and projects. The title
// is visible, the limit is counted under the field, and an invalid name
// explains itself in place.
func (a *App) renameView(c *ui.Context) {
	d := &a.renameDialog
	ui.Modal(c, &d.open, func() {
		dialogBody(c, dialogWidthForm, func() {
			t := c.Theme()
			limit := a.renameLimit()
			dialogHeader(c, iconPencil, "重命名", "", "cancel rename", a.cancelRename)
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
			count := len([]rune(cleanName(d.name)))
			if d.err != "" {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
					ui.Text(c, d.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().MinWidth(0).Grow(1)
				})
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				color := t.TextMuted
				if count > limit || d.err != "" {
					color = t.Danger
				}
				ui.Text(c, fmt.Sprintf("%d / %d", count, limit)).FontSize(textSize(textInterface, 0)).TextColor(color).
					SingleLine().Shrink(0).Tooltip(fmt.Sprintf("名称最多 %d 个字符", limit))
				actionButton(c, actionNeutral, "取消", "cancel rename", "取消并关闭", false, a.cancelRename)
				actionButton(c, actionPrimary, "保存", "confirm rename", "保存名称", false, a.confirmRename)
			})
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

// requestDeleteChat opens the confirmation for a chat. Deletion is reached
// from the row's context menu, so the confirmation is the centered modal.
func (a *App) requestDeleteChat(id string) {
	c := a.chatByID(id)
	if c == nil {
		return
	}
	impact := deleteImpact(a.liveWorkersForChat(id), "聊天")
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteChatKind,
		id:     id,
		name:   sidebarChatTitle(c.meta.Title),
		impact: impact,
	}
}

// botDeleteImpact is the confirmation's one non-obvious consequence: delete
// archives every chat the bot owns, while its goals and memory files stay on
// disk and no transcript is removed.
const botDeleteImpact = "删除后会归档这个 bot 的 bot 聊天，以及它创建的所有工作聊天；它的 Goals 和记忆会保留在磁盘但不再显示。此操作不会删除聊天记录。"

// requestDeleteBot opens the confirmation for one bot. The primary never
// reaches this path: its row menu item is disabled, because the old chats and
// work chats all point at its key.
func (a *App) requestDeleteBot(projectID, botID string) {
	project, ok := a.projectByID(strings.TrimSpace(projectID))
	if !ok {
		return
	}
	bot, ok := project.BotByKey(botID)
	if !ok {
		return
	}
	name := strings.TrimSpace(bot.Name)
	if name == "" {
		name = BotDefaultName
	}
	a.confirmDialog = confirmDialogState{
		open:      true,
		kind:      deleteBotKind,
		id:        bot.Key(),
		projectID: project.ID,
		name:      name,
		impact:    botDeleteImpact,
	}
}

// requestDeleteProject opens the confirmation for a project, naming its
// running workers. A busy orchestrator is not predicted in prose here: the
// confirmation disables the delete and states the reason beside it.
func (a *App) requestDeleteProject(id string) {
	p, ok := a.projectByID(id)
	if !ok {
		return
	}
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteProjectKind,
		id:     id,
		name:   p.Name,
		impact: deleteImpact(a.liveWorkersForProject(p), "项目"),
	}
}

// deleteRefusal is why the confirmed delete cannot run right now: the
// active project's orchestrator would keep working under a project that is
// gone, and the write refuses that.
func (a *App) deleteRefusal() (string, bool) {
	d := &a.confirmDialog
	if d.kind == deleteProjectKind && d.id == a.selectedProjectID &&
		(a.orchWorking || a.orchStarting) {
		return "编排器运行中，先结束它再删除当前项目", true
	}
	return "", false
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
		a.beginDeleteChat(d.id)
	case deleteProjectKind:
		a.deleteProject(d.id)
	case deleteBotKind:
		a.deleteBotFromUI(d.projectID, d.id)
	}
}

// deleteBotFromUI removes one bot through the core path, then leaves a chat
// the delete archived. The project's most recent visible session is the next
// conversation; when none is left, the Bots area is the honest destination.
func (a *App) deleteBotFromUI(projectID, botID string) {
	if _, err := a.DeleteBot(projectID, botID); err != nil {
		a.notify("删除 Bot 失败："+err.Error(), true)
		return
	}
	active := a.active()
	if active == nil || !chatArchived(active) {
		return
	}
	var newest *chatState
	for _, c := range a.chats {
		if c == nil || chatArchived(c) {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if newest == nil || newerChat(c, newest) {
			newest = c
		}
	}
	if newest != nil {
		a.selectChat(newest.meta.ID)
		return
	}
	a.activeChatID = ""
	a.selectedProjectID = projectID
	a.sidebarView().mode = sidebarModeBots
}

// confirmDeleteView is the delete confirmation: the name, the impact, and
// the shared destructive footer, whose cancel takes the initial focus.
func (a *App) confirmDeleteView(c *ui.Context) {
	d := &a.confirmDialog
	ui.Modal(c, &d.open, func() {
		t := c.Theme()
		dialogBody(c, dialogWidthConfirm, func() {
			ui.Icon(c, iconTrash).FontSize(18).TextColor(t.Danger).Label("confirm delete")
			ui.Text(c, d.name).FontSize(textSize(textInterface, 1)).Bold().SingleLine()
			if d.impact != "" {
				ui.Text(c, d.impact).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			}
			reason, refused := a.deleteRefusal()
			destructiveFooterAuto(c, "cancel delete", "删除", "confirm delete action",
				"删除后无法恢复", reason, refused, a.cancelDelete, a.confirmDelete)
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
			a.forgetToolFold(item.ID)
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
	// The deleted chat's mirror has no owner left to return to. A phone's
	// watch keeps the manager alive; otherwise the capture stops with the
	// chat.
	if a.computer.ownerChatID == c.meta.ID {
		a.computer.ownerChatID = ""
		if a.computer.mobileMirror {
			a.computer.mirroring = false
			a.clearComputerPicture()
		} else {
			a.stopComputerMirror()
		}
	}
	// The deleted chat's browser tabs have no owner left; other chats keep
	// theirs and their selected tab.
	a.closeBrowserTabsFor(c.meta.ID)
}
