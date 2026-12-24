package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	jui "jijm/internal/ui"

	"jijm/internal/i18n"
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
	// anchor names the row hosting the anchored popover (one of the
	// confirmAnchor* sites). Empty means the centered dialog: entries with
	// no row to anchor on (the phone header menu) keep it as the fallback.
	anchor string
}

// The rows that host the anchored delete confirmation. Each site owns its
// popover, so one confirmation can never anchor in two places at once.
const (
	confirmAnchorChatRow     = "chat-row"
	confirmAnchorIPadChatRow = "ipad-chat-row"
	confirmAnchorProjectRow  = "project-row"
	confirmAnchorBotRow      = "bot-row"
	confirmAnchorBotBoard    = "bot-board"
)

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

// filteredProjects is the project page's list under the sidebar filter. A
// standalone bot's storage home is not a directory and never appears.
func (a *App) filteredProjects() []Project {
	projects := a.workProjects()
	if cleanName(a.sidebarFilter) == "" {
		return projects
	}
	out := make([]Project, 0, len(projects))
	for _, p := range projects {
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
	// chatRowError is a turn that ended in an error the person has not
	// answered: nothing is running, and nothing will move without them.
	chatRowError
)

// chatActivityFor reuses the phone's vocabulary (remoteChatStatus), so a
// chat that waits on a person reads the same in the sidebar and on the
// phone. A pending card is more specific than the run's generic blocked
// status: a question asks for an answer, an approval for a decision.
func (a *App) chatActivityFor(chat *chatState) (chatRowActivity, Run) {
	f := chat.itemFacts()
	question, approval := f.hasPendingQuestion, f.hasPendingApproval
	status, _ := remoteChatStatus(chat, a.runs)
	// Only the watched chat receives live cards. A background chat's host
	// summary also tells us when another client resolved a cached prompt.
	if link := a.remoteChatLinkForHost(chat.meta.HostID); link != nil && link.state == remoteChatOnline {
		if summary, ok := link.hostChats[chat.meta.ID]; ok && (link.chatID != chat.meta.ID || !link.projected()) {
			question, approval, status = summary.NeedsAnswer, summary.NeedsApproval, summary.Status
		}
	}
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
	if chatErrored(chat) {
		return chatRowError, Run{}
	}
	return chatRowIdle, Run{}
}

// chatErrored reports a chat whose newest turn ended in an error: the last
// word is an error notice, with no prompt and no reply after it. Answering it
// starts a new turn, which clears the state; so does a turn that ended well.
func chatErrored(chat *chatState) bool {
	if chat == nil {
		return false
	}
	for i := len(chat.items) - 1; i >= 0; i-- {
		switch item := chat.items[i]; item.Kind {
		case ChatUser, ChatAssistant:
			return false
		case ChatNotice:
			if item.IsErr {
				return true
			}
		}
	}
	return false
}

// newWorkerView keeps configuration beside the task, stacking in small windows.
func (a *App) newWorkerView() {
	templateKey := sel(a, func() string {
		key := pathPickerOn(a.newWorker.On)
		if key == "" {
			key = localTemplateKey
		}
		return a.newWorker.Kind + "|" + key + "|" + templateCheckDigest(a.templates[key])
	})
	canCreate := sel(a, func() bool {
		return strings.TrimSpace(a.newWorker.Name) != "" && strings.TrimSpace(a.newWorker.Task) != "" && !a.sending
	})
	dialogPanel(a.bindBool(&a.newWorkerOpen), "new worker dialog", 500, func(width, height float32) {
		dialogHeader(jui.IconBot, "新建 worker", "", "cancel", func() { a.newWorkerOpen = false })
		if width < 560 {
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Gap(jui.Space12), s.Width(s.Fill)).Children(func() {
					a.newWorkerConfig()
					jui.DialogRule()
					a.newWorkerTask().Style(s.Height(140))
				})
			})
		} else {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(jui.Space20)).Children(func() {
				ui.ScrollView().Style(s.Width(230), s.NoShrink(true), s.Height(s.Fill), s.BorderColor(s.Palette.
					Border), s.Padding(0, jui.Space16, 0, 0), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
					a.newWorkerConfig()
				})
				a.newWorkerTask().Style(s.Grow(1), s.Height(s.Fill))
			})
		}
		// The worker form is tall: its foot hugs the buttons instead of
		// holding the modal's full band, so no field is squeezed away.
		ui.Dynamic(func() {
			dialogActionsHeight("esc 关闭", 0, func() {
				ui.DynamicOn(templateKey.Get, func(string) { a.newWorkerTemplateStatus() })
				ui.Spacer()
				actionButton(actionPrimary, "创建", "start", "启动 worker",
					!canCreate.Peek(),
					func() {
						a.startWorker()
						a.publishUI()
					})
			})
		})
	})
}

