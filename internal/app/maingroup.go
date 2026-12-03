package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core/bottools"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
	"jijm/internal/mobilehost"
)

// mainGroupUIState is the main group page's projection and composer. The
// domain service owns durability and dispatch; this state is UI-thread only.
type mainGroupUIState struct {
	svc      *maingroup.Service
	err      string
	items    []maingroup.Item
	loaded   bool
	draft    string
	target   maingroup.Target
	targetUp bool
	// rememberFor is the message whose scope popover is open.
	rememberFor string
	// pending is the GUI's optimistic copy of messages the host has accepted
	// over RPC but the next snapshot has not returned yet. A pending row is
	// never durable here; the host owns acceptance and dispatch.
	pending     []maingroup.Item
	remoteItems []maingroup.Item
	refreshing  bool
	lastRefresh time.Time
	hostDown    bool
}

// mainGroupService opens the workspace feed once for an in-process runtime.
// A GUI client owns no feed service: it reads and writes the host's feed over
// the authenticated local transport, so opening a local replica here would
// create a second, non-authoritative record.
func (a *App) mainGroupService() *maingroup.Service {
	if a.guiClient {
		return nil
	}
	if a.group.svc != nil {
		return a.group.svc
	}
	if a.localDocs == nil {
		return nil
	}
	workspaceID := a.localDocs.WorkspaceID()
	cfg := maingroup.Config{
		WorkspaceID: workspaceID,
		DeviceID:    a.localDocs.DeviceID(),
		Store:       appMainGroupStore{svc: a.localDocs},
		Dispatch:    !a.guiClient,
		OnChange:    a.mainGroupChanged,
	}
	if !a.guiClient {
		cfg.Delivery = appMainGroupDelivery{a: a}
		cfg.Memory = appMainGroupMemory{a: a}
	}
	svc, err := maingroup.Open(cfg)
	if err != nil {
		a.group.err = err.Error()
		return nil
	}
	a.group.svc = svc
	a.group.items = svc.Items()
	a.group.loaded = true
	a.group.err = ""
	return svc
}

// startMainGroup installs the feed after the local documents are open. A host
// also recovers its outbox: any row left pending, delivering or waiting for a
// memory write is offered to the queue again.
func (a *App) startMainGroup(service *localDocsService) {
	if service == nil {
		return
	}
	if a.guiClient {
		// The GUI reads the host's snapshot over RPC. It installs no document
		// hook here because the host owns the feed document.
		return
	}
	if a.mainGroupService() == nil {
		return
	}
	// The first pump waits for projects and bot chats: a recovered message
	// whose Bot is not loaded yet must stay pending, not become a failure.
	a.pumpMainGroup()
}

// pumpMainGroup runs the host's recovered outbox once the project and chat
// documents are ready. A GUI replica never pumps.
func (a *App) pumpMainGroup() {
	if a.guiClient || a.stopping || !a.projectsLoaded || !a.chatsLoaded {
		return
	}
	svc := a.mainGroupService()
	if svc == nil {
		return
	}
	a.reconcileMainGroupExec()
	svc.Pump()
}

// mainGroupChanged refreshes the projection after a background mutation. It
// runs on the service's goroutine, so it hands the read to the UI thread.
func (a *App) mainGroupChanged() {
	a.submit(func() {
		svc := a.group.svc
		if svc == nil {
			return
		}
		a.group.items = svc.Items()
		a.refresh()
	})
}

// onMainGroupDocumentChanged reloads the feed. On a host the same pass
// reconciles executor state and restarts queued work; on a GUI the host is
// doing that against the shared document.
func (a *App) onMainGroupDocumentChanged() {
	if a.guiClient {
		a.refreshMainGroupRemote(true)
		return
	}
	svc := a.mainGroupService()
	if svc == nil {
		return
	}
	go func() {
		_ = svc.Reload(context.Background())
		a.submit(func() {
			if a.group.svc != svc {
				return
			}
			a.group.items = svc.Items()
			if !a.guiClient && a.projectsLoaded && a.chatsLoaded {
				a.reconcileMainGroupExec()
				svc.Pump()
			}
			a.refresh()
		})
	}()
}

