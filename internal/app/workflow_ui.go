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

const (
	maxChatTitleRunes = 64

	maxProjectNameRunes = 64

	renameChatKind     = "chat"
	renameProjectKind  = "project"
	renameTerminalKind = "terminal"
	renameBotKind      = "bot"

	deleteChatKind    = "chat"
	deleteProjectKind = "project"
	deleteBotKind     = "bot"
)

type renameDialogState struct {
	open bool
	kind string
	id   string

	projectID string
	name      string

	err string
}

type confirmDialogState struct {
	open      bool
	kind      string
	id        string
	projectID string
	name      string
	impact    string

	anchor string
}

const (
	confirmAnchorChatRow     = "chat-row"
	confirmAnchorIPadChatRow = "ipad-chat-row"
	confirmAnchorProjectRow  = "project-row"
	confirmAnchorBotRow      = "bot-row"
	confirmAnchorBotBoard    = "bot-board"
)

func (a *App) docStore() DocStore {
	if a.docsOverride != nil {
		return a.docsOverride
	}
	return a.localDocs
}

func cleanName(name string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
}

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

type chatRowActivity int

const (
	chatRowIdle chatRowActivity = iota
	chatRowWorking
	chatRowBlocked
	chatRowApproval
	chatRowQuestion

	chatRowError
)

func (a *App) chatActivityFor(chat *chatState) (chatRowActivity, Run) {
	f := chat.itemFacts()
	question, approval := f.hasPendingQuestion, f.hasPendingApproval
	status, _ := remoteChatStatus(chat, a.runs)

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
		dialogHeader(jui.IconBot, "新建 worker", "", "cancel", func() { a.newWorkerOpen = false; a.publishUI() })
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
			glyph, color, tip := templateStatusAppearance(status, state.homeErr)
			ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color)).Tooltip(tip)
			ui.Text("jijm-"+string(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0))
			return
		}
	}
}

func (a *App) openRename(kind, id, name string) {
	a.renameDialog = renameDialogState{
		open: true,
		kind: kind,
		id:   id,
		name: name,
	}
}

func (a *App) openBotRename(projectID, botID, name string) {
	a.renameDialog = renameDialogState{
		open:      true,
		kind:      renameBotKind,
		id:        botID,
		projectID: projectID,
		name:      name,
	}
}

func (a *App) renameLimit() int {
	switch a.renameDialog.kind {
	case renameProjectKind:
		return maxProjectNameRunes
	case renameBotKind:
		return botNameMaxRunes
	}
	return maxChatTitleRunes
}

func (a *App) cancelRename() {
	a.renameDialog = renameDialogState{}
}

func (a *App) confirmRename() {
	d := &a.renameDialog
	name := cleanName(d.name)
	limit := a.renameLimit()
	switch {
	case name == "":
		d.err = i18n.T("Name required", "须填名称")
		return
	case len([]rune(name)) > limit:
		d.err = fmt.Sprintf(i18n.T("Max %d chars", "最多 %d 字"), limit)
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
	c.meta.AutoTitle = false
	c.meta.TitleLocked = true

	c.noteUsed()
	a.saveChats()
	return true
}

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

	updated := a.projects[index]
	updated.Name = name
	a.upsertProjectAsync(updated, nil)
	return true
}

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

func (a *App) liveWorkersForChat(id string) int {
	n := 0
	for _, r := range a.runs {
		if r.ChatID == id && r.State == "live" {
			n++
		}
	}
	return n
}

func (a *App) liveWorkersForProject(p Project) int {
	n := 0
	for _, r := range a.runs {
		if r.State == "live" && MatchRun(p, r) {
			n++
		}
	}
	return n
}

func deleteImpact(workers int, what string) string {
	if workers == 0 {
		return ""
	}
	return fmt.Sprintf("%d 个关联 worker 仍在运行；删除%s后它们保留在 hc 中",
		workers, what)
}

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