// newWorkerConfig labels every field in words, so the form reads without
// guessing what a glyph means; the layout keeps configuration in one
// compact column beside the task.
func (a *App) newWorkerConfig() {
	f := &a.newWorker
	fieldLabel := func(text string) {
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(52), s.NoShrink(true))
	}
	ui.Column().Style(s.Gap(jui.Space12), s.Width(s.Fill)).Label("worker configuration").Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			fieldLabel("名称")
			ui.TextInput(a.bindString(&f.Name)).OnChange(func() {
				a.syncBindings()
				a.publishUI()
			}).Label("name").Style(s.FontSize(textSize(textInterface, 0)), s.MinWidth(0), s.Grow(1)).AutoFocus()
		})
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			fieldLabel("类型")
			ui.Select(a.bindString(&f.Kind), []string{"claude", "codex", "pi"}).Label("kind").Style(s.MinWidth(0), s.Grow(1)).OnChange(func() {
				a.publishUI()
			})
		})
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			fieldLabel("机器")
			ui.Select(a.bindString(&f.On), a.workerMachineOptions()).Label("host").Style(s.MinWidth(0), s.Grow(1)).OnChange(func() {
				f.Cwd = ""
				a.publishUI()
			})
		})
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			fieldLabel("工作目录")
			a.pathField(pathPickerNewWorkerCwd, "cwd", f.On, &f.Cwd).Style(s.Grow(1))
		})
	})
}

// newWorkerTask is the first message: a labeled area with a placeholder
// that says what belongs in it, sized by its caller.
func (a *App) newWorkerTask() ui.Element {
	task := ui.Column().Style(s.Width(s.Fill), s.MinHeight(0), s.Gap(jui.Space4)).Label("worker task")
	task.Children(func() {
		ui.Text("任务").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		ui.TextArea(a.bindString(&a.newWorker.Task)).Lines(4, 8).OnChange(func() {
			a.syncBindings()
			a.publishUI()
		}).
			Placeholder("描述交给 worker 的第一条消息：要做什么、验收标准").Label("task").Style(s.FontSize(textSize(textBody, 0)), s.MinWidth(0), s.MinHeight(0), s.Grow(1), s.Width(s.Fill), s.Padding(jui.Space12), s.Background(s.Palette.
			Surface), s.BorderWidth(0), s.Radius(jui.RadiusSM))
	})
	return task
}