// --- store adapter ---------------------------------------------------------

type appMainGroupStore struct {
	svc *localDocsService
}

func (s appMainGroupStore) Load(ctx maingroup.Context) ([]maingroup.Item, error) {
	rows, err := s.svc.MainGroupRows()
	if err != nil {
		return nil, err
	}
	out := make([]maingroup.Item, 0, len(rows))
	for _, row := range rows {
		out = append(out, mobilehost.MainGroupItemFromRow(row))
	}
	return out, nil
}

func (s appMainGroupStore) Append(ctx maingroup.Context, item maingroup.Item) error {
	_, _, err := s.svc.AppendMainGroupRow(item.ID, item.Kind, item.Text, mobilehost.MainGroupItemFields(item))
	return err
}

func (s appMainGroupStore) Update(ctx maingroup.Context, item maingroup.Item) error {
	return s.svc.UpdateMainGroupRow(item.ID, mobilehost.MainGroupItemFields(item))
}

func docString(fields map[string]any, name string) string {
	if value, ok := fields[name].(string); ok {
		return value
	}
	return ""
}

// --- delivery adapter ------------------------------------------------------

type appMainGroupDelivery struct {
	a *App
}

func (d appMainGroupDelivery) Deliver(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.a.mainGroupDeliver(item, false, ctx)
}

func (d appMainGroupDelivery) Retry(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.a.mainGroupDeliver(item, true, ctx)
}

type mainGroupDeliverResult struct {
	delivery maingroup.Delivery
	err      error
}

// mainGroupDeliver runs the write on the UI thread, because it resolves the
// live project and Bot chat there, and waits for it on the caller's goroutine.
func (a *App) mainGroupDeliver(item maingroup.Item, retry bool, ctx maingroup.Context) (maingroup.Delivery, error) {
	done := make(chan mainGroupDeliverResult, 1)
	a.submit(func() {
		delivery, err := a.mainGroupDeliverNow(item, retry)
		done <- mainGroupDeliverResult{delivery: delivery, err: err}
	})
	if ctx == nil {
		result := <-done
		return result.delivery, result.err
	}
	select {
	case <-ctx.Done():
		return maingroup.Delivery{}, ctx.Err()
	case result := <-done:
		return result.delivery, result.err
	}
}

// mainGroupDeliverNow writes one addressed prompt into the Bot's own chat
// document under a stable row id. The local chat executor then runs it exactly
// like a queued person message.
func (a *App) mainGroupDeliverNow(item maingroup.Item, retry bool) (maingroup.Delivery, error) {
	if a.localDocs == nil {
		return maingroup.Delivery{}, fmt.Errorf("本地文档尚未打开")
	}
	projectID := strings.TrimSpace(item.Target.ProjectID)
	project, ok := a.projectByID(projectID)
	if !ok {
		return maingroup.Delivery{}, fmt.Errorf("项目 %q 不存在或未加载", projectID)
	}
	bot, ok := botByKeyFold(project, item.Target.BotID)
	if !ok {
		return maingroup.Delivery{}, fmt.Errorf("Bot %q 不存在或已删除", item.Target.BotID)
	}
	c := a.botChatForBot(projectID, bot.Key())
	if c == nil && !a.guiClient {
		chat, _, err := a.EnsureBotChat(projectID, bot.Key())
		if err != nil {
			return maingroup.Delivery{}, err
		}
		c = a.chatByID(chat.ID)
	}
	if c == nil {
		return maingroup.Delivery{}, fmt.Errorf("Bot %q 还没有会话，等待工作区 host 创建", bot.Key())
	}
	if hostID := strings.TrimSpace(a.chatHostID(c)); hostID != "" && hostID != a.localExecutionHostID() {
		return maingroup.Delivery{}, fmt.Errorf("该 Bot 绑定在另一台主机，当前单机版暂不支持跨主机投递")
	}
	rowID := "mg-" + item.ID
	if retry || strings.TrimSpace(item.ChatID) != "" {
		attempt, err := a.localDocs.RetryChatItem(c.meta.ID, rowID)
		if err != nil {
			return maingroup.Delivery{}, err
		}
		if attempt == 0 {
			state, found, err := a.localDocs.ChatItemExec(c.meta.ID, rowID)
			if err != nil {
				return maingroup.Delivery{}, err
			}
			if !found {
				return maingroup.Delivery{}, fmt.Errorf("投递条目已不存在，无法重试")
			}
			if state == "" {
				if _, err := a.localDocs.AppendMainGroupDelivery(c.meta.ID, rowID,
					mainGroupPromptText(item), mainGroupDeliveryFields(item, a.localDocs.WorkspaceID())); err != nil {
					return maingroup.Delivery{}, err
				}
			}
		}
	} else {
		if _, err := a.localDocs.AppendMainGroupDelivery(c.meta.ID, rowID,
			mainGroupPromptText(item), mainGroupDeliveryFields(item, a.localDocs.WorkspaceID())); err != nil {
			return maingroup.Delivery{}, err
		}
	}
	if !a.guiClient {
		a.pumpChatExec(c.meta.ID)
	}
	return maingroup.Delivery{ChatID: c.meta.ID, ChatTitle: c.meta.Title, RowID: rowID}, nil
}