func (a *App) requestDeleteChat(id string) {
	a.requestDeleteChatFrom(id, "")
}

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
	a.confirmDialog = confirmDialogState{
		open:   true,
		kind:   deleteChatKind,
		id:     id,
		name:   sidebarChatTitle(c.meta.Title),
		impact: impact,
		anchor: anchor,
	}
}

const botDeleteImpact = "删除后会归档这个 bot 的 bot 聊天，以及它创建的所有工作聊天；它的 Goals 和记忆会保留在磁盘但不再显示。此操作不会删除聊天记录。"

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

func (a *App) requestDeleteProject(id string) {
	a.requestDeleteProjectFrom(id, "")
}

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

func (a *App) deleteRefusal() (string, bool) {
	return "", false
}

func (a *App) cancelDelete() {
	a.confirmDialog = confirmDialogState{}
}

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

func (a *App) deleteBotFromUI(projectID, botID string) {
	if project, ok := a.projectByID(strings.TrimSpace(projectID)); ok && project.BotHome {
		if a.remoteHosts != nil || a.localExecutionHostID() != "" {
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

func (a *App) confirmDeleteView() {
	d := &a.confirmDialog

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

type confirmDeleteSelKey struct {
	open      bool
	anchor    string
	kind      string
	id        string
	projectID string
}

func (a *App) initRootSelectors(c *ui.Context) {
	a.confirmSelCtx = c
	a.confirmSel = ui.NewSelector(sel(a, func() confirmDeleteSelKey {
		d := a.confirmDialog
		projectID := ""
		if d.kind == deleteBotKind {
			projectID = d.projectID
		}
		return confirmDeleteSelKey{
			open:      d.open,
			anchor:    d.anchor,
			kind:      d.kind,
			id:        d.id,
			projectID: projectID,
		}
	}))
	a.rebindSelCtx = c
	a.rebindSel = ui.NewSelector(sel(a, func() hostRebindSelKey {
		r := a.sidebarState.rebind
		return hostRebindSelKey{open: r.open, kind: r.kind, id: r.id}
	}))
}

func (a *App) confirmDeleteSelector() *ui.Selector[confirmDeleteSelKey] {
	c := ui.Current()
	if a.confirmSel == nil || a.confirmSelCtx != c {
		a.confirmSelCtx = c
		a.confirmSel = ui.NewSelector(sel(a, func() confirmDeleteSelKey {
			d := a.confirmDialog
			projectID := ""
			if d.kind == deleteBotKind {
				projectID = d.projectID
			}
			return confirmDeleteSelKey{
				open:      d.open,
				anchor:    d.anchor,
				kind:      d.kind,
				id:        d.id,
				projectID: projectID,
			}
		}))
	}
	return a.confirmSel
}

func (a *App) confirmDeletePopover(anchorEl ui.Element, site, kind, id, projectID string, place ui.Placement) {
	target := &a.confirmDialog
	confirmSel := a.confirmDeleteSelector()
	if kind != deleteBotKind {
		projectID = ""
	}
	key := confirmDeleteSelKey{open: true, anchor: site, kind: kind, id: id, projectID: projectID}
	ui.Show(func() bool { return confirmSel.Is(key) }, func() {
		c := ui.Current()
		ui.Popover(anchorEl, a.bindBool(&target.open), func(panel ui.Element) {
			panel.Style(jui.MenuStyleForPlacement(place), s.Width(func() float32 { return min(float32(300), max(220, c.Size().Get().Width-24)) }), s.Padding(jui.Space12), s.Gap(jui.Space12), s.Radius(jui.RadiusMD),
				s.Background(func() s.Color { return jui.RaisedSurface(ui.Current().Theme()) }), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 24, Spread: 0, Color: s.RGBA(27, 27, 24, 0.12)})).
				Label("confirm delete popover")
			a.confirmDeleteBody()
		}, place)
	})
}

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
			ui.Dynamic(func() {
				disabled := refused.Get()
				actionButton(actionDanger, "删除", "confirm delete action", "", disabled, func() {
					a.confirmDelete()
					a.publishUI()
				})
			})
		})
	})
}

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