func (a *App) newWorkerTemplateStatus() {
	c := ui.Current()
	key := pathPickerOn(a.newWorker.On)
	if key == "" {
		key = localTemplateKey
	}
	state := a.templates[key]
	if state == nil {
		return
	}
	if state.loading || state.installing {
		a.spinner("worker-template", s.Palette.TextMuted)
		return
	}
	if !state.checked {
		return
	}
	for _, status := range state.precheck.Statuses {
		if string(status.Kind) == a.newWorker.Kind {
			glyph, color, tip := templateStatusAppearance(c.Theme(), status, state.homeErr)
			ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color)).Tooltip(tip)
			ui.Text("jijm-"+string(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0))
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
		d.err = i18n.T("Name cannot be empty", "名称不能为空")
		return
	case len([]rune(name)) > limit:
		d.err = fmt.Sprintf(i18n.T("Name is at most %d characters", "名称最多 %d 个字符"), limit)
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
	// No link (or an offline one) no longer refuses a rename: the title
	// lands locally and submitChatPresentation queues it in
	// pending_presentations for the host's next online transition.
	prevTitle, prevAutoTitle, prevLocked := c.meta.Title, c.meta.AutoTitle, c.meta.TitleLocked
	wasPlaceholder := c.placeholder
	c.meta.Title = name
	c.meta.AutoTitle = false
	c.meta.TitleLocked = true
	// A chosen name makes the chat real, so a held startup chat is written
	// and a loaded document keeps it.
	c.noteUsed()
	a.saveChats()
	if !wasPlaceholder {
		wantTitle := name
		// onFail fires only on an explicit host refusal
		// (bad_request/chat_refused); offline/transient failures queue
		// the rename instead of rolling the title back.
		a.submitChatPresentation(c, &wantTitle, nil, func(rpcErr error) {
			cur := a.chatByID(id)
			if cur != nil && cur.meta.Title == wantTitle {
				cur.meta.Title = prevTitle
				cur.meta.AutoTitle = prevAutoTitle
				cur.meta.TitleLocked = prevLocked
				a.saveChats()
			}
			a.notify("重命名同步失败："+rpcErr.Error(), true)
		})
	}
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
func (a *App) renameView() {
	d := &a.renameDialog
	nameSig := a.bindString(&d.name)
	nameCount := sel(a, func() int { return len([]rune(cleanName(nameSig.Peek()))) })
	errText := sel(a, func() string { return a.renameDialog.err })
	hasErr := sel(a, func() bool { return a.renameDialog.err != "" })
	ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
		panel.Style(jui.DialogMotion())
		dialogBody(dialogWidthForm, func() {
			limit := a.renameLimit()
			dialogHeader(jui.IconPencil, "重命名", "", "cancel rename", a.cancelRename)
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconHash).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Tooltip("name")
				ui.TextInput(nameSig).OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						a.confirmRename()
						a.publishUI()
						return true
					}
					return false
				}).OnChange(func() {
					a.publishUI()
				}).Label("rename name").Style(s.Grow(1)).AutoFocus()
			})
			ui.Show(hasErr, func() {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(errText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
				ui.Textf("%d / %d", nameCount, limit).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(func() s.Color {
					if nameCount.Get() > limit || hasErr.Get() {
						return s.Palette.Danger
					}
					return s.Palette.TextMuted
				}), s.SingleLine(true), s.NoShrink(true)).Tooltip(fmt.Sprintf("名称最多 %d 个字符", limit))
				actionButton(actionNeutral, "取消", "cancel rename", "", false, func() {
					a.cancelRename()
					a.publishUI()
				})
				actionButton(actionPrimary, "保存", "confirm rename", "", false, func() {
					a.confirmRename()
					a.publishUI()
				})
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

// chatNeverSent reports whether nothing was ever sent in this chat: it
// still carries the default title every send replaces, has no rows, no
// session, no send or draft in flight, nothing attached and no live
// worker. Deleting it loses nothing, so it needs no confirmation.
func (a *App) chatNeverSent(c *chatState) bool {
	if c == nil || c.meta.TitleLocked || !isDefaultChatTitle(c.meta.Title) {
		return false
	}
	if len(c.items) > 0 || c.meta.SessionID != "" || c.historyPending ||
		c.seq != 0 || c.sending || len(c.images) > 0 || len(c.attachments) > 0 {
		return false
	}
	if strings.TrimSpace(c.draft) != "" {
		return false
	}
	return a.liveWorkersForChat(c.meta.ID) == 0
}

// requestDeleteChat opens the centered confirmation for a chat.
func (a *App) requestDeleteChat(id string) {
	a.requestDeleteChatFrom(id, "")
}

// requestDeleteChatFrom opens the confirmation for a chat, anchored on the
// row named by anchor when one hosts it: the popover opens beside the row
// the person just clicked, so the confirm button is a short move away.
// A chat nothing was ever sent in has nothing to lose, so it is deleted
// at once instead.
func (a *App) requestDeleteChatFrom(id, anchor string) {
	c := a.chatByID(id)
	if c == nil {
		return
	}
	if a.chatNeverSent(c) {
		a.beginDeleteChat(id)
		return
	}
	impact := deleteImpact(a.liveWorkersForChat(id), "聊天")
	if a.projection != nil {
		unsent := 0
		for _, entry := range a.projection.OutboxForChat(id) {
			if entry.State != outboxSent {
				unsent++
			}
		}
		if unsent > 0 {
			sentence := fmt.Sprintf("含 %d 条未发送消息，将一并放弃", unsent)
			if impact != "" {
				impact += "；" + sentence
			} else {
				impact = sentence
			}
		}
	}
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteChatKind,
		id:     id,
		name:   sidebarChatTitle(c.meta.Title),
		impact: impact,
		anchor: anchor,
	}
}

// botDeleteImpact is the confirmation's one non-obvious consequence: delete
// archives every chat the bot owns, while its goals and memory files stay on
// disk and no transcript is removed.
const botDeleteImpact = "删除后会归档这个 bot 的 bot 聊天，以及它创建的所有工作聊天；它的 Goals 和记忆会保留在磁盘但不再显示。此操作不会删除聊天记录。"

// requestDeleteBot opens the centered confirmation for one bot.
func (a *App) requestDeleteBot(projectID, botID string) {
	a.requestDeleteBotFrom(projectID, botID, "")
}

// requestDeleteBotFrom opens the confirmation for one bot, anchored on the
// row or header button named by anchor when one hosts it. The primary never
// reaches this path: its row menu item is disabled, because the old chats and
// work chats all point at its key.
func (a *App) requestDeleteBotFrom(projectID, botID, anchor string) {
	project, ok := a.projectByID(strings.TrimSpace(projectID))
	if !ok {
		return
	}
	bot, ok := botByKey(project, botID)
	if !ok {
		return
	}
	name := strings.TrimSpace(bot.Name)
	if name == "" {
		name = BotDefaultName
	}
	impact := botDeleteImpact
	if project.BotHome {
		owned := core.BotProjects(a.projects, project.ID, bot.Key())
		if len(owned) > 0 {
			names := make([]string, 0, len(owned))
			for _, p := range owned {
				label := strings.TrimSpace(p.Name)
				if label == "" {
					label = p.ID
				}
				names = append(names, label)
			}
			impact = "删除后会解除对 " + strings.Join(names, "、") + " 的负责关系，并归档这个 Bot 的对话和工作聊天；Goals 和记忆仍保留在磁盘，不会删除聊天记录。"
		} else {
			impact = "删除后会归档这个 Bot 的对话并从列表移除；Goals 和记忆仍保留在磁盘，不会删除聊天记录。"
		}
	}
	a.confirmDialog = confirmDialogState{
		open:      true,
		kind:      deleteBotKind,
		id:        bot.Key(),
		projectID: project.ID,
		name:      name,
		impact:    impact,
		anchor:    anchor,
	}
}

// requestDeleteProject opens the centered confirmation for a project.
func (a *App) requestDeleteProject(id string) {
	a.requestDeleteProjectFrom(id, "")
}

// requestDeleteProjectFrom opens the confirmation for a project, anchored
// on the row named by anchor when one hosts it, naming its running
// workers. A busy orchestrator is not predicted in prose here: the
// confirmation disables the delete and states the reason beside it.
func (a *App) requestDeleteProjectFrom(id, anchor string) {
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
		anchor: anchor,
	}
}