func mainGroupDeliveryFields(item maingroup.Item, workspace string) map[string]any {
	return mobilehost.MainGroupDeliveryFields(item, workspace)
}

// mainGroupPromptText is the user turn the Bot receives. A committed memory
// prerequisite is named explicitly; the Bot still owns reading it, and a
// missing entry must be reported rather than guessed.
func mainGroupPromptText(item maingroup.Item) string {
	return mobilehost.MainGroupPromptText(item)
}

// --- memory adapter --------------------------------------------------------

type appMainGroupMemory struct {
	a *App
}

type mainGroupMemoryTarget struct {
	bot     Bot
	project Project
	err     error
}

// Remember writes one explicit scoped memory with the message as its source.
// Resolution happens on the UI thread; the file write happens on the caller's
// queue goroutine.
func (m appMainGroupMemory) Remember(ctx maingroup.Context, item maingroup.Item, scope string) (string, error) {
	done := make(chan mainGroupMemoryTarget, 1)
	m.a.submit(func() {
		project, ok := m.a.projectByID(item.Target.ProjectID)
		if !ok {
			done <- mainGroupMemoryTarget{err: fmt.Errorf("项目 %q 不存在或未加载", item.Target.ProjectID)}
			return
		}
		bot, ok := botByKeyFold(project, item.Target.BotID)
		if !ok {
			done <- mainGroupMemoryTarget{err: fmt.Errorf("Bot %q 不存在或已删除", item.Target.BotID)}
			return
		}
		done <- mainGroupMemoryTarget{bot: bot, project: project}
	})
	resolved := <-done
	if resolved.err != nil {
		return "", resolved.err
	}
	parsed, err := memory.ParseScope(scope)
	if err != nil {
		return "", err
	}
	if !bottools.MayWriteMemoryScope(resolved.bot.MemoryScope, parsed) {
		return "", fmt.Errorf("该 Bot 不能写入 %s 记忆", parsed)
	}
	source := ""
	if m.a.localDocs != nil {
		workspace := m.a.localDocs.WorkspaceID()
		if workspace == "" {
			workspace = "local"
		}
		source = "maingroup/" + workspace + "/" + item.ID
	}
	if source == "" {
		return "", maingroup.ErrSourceMissing
	}
	root, err := BotMemoryRoot()
	if err != nil {
		return "", err
	}
	store, err := memory.Open(root)
	if err != nil {
		return "", err
	}
	entry := memory.Entry{
		Scope:      parsed,
		Kind:       memory.KindNote,
		Body:       item.Text,
		Source:     source,
		Confidence: memory.ConfidenceExplicit,
	}
	switch parsed {
	case memory.ScopeProject:
		entry.ProjectID = resolved.project.ID
		entry.BotID = resolved.bot.Key()
	case memory.ScopeProjectShared:
		entry.ProjectID = resolved.project.ID
	}
	written, err := store.Remember(entry)
	if err != nil {
		return "", err
	}
	return written.Entry.ID, nil
}

