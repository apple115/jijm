package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

// startMainGroup opens the one authoritative group feed of this workspace.
// The headless host dispatches: it writes each addressed message into the
// target Bot's chat document, where the existing executor runs it in order.
// The desktop GUI and iPhones read and write this same feed over RPC; the GUI
// keeps its own replica only for the chat documents the host already syncs.
func (r *hostRuntime) startMainGroup() {
	if r.docs == nil {
		return
	}
	svc, err := maingroup.Open(maingroup.Config{
		WorkspaceID: r.docs.WorkspaceID(),
		DeviceID:    r.docs.DeviceID(),
		Store:       mobilehost.NewMainGroupStore(r.docs),
		Delivery:    hostMainGroupDelivery{r: r},
		Memory:      hostMainGroupMemory{r: r},
		Dispatch:    true,
		OnChange:    r.mainGroupChanged,
		OnError: func(err error) {
			r.notice("主群组状态保存失败："+err.Error(), true)
		},
	})
	if err != nil {
		r.notice("主群组打开失败："+err.Error(), true)
		return
	}
	r.group = svc
}

func (r *hostRuntime) mainGroupChanged() {
	// The service mutates from its own queue goroutine; the host projection is
	// loop-owned, so hand the publish wake over rather than reading it here.
	r.post(r.mobileChanged)
}

// mainGroupDocumentsChanged reloads the feed when another replica (or this
// host's own store adapter) wrote it, then offers recovered rows to the
// delivery queue. It runs on the host loop.
func (r *hostRuntime) mainGroupDocumentsChanged(docID string) {
	if r.group == nil || r.docs == nil {
		return
	}
	if docID != "" && docID != "chat-"+r.docs.MainGroupChatID() {
		return
	}
	_ = r.group.Reload(context.Background())
	r.mainGroupReconcile()
	r.group.Pump()
}

// mainGroupReconcile mirrors durable executor state onto rows left queued or
// running by a previous host process. The turn-settled callback covers live
// turns; this pass covers a restart and a document applied from another
// replica.
func (r *hostRuntime) mainGroupReconcile() {
	if r.group == nil || r.docs == nil {
		return
	}
	for _, item := range r.group.Items() {
		if !item.Target.Valid() || item.ChatID == "" || item.RowID == "" {
			continue
		}
		if item.State != maingroup.StateQueued && item.State != maingroup.StateRunning &&
			item.State != maingroup.StateDelivering && item.State != maingroup.StatePending {
			continue
		}
		state, found, err := r.docs.ChatItemExec(item.ChatID, item.RowID)
		if err != nil {
			continue
		}
		if !found {
			_ = r.group.MarkState(item.ID, maingroup.StateError, "投递条目已不存在", item.Attempt)
			continue
		}
		switch state {
		case "", "queued", "waiting_blob":
			_ = r.group.MarkState(item.ID, maingroup.StateQueued, "", item.Attempt)
		case "running":
			_ = r.group.MarkState(item.ID, maingroup.StateRunning, "", item.Attempt)
		case "done":
			r.mainGroupProjectReply(item.ChatID, item.RowID, item.ID, item.Attempt)
		case "error":
			_ = r.group.MarkState(item.ID, maingroup.StateError, "Bot 执行失败", item.Attempt)
		case "interrupted":
			_ = r.group.MarkState(item.ID, maingroup.StateInterrupted, "执行被中断，可重试", item.Attempt)
		}
	}
}

// mainGroupExecState is the real executor's settle callback. It mirrors the
// state of a delivered group row and projects the assistant reply exactly
// once when the turn is done.
func (r *hostRuntime) mainGroupExecState(chatID, itemID, state string, attempt int, errText string) {
	if r.group == nil || r.docs == nil || itemID == "" {
		return
	}
	fields, found, err := r.docs.ChatItemFields(chatID, itemID)
	if err != nil || !found {
		return
	}
	messageID, _ := fields["main_group_message_id"].(string)
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return
	}
	switch state {
	case "queued", "waiting_blob":
		_ = r.group.MarkState(messageID, maingroup.StateQueued, "", attempt)
	case "running":
		_ = r.group.MarkState(messageID, maingroup.StateRunning, "", attempt)
	case "done":
		r.mainGroupProjectReply(chatID, itemID, messageID, attempt)
	case "error":
		_ = r.group.MarkState(messageID, maingroup.StateError, errText, attempt)
	case "interrupted":
		_ = r.group.MarkState(messageID, maingroup.StateInterrupted, errText, attempt)
	}
}