// deleteRefusal is why the confirmed delete cannot run right now. Nothing
// holds a delete back today; the answer stays a named decision so a caller
// need not guess.
func (a *App) deleteRefusal() (string, bool) {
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
	if project, ok := a.projectByID(strings.TrimSpace(projectID)); ok && project.BotHome {
		if a.projection != nil || a.remoteHosts != nil || a.localExecutionHostID() != "" {
			a.submitBotDelete(projectID, botID, func(err error) {
				if err != nil {
					a.notify("删除 Bot 失败："+err.Error(), true)
				}
			})
			return
		}
		if _, err := a.deleteStandaloneBotLocal(projectID, botID); err != nil {
			a.notify("删除 Bot 失败："+err.Error(), true)
		}
		return
	}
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
}

// confirmDeleteView is the centered delete confirmation, the fallback for
// entries with no row to anchor on. An anchored confirmation never builds
// it: the hosting row's popover (confirmDeletePopover) owns the question.
func (a *App) confirmDeleteView() {
	d := &a.confirmDialog
	// The Show gate is the lifecycle: a Dialog built unconditionally keeps
	// its layer registered on the open signal, and would open centered even
	// while an anchored popover owns the confirmation.
	shown := sel(a, func() bool { return a.confirmDialog.open && a.confirmDialog.anchor == "" })
	ui.Show(shown, func() {
		ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
			panel.Style(jui.DialogMotion(), s.BorderWidth(0), s.Padding(jui.Space16, jui.Space20), s.Radius(jui.RadiusMD), s.Background(s.Palette.Background))
			dialogBody(dialogWidthConfirm, func() {
				a.confirmDeleteBody()
			})
		})
	})
}