// --- app actions -----------------------------------------------------------

// sendMainGroup records one composer message. The draft is cleared before the
// service call, so the person can keep typing while the previous message is
// still queued, delivering, waiting for memory or running.
func (a *App) sendMainGroup() {
	text := strings.TrimSpace(a.group.draft)
	if text == "" {
		return
	}
	target := a.group.target
	a.group.draft = ""
	var pointer *maingroup.Target
	if target.Valid() {
		copied := target
		pointer = &copied
	}
	if a.guiClient {
		a.sendMainGroupRemote(text, pointer)
		return
	}
	svc := a.mainGroupService()
	if svc == nil {
		a.group.draft = text
		a.notify("主群组不可用："+a.group.err, true)
		return
	}
	item, err := svc.Submit(text, pointer)
	if err != nil {
		a.group.draft = text
		a.group.err = err.Error()
		a.notify("主群组发送失败："+err.Error(), true)
		return
	}
	a.group.err = ""
	a.group.items = svc.Items()
	_ = item
	a.refresh()
}

// retryMainGroup re-queues one failed row under its original id.
func (a *App) retryMainGroup(id string) {
	if a.guiClient {
		item, ok := a.mainGroupItem(id)
		if !ok {
			return
		}
		a.retryMainGroupRemote(item)
		return
	}
	svc := a.group.svc
	if svc == nil {
		return
	}
	if _, err := svc.Retry(id); err != nil {
		a.notify("重试失败："+err.Error(), true)
		return
	}
	a.group.items = svc.Items()
	a.pumpMainGroup()
	a.refresh()
}

// rememberMainGroup attaches an explicit scoped memory write to one message.
func (a *App) rememberMainGroup(id, scope string) {
	if a.guiClient {
		a.rememberMainGroupRemote(id, scope)
		return
	}
	svc := a.group.svc
	if svc == nil {
		return
	}
	if _, err := svc.Remember(id, scope); err != nil {
		a.notify("记忆写入失败："+err.Error(), true)
		return
	}
	a.group.rememberFor = ""
	a.group.items = svc.Items()
	a.refresh()
}

// mainGroupCanRemember applies the Bot's own memory policy in the menu, so a
// disabled scope explains itself instead of failing after the click.
func (a *App) mainGroupCanRemember(item maingroup.Item, scope memory.Scope) (bool, string) {
	if !item.Target.Valid() {
		return false, "这条消息没有 Bot 目标"
	}
	project, ok := a.projectByID(item.Target.ProjectID)
	if !ok {
		return false, "项目不存在或未加载"
	}
	bot, ok := botByKeyFold(project, item.Target.BotID)
	if !ok {
		return false, "Bot 不存在或已删除"
	}
	if !bottools.MayWriteMemoryScope(bot.MemoryScope, scope) {
		return false, "该 Bot 不能写入这个范围的记忆"
	}
	return true, ""
}

// --- executor reconciliation and reply projection --------------------------

// reconcileMainGroupExec mirrors the Bot chat's durable executor state onto
// the feed after a restart or a synced document change.
func (a *App) reconcileMainGroupExec() {
	svc := a.group.svc
	if svc == nil || a.localDocs == nil || a.guiClient {
		return
	}
	for _, item := range svc.Items() {
		if !item.Target.Valid() || item.ChatID == "" || item.RowID == "" {
			continue
		}
		if item.State != maingroup.StateQueued && item.State != maingroup.StateRunning {
			continue
		}
		state, found, err := a.localDocs.ChatItemExec(item.ChatID, item.RowID)
		if err != nil {
			continue
		}
		if !found {
			svc.MarkState(item.ID, maingroup.StateError, "投递条目已不存在", item.Attempt)
			continue
		}
		switch state {
		case "", "queued", "waiting_blob":
			// Still the host's queued work.
		case "running":
			svc.MarkState(item.ID, maingroup.StateRunning, "", item.Attempt)
		case "done":
			a.projectMainGroupReply(item.ChatID, item.RowID, item.ID, maingroup.StateDone, "", item.Attempt)
		case "error":
			svc.MarkState(item.ID, maingroup.StateError, "Bot 执行失败", item.Attempt)
		case "interrupted":
			svc.MarkState(item.ID, maingroup.StateInterrupted, "执行被中断，可重试", item.Attempt)
		}
	}
}