// mainGroupProjectReply copies the assistant rows of one settled turn into the
// feed under a stable reply id. A replay returns the existing row, so a
// duplicate settle callback cannot create a second acceptance message.
func (r *hostRuntime) mainGroupProjectReply(chatID, rowID, messageID string, attempt int) {
	if r.group == nil || r.docs == nil {
		return
	}
	items, err := r.docs.LoadChatItems(chatID)
	if err != nil {
		return
	}
	var parts []string
	replyRow := ""
	for _, item := range items {
		if item.Kind != core.ChatAssistant || item.Subagent || item.ReplyTo != rowID {
			continue
		}
		if text := strings.TrimSpace(item.Text); text != "" {
			parts = append(parts, text)
			if replyRow == "" {
				replyRow = item.DocID
				if replyRow == "" {
					replyRow = item.ID
				}
			}
		}
	}
	if len(parts) == 0 {
		_ = r.group.MarkState(messageID, maingroup.StateDone, "", attempt)
		return
	}
	title := ""
	if meta, ok := r.docs.ChatMeta(chatID); ok {
		title = meta.Title
	}
	if _, err := r.group.AttachReply(maingroup.Item{
		ID:        "reply-" + messageID,
		Text:      strings.Join(parts, "\n\n"),
		Time:      time.Now(),
		ReplyTo:   messageID,
		ChatID:    chatID,
		ChatTitle: title,
		RowID:     replyRow,
	}); err != nil {
		r.notice("主群组结果保存失败："+err.Error(), true)
	}
}

// mainGroupWorkChat links a work chat the Bot opened while answering a group
// message. The association is the acceptance evidence the desktop opens.
func (r *hostRuntime) mainGroupWorkChat(botChatID, workChatID, title string) {
	if r.group == nil {
		return
	}
	messageID := r.mainGroupActiveMessage(botChatID)
	if messageID == "" {
		return
	}
	_ = r.group.AddAssociation(messageID, maingroup.Association{
		ChatID: workChatID, Title: title, Kind: "work",
	})
}

// mainGroupActiveMessage names the group row whose delivered turn is running
// in botChatID. The document row is authoritative; the feed is the fallback
// when the exec record is already gone.
func (r *hostRuntime) mainGroupActiveMessage(botChatID string) string {
	if r.docs != nil {
		if items, err := r.docs.LoadChatItems(botChatID); err == nil {
			for i := len(items) - 1; i >= 0; i-- {
				if items[i].Kind != core.ChatUser || items[i].ExecState != "running" {
					continue
				}
				if fields, found, err := r.docs.ChatItemFields(botChatID, items[i].DocID); err == nil && found {
					if id, _ := fields["main_group_message_id"].(string); strings.TrimSpace(id) != "" {
						return strings.TrimSpace(id)
					}
				}
			}
		}
	}
	if r.group == nil {
		return ""
	}
	feed := r.group.Items()
	for i := len(feed) - 1; i >= 0; i-- {
		item := feed[i]
		if item.ChatID != botChatID {
			continue
		}
		if item.State == maingroup.StateRunning || item.State == maingroup.StateQueued ||
			item.State == maingroup.StateDelivering {
			return item.ID
		}
	}
	return ""
}

// --- delivery port ---------------------------------------------------------

type hostMainGroupDelivery struct {
	r *hostRuntime
}

func (d hostMainGroupDelivery) Deliver(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.r.mainGroupDeliver(item, false, ctx)
}

func (d hostMainGroupDelivery) Retry(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.r.mainGroupDeliver(item, true, ctx)
}