// confirmDeletePopover builds the delete confirmation beside the row that
// asked for it, in the hostRebindPopover shape: the row carries the anchor
// element each frame, and only the row the confirmation names builds it.
// The popover opens next to the click that asked, so confirming is a short
// move instead of a trip to the screen's center.
func (a *App) confirmDeletePopover(anchorEl ui.Element, site, kind, id, projectID string, place ui.Placement) {
	target := &a.confirmDialog
	targetOpen := sel(a, func() bool {
		d := a.confirmDialog
		return d.open && d.anchor == site && d.kind == kind && d.id == id &&
			(kind != deleteBotKind || d.projectID == projectID)
	})
	ui.Show(targetOpen, func() {
		c := ui.Current()
		t := c.Theme()
		ui.Popover(anchorEl, a.bindBool(&target.open), func(panel ui.Element) {
			panel.Style(jui.MenuStyleForPlacement(place), s.Width(300), s.Padding(jui.Space12), s.Gap(jui.Space12), s.Radius(jui.RadiusMD),
				s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 24, Spread: 0, Color: s.RGBA(27, 27, 24, 0.12)})).
				Label("confirm delete popover")
			a.confirmDeleteBody()
		}, place)
	})
}

// confirmDeleteBody is the delete confirmation's content, shared by the
// centered dialog and the anchored popover: the name, the impact, and the
// shared destructive footer, whose cancel takes the initial focus.
func (a *App) confirmDeleteBody() {
	d := &a.confirmDialog
	impact := sel(a, func() string { return a.confirmDialog.impact })
	hasImpact := sel(a, func() bool { return a.confirmDialog.impact != "" })
	refused := sel(a, func() bool {
		_, no := a.deleteRefusal()
		return no
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(jui.IconTrash).Style(s.FontSize(14), s.TextColor(s.Palette.Danger), s.NoShrink(true)).Label("confirm delete")
			ui.Text("删除「"+d.name+"」？").Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		})
		ui.Show(hasImpact, func() {
			ui.Text(impact).Style(s.FontSize(textSize(textInterface, 0.5)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		})
	})
	ui.Dynamic(func() {
		canArchive := false
		var chatToArchive *chatState
		if d.kind == deleteChatKind {
			if c := a.chatByID(d.id); c != nil && ChatRoleOf(c.meta) != ChatRoleBot && !chatArchived(c) {
				canArchive = true
				chatToArchive = c
			}
		}
		if reason, no := a.deleteRefusal(); reason != "" {
			_ = no
			ui.Text(reason).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
		}
		jui.DialogRule()
		dialogActionsAuto("", func() {
			actionButton(actionNeutral, "取消", "cancel delete", "", false, func() {
				a.cancelDelete()
				a.publishUI()
			}).AutoFocus()
			if canArchive {
				actionButton(actionSoft, "先归档", "archive instead of delete", "", false, func() {
					a.cancelDelete()
					a.archiveChatFromSidebar(chatToArchive)
					a.publishUI()
				})
			}
			actionButton(actionDanger, "删除", "confirm delete action", "", refused.Get(), func() {
				a.confirmDelete()
				a.publishUI()
			})
		})
	})
}

// forgetChatPanels drops the view state that belongs to one chat before
// its metadata is removed: transcript folds, an attached terminal panel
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
			a.forgetToolFold(item.ID)
			delete(a.fileMore, item.ID)
		}
	}
}