// projectMainGroupTurn is called when one chat executor turn settles.
func (a *App) projectMainGroupTurn(c *chatState, turn *chatExecTurn, state, errText string) {
	if a.guiClient || a.localDocs == nil || c == nil || turn == nil {
		return
	}
	if ChatRoleOf(c.meta) != ChatRoleBot {
		return
	}
	fields, found, err := a.localDocs.ChatItemFields(c.meta.ID, turn.ItemID)
	if err != nil || !found {
		return
	}
	messageID := docString(fields, "main_group_message_id")
	if messageID == "" {
		return
	}
	a.projectMainGroupReply(c.meta.ID, turn.ItemID, messageID, state, errText, turn.Attempt)
}

// projectMainGroupReply projects the assistant rows of one finished turn back
// into the feed. A failure carries the cause instead of a fabricated reply.
func (a *App) projectMainGroupReply(chatID, rowID, messageID, state, errText string, attempt int) {
	svc := a.group.svc
	if svc == nil {
		return
	}
	switch state {
	case maingroup.StateDone:
		text, replyRow, title := a.mainGroupReplyFor(chatID, rowID)
		if strings.TrimSpace(text) != "" {
			if _, err := svc.AttachReply(maingroup.Item{
				ID:      "reply-" + messageID,
				Text:    text,
				Time:    time.Now(),
				ReplyTo: messageID,
				ChatID:  chatID, ChatTitle: title, RowID: replyRow,
			}); err != nil {
				a.notify("主群组结果保存失败："+err.Error(), true)
			}
		} else {
			_ = svc.MarkState(messageID, maingroup.StateDone, "", attempt)
		}
	case maingroup.StateError:
		svc.MarkState(messageID, maingroup.StateError, errText, attempt)
	case maingroup.StateInterrupted:
		svc.MarkState(messageID, maingroup.StateInterrupted, errText, attempt)
	}
	a.group.items = svc.Items()
	a.refresh()
}

// mainGroupReplyFor collects the assistant text of one executor turn and its
// first row id.
func (a *App) mainGroupReplyFor(chatID, rowID string) (text, replyRow, title string) {
	var rows []ChatItem
	if c := a.chatByID(chatID); c != nil {
		rows = append(rows, c.items...)
		title = c.meta.Title
	} else if a.localDocs != nil {
		items, err := a.localDocs.LoadChatItems(chatID)
		if err == nil {
			rows = items
		}
	}
	var parts []string
	for _, row := range rows {
		if row.Kind != ChatAssistant || row.Subagent {
			continue
		}
		if row.ReplyTo != rowID {
			continue
		}
		if value := strings.TrimSpace(row.Text); value != "" {
			parts = append(parts, value)
			if replyRow == "" {
				replyRow = firstNonEmpty(row.DocID, row.ID)
			}
		}
	}
	return strings.Join(parts, "\n\n"), replyRow, title
}

// noteMainGroupWorkChat records a work chat the Bot opened while answering a
// main group message. The feed links to it; the message association is the
// acceptance evidence.
func (a *App) noteMainGroupWorkChat(botChatID, workChatID, title string) {
	svc := a.group.svc
	if svc == nil || a.localDocs == nil || a.guiClient {
		return
	}
	turn := a.chatExec.Active[botChatID]
	if turn == nil || turn.ItemID == "" {
		return
	}
	fields, found, err := a.localDocs.ChatItemFields(botChatID, turn.ItemID)
	if err != nil || !found {
		return
	}
	messageID := docString(fields, "main_group_message_id")
	if messageID == "" {
		return
	}
	_ = svc.AddAssociation(messageID, maingroup.Association{
		ChatID: workChatID, Title: title, Kind: "work",
	})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