func (r *hostRuntime) mainGroupDeliver(item maingroup.Item, retry bool, ctx maingroup.Context) (maingroup.Delivery, error) {
	type result struct {
		delivery maingroup.Delivery
		err      error
	}
	done := make(chan result, 1)
	run := func() {
		delivery, err := r.mainGroupDeliverNow(item, retry)
		done <- result{delivery: delivery, err: err}
	}
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-ctx.Done():
			return maingroup.Delivery{}, ctx.Err()
		default:
		}
	}
	if err := r.callLoop(context.Background(), run); err != nil {
		return maingroup.Delivery{}, err
	}
	select {
	case got := <-done:
		return got.delivery, got.err
	case <-r.ctx.Done():
		return maingroup.Delivery{}, r.ctx.Err()
	}
}

// mainGroupDeliverNow writes the addressed prompt as one durable user row in
// the Bot's own chat. The synthetic author is what the existing executor
// claims; the stable row id makes a replay find the first write.
func (r *hostRuntime) mainGroupDeliverNow(item maingroup.Item, retry bool) (maingroup.Delivery, error) {
	if r.docs == nil || r.bot == nil {
		return maingroup.Delivery{}, fmt.Errorf("host 尚未就绪")
	}
	if _, ok := r.bot.LocalProject(item.Target.ProjectID); !ok {
		return maingroup.Delivery{}, fmt.Errorf("项目 %q 不存在或不属于本机", item.Target.ProjectID)
	}
	chat, _, err := r.bot.EnsureBotChat(item.Target.ProjectID, item.Target.BotID)
	if err != nil {
		return maingroup.Delivery{}, err
	}
	rowID := "mg-" + item.ID
	if retry || strings.TrimSpace(item.ChatID) != "" {
		attempt, err := r.docs.RetryChatItem(chat.ID, rowID)
		if err != nil {
			return maingroup.Delivery{}, err
		}
		if attempt == 0 {
			state, found, err := r.docs.ChatItemExec(chat.ID, rowID)
			if err != nil {
				return maingroup.Delivery{}, err
			}
			if !found {
				return maingroup.Delivery{}, fmt.Errorf("投递条目已不存在，无法重试")
			}
			if state == "" {
				if _, err := r.docs.AppendMainGroupDelivery(chat.ID, rowID,
					mobilehost.MainGroupPromptText(item), mobilehost.MainGroupDeliveryFields(item, r.docs.WorkspaceID())); err != nil {
					return maingroup.Delivery{}, err
				}
			}
		}
	} else {
		if _, err := r.docs.AppendMainGroupDelivery(chat.ID, rowID,
			mobilehost.MainGroupPromptText(item), mobilehost.MainGroupDeliveryFields(item, r.docs.WorkspaceID())); err != nil {
			return maingroup.Delivery{}, err
		}
	}
	r.ChatRuntime.DocumentsChanged("chat-" + chat.ID)
	return maingroup.Delivery{ChatID: chat.ID, ChatTitle: chat.Title, RowID: rowID}, nil
}

// --- memory port -----------------------------------------------------------

type hostMainGroupMemory struct {
	r *hostRuntime
}

func (m hostMainGroupMemory) Remember(_ maingroup.Context, item maingroup.Item, scope string) (string, error) {
	if m.r.bot == nil || m.r.docs == nil {
		return "", fmt.Errorf("host 尚未就绪")
	}
	project, ok := m.r.bot.LocalProject(item.Target.ProjectID)
	if !ok {
		return "", fmt.Errorf("项目 %q 不存在或不属于本机", item.Target.ProjectID)
	}
	bot, err := m.r.bot.BotRecord(item.Target.ProjectID, item.Target.BotID)
	if err != nil {
		return "", err
	}
	parsed, err := memory.ParseScope(scope)
	if err != nil {
		return "", err
	}
	if !bottools.MayWriteMemoryScope(bot.MemoryScope, parsed) {
		return "", fmt.Errorf("该 Bot 不能写入 %s 记忆", parsed)
	}
	source := "maingroup/" + strings.TrimSpace(m.r.docs.WorkspaceID()) + "/" + item.ID
	root, err := core.BotMemoryRoot()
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
		entry.ProjectID = project.ID
		entry.BotID = bot.Key()
	case memory.ScopeProjectShared:
		entry.ProjectID = project.ID
	}
	written, err := store.Remember(entry)
	if err != nil {
		return "", err
	}
	return written.Entry.ID, nil
}

// --- remote.MainGroupBackend ----------------------------------------------

func (r *hostRuntime) MainGroupSnapshot(params remote.MainGroupSnapshotParams) (remote.MainGroupSnapshotResult, error) {
	result := remote.MainGroupSnapshotResult{
		Entries: []remote.MainGroupEntry{},
		Members: []remote.MainGroupMember{},
	}
	if r.group == nil {
		return result, remote.ErrNotReady
	}
	result.WorkspaceID = r.group.WorkspaceID()
	items := r.group.Items()
	byID := make(map[string]maingroup.Item, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	if params.BeforeMS > 0 {
		filtered := items[:0]
		for _, item := range items {
			if item.Time.UnixMilli() < params.BeforeMS {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	limit := params.Limit
	if limit <= 0 || limit > remote.MainGroupEntriesMax {
		limit = remote.MainGroupEntriesMax
	}
	if len(items) > limit {
		items = items[len(items)-limit:]
		result.Truncated = true
	}
	for _, item := range items {
		result.Entries = append(result.Entries, mainGroupEntry(item, byID))
	}
	if result.Truncated && len(result.Entries) > 0 {
		result.OldestCreatedMS = result.Entries[0].CreatedMS
	}
	result.Members = r.mainGroupMembers()
	return result, nil
}

func mainGroupEntry(item maingroup.Item, byID map[string]maingroup.Item) remote.MainGroupEntry {
	entry := remote.MainGroupEntry{
		ID:           item.ID,
		CreatedMS:    item.Time.UnixMilli(),
		Kind:         item.Kind,
		Text:         item.Text,
		State:        item.State,
		SourceChatID: item.ChatID,
		SourceItemID: item.RowID,
		ReplyTo:      item.ReplyTo,
		ChatTitle:    item.ChatTitle,
		Attempt:      item.Attempt,
		Error:        item.Error,
		MemoryScope:  item.MemoryScope,
		MemoryState:  item.MemoryState,
		MemoryError:  item.MemoryError,
	}
	switch item.Kind {
	case maingroup.ItemKindReply:
		entry.Kind = "bot"
	case maingroup.ItemKindNotice:
		entry.Kind = "event"
	}
	target := item.Target
	if parent, ok := byID[item.ReplyTo]; ok && !target.Valid() {
		target = parent.Target
	}
	if target.Valid() {
		entry.ProjectID = target.ProjectID
		entry.BotID = target.BotID
		entry.BotName = target.BotName
	}
	for _, assoc := range item.Associations {
		entry.Associations = append(entry.Associations, remote.MainGroupAssociation{
			ChatID: assoc.ChatID, Title: assoc.Title, RowID: assoc.RowID, Kind: assoc.Kind,
		})
	}
	return entry
}

func (r *hostRuntime) mainGroupMembers() []remote.MainGroupMember {
	if r.docs == nil {
		return []remote.MainGroupMember{}
	}
	out := []remote.MainGroupMember{}
	for _, project := range r.docs.ProjectList() {
		projectID := strings.TrimSpace(project.ID)
		if projectID == "" {
			continue
		}
		if _, ok := r.hostProject(projectID); !ok {
			continue
		}
		for _, bot := range core.ProjectBots(project) {
			key := strings.TrimSpace(bot.Key())
			if key == "" {
				continue
			}
			out = append(out, remote.MainGroupMember{
				ProjectID:   projectID,
				ProjectName: project.Name,
				BotID:       key,
				Name:        firstNonEmpty(bot.Name, core.BotDefaultName),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectName != out[j].ProjectName {
			return out[i].ProjectName < out[j].ProjectName
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].BotID < out[j].BotID
	})
	return out
}

func (r *hostRuntime) MainGroupSend(deviceID string, params remote.MainGroupSendParams) (remote.MainGroupSendResult, error) {
	if r.group == nil {
		return remote.MainGroupSendResult{}, remote.ErrNotReady
	}
	text := strings.TrimSpace(params.Text)
	if text == "" {
		return mainGroupRefusal("bad_request", "消息内容为空"), nil
	}
	projectID := strings.TrimSpace(params.ProjectID)
	botID := strings.TrimSpace(params.BotID)
	var target *maingroup.Target
	if projectID != "" {
		target = &maingroup.Target{ProjectID: projectID, BotID: botID}
		// A retry must resolve the captured ids, not today's names. Only a
		// first submission needs a live project and Bot record.
		if existing, ok := r.group.Item(params.ID); !ok || !existing.Target.Valid() {
			project, ok := r.bot.LocalProject(projectID)
			if !ok {
				return mainGroupRefusal("unknown_project", "项目不存在或不属于本机"), nil
			}
			bot, err := r.bot.BotRecord(projectID, botID)
			if err != nil {
				return mainGroupRefusal("unknown_bot", "Bot 不存在或已删除"), nil
			}
			target.BotID = bot.Key()
			target.BotName = bot.Name
			target.ProjectName = project.Name
			target.HostID = project.HostID
		}
	}
	item, err := r.group.SubmitIDFrom(deviceID, params.ID, text, target)
	if err != nil {
		code := "rejected"
		if errors.Is(err, maingroup.ErrIDConflict) {
			code = "conflict"
		}
		return mainGroupRefusal(code, err.Error()), nil
	}
	// An exact replay of a failed row is the retry path. It reuses the
	// original id, body and target; nothing new is appended.
	if item.State == maingroup.StateError || item.State == maingroup.StateInterrupted ||
		item.MemoryState == maingroup.MemoryFailed {
		if _, err := r.group.Retry(item.ID); err != nil && !errors.Is(err, maingroup.ErrNotRetryable) {
			return mainGroupRefusal("not_retryable", err.Error()), nil
		}
	}
	return remote.MainGroupSendResult{Accepted: true}, nil
}

func (r *hostRuntime) MainGroupRemember(deviceID string, params remote.MainGroupRememberParams) (remote.MainGroupRememberResult, error) {
	if r.group == nil {
		return remote.MainGroupRememberResult{}, remote.ErrNotReady
	}
	item, ok := r.group.Item(params.ID)
	if !ok {
		return remote.MainGroupRememberResult{}, maingroup.ErrMessageMissing
	}
	if sender := strings.TrimSpace(item.Sender); sender != "" && sender != strings.TrimSpace(deviceID) {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "conflict", Message: "这条消息属于另一台设备"},
		}, nil
	}
	if !item.Target.Valid() {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "no_target", Message: "这条消息没有 Bot 目标"},
		}, nil
	}
	project, ok := r.bot.LocalProject(item.Target.ProjectID)
	if !ok {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_project", Message: "项目不存在或不属于本机"},
		}, nil
	}
	bot, err := r.bot.BotRecord(item.Target.ProjectID, item.Target.BotID)
	if err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_bot", Message: "Bot 不存在或已删除"},
		}, nil
	}
	scope, err := memory.ParseScope(params.Scope)
	if err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "invalid_scope", Message: err.Error()},
		}, nil
	}
	if !bottools.MayWriteMemoryScope(bot.MemoryScope, scope) {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "invalid_scope", Message: "该 Bot 不能写入这个范围的记忆"},
		}, nil
	}
	if _, err := r.group.Remember(item.ID, string(scope)); err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "rejected", Message: err.Error()},
		}, nil
	}
	_ = project
	return remote.MainGroupRememberResult{Accepted: true}, nil
}

func mainGroupRefusal(code, message string) remote.MainGroupSendResult {
	return remote.MainGroupSendResult{Error: &remote.MainGroupSendError{Code: code, Message: message}}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
