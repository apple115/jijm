package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/localstore"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

// hostMainGroups owns one authoritative feed per project. A Bot, a message id
// and a memory barrier are meaningful only inside one project, so the host
// never keeps a workspace-wide group service.
type hostMainGroups struct {
	r      *hostRuntime
	mu     sync.Mutex
	groups map[string]*maingroup.Service
}

// startMainGroup installs the project-keyed owner before any server can accept
// a phone or GUI request. Feeds themselves open lazily with their project.
func (r *hostRuntime) startMainGroup() {
	r.group = &hostMainGroups{r: r, groups: make(map[string]*maingroup.Service)}
}

// forProject returns the project's feed, opening it once. A project that this
// host does not own is unknown here, including a plain unaddressed message.
func (g *hostMainGroups) forProject(projectID string) (*maingroup.Service, error) {
	if g == nil || g.r == nil || g.r.docs == nil {
		return nil, remote.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, maingroup.ErrProjectRequired
	}
	if _, ok := g.r.bot.LocalProject(projectID); !ok {
		return nil, remote.ErrUnknownProject
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if svc := g.groups[projectID]; svc != nil {
		return svc, nil
	}
	svc, err := maingroup.Open(maingroup.Config{
		WorkspaceID: g.r.docs.WorkspaceID(),
		ProjectID:   projectID,
		DeviceID:    g.r.docs.DeviceID(),
		Store:       mobilehost.NewMainGroupStore(g.r.docs, projectID),
		Delivery:    hostMainGroupDelivery{r: g.r},
		Memory:      hostMainGroupMemory{r: g.r},
		Dispatch:    true,
		OnChange:    g.r.mainGroupChanged,
		OnError: func(err error) {
			g.r.notice("主群组状态保存失败："+err.Error(), true)
		},
	})
	if err != nil {
		return nil, err
	}
	g.groups[projectID] = svc
	g.importLegacy(projectID, svc)
	svc.Pump()
	return svc, nil
}

func (g *hostMainGroups) existing(projectID string) (*maingroup.Service, bool) {
	if g == nil {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	svc := g.groups[strings.TrimSpace(projectID)]
	return svc, svc != nil
}

func (g *hostMainGroups) all() []*maingroup.Service {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*maingroup.Service, 0, len(g.groups))
	for _, svc := range g.groups {
		out = append(out, svc)
	}
	return out
}

// sync opens every local project's feed, applies any legacy provenance-checked
// rows, then offers recovered work to each project's own queue. Two projects
// keep independent queues and memory barriers.
func (g *hostMainGroups) sync() {
	if g == nil || g.r == nil || g.r.docs == nil {
		return
	}
	for _, project := range g.r.docs.ProjectList() {
		projectID := strings.TrimSpace(project.ID)
		if projectID == "" {
			continue
		}
		if _, ok := g.r.bot.LocalProject(projectID); !ok {
			continue
		}
		svc, err := g.forProject(projectID)
		if err != nil {
			continue
		}
		g.importLegacy(projectID, svc)
		_ = svc.Reload(context.Background())
		svc.Pump()
	}
}

// importLegacy copies only rows whose project is verifiable: an addressed row
// naming this project, then a reply whose imported parent is already here.
// Unexplained rows stay in the legacy document for recovery.
func (g *hostMainGroups) importLegacy(projectID string, svc *maingroup.Service) {
	if g.r == nil || g.r.docs == nil {
		return
	}
	rows, err := g.r.docs.MainGroupLegacyRows()
	if err != nil {
		return
	}
	items := make([]maingroup.Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, mobilehost.MainGroupItemFromRow(row))
	}
	var replies []maingroup.Item
	for _, item := range items {
		if item.Target.Valid() {
			if strings.TrimSpace(item.Target.ProjectID) != projectID {
				continue
			}
			if hostID := strings.TrimSpace(item.Target.HostID); hostID != "" && hostID != g.r.docs.DeviceID() {
				continue
			}
			if !g.legacySourceLocal(projectID, item) {
				continue
			}
			_, _ = svc.Import(item)
			continue
		}
		if strings.TrimSpace(item.ReplyTo) != "" && g.legacySourceLocal(projectID, item) {
			replies = append(replies, item)
		}
	}
	for _, reply := range replies {
		_, _ = svc.Import(reply)
	}
}

// legacySourceLocal keeps a legacy row whose source chat belongs to another
// project or host out of this host's project feed.
func (g *hostMainGroups) legacySourceLocal(projectID string, item maingroup.Item) bool {
	chatID := strings.TrimSpace(item.ChatID)
	if chatID == "" || g.r == nil || g.r.docs == nil {
		return true
	}
	meta, ok := g.r.docs.ChatMeta(chatID)
	if !ok {
		return true
	}
	if metaProject := strings.TrimSpace(meta.ProjectID); metaProject != "" && metaProject != projectID {
		return false
	}
	hostID := strings.TrimSpace(meta.HostID)
	return hostID == "" || hostID == g.r.docs.DeviceID()
}

// mainGroupChanged wakes the host projection without reading loop-owned
// state from the service's queue goroutine.
func (r *hostRuntime) mainGroupChanged() {
	r.post(r.mobileChanged)
}

// mainGroupDocumentsChanged reloads project feeds when their own documents
// changed. Bot chat writes are handled by the executor settle callback.
func (r *hostRuntime) mainGroupDocumentsChanged(docID string) {
	if r.group == nil {
		return
	}
	if docID == "" {
		r.group.sync()
		r.mainGroupReconcile()
		return
	}
	if !localstore.IsMainGroupChatID(strings.TrimPrefix(docID, "chat-")) {
		return
	}
	for _, svc := range r.group.all() {
		_ = svc.Reload(context.Background())
		svc.Pump()
	}
}

// mainGroupReconcile mirrors durable executor state onto rows left queued or
// running by a previous host process. Each row is projected only into the
// feed of its own project.
func (r *hostRuntime) mainGroupReconcile() {
	if r.group == nil || r.docs == nil {
		return
	}
	for _, svc := range r.group.all() {
		for _, item := range svc.Items() {
			if !item.Target.Valid() || item.Target.ProjectID != svc.ProjectID() ||
				item.ChatID == "" || item.RowID == "" {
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
				_ = svc.MarkState(item.ID, maingroup.StateError, "投递条目已不存在", item.Attempt)
				continue
			}
			switch state {
			case "", "queued", "waiting_blob":
				_ = svc.MarkState(item.ID, maingroup.StateQueued, "", item.Attempt)
			case "running":
				_ = svc.MarkState(item.ID, maingroup.StateRunning, "", item.Attempt)
			case "done":
				r.mainGroupProjectReply(item.Target.ProjectID, item.ChatID, item.RowID, item.ID, item.Attempt)
			case "error":
				_ = svc.MarkState(item.ID, maingroup.StateError, "Bot 执行失败", item.Attempt)
			case "interrupted":
				_ = svc.MarkState(item.ID, maingroup.StateInterrupted, "执行被中断，可重试", item.Attempt)
			}
		}
	}
}

// mainGroupExecState is the real executor's settle callback. It finds the
// delivered row's project from the chat, never from a global current project.
func (r *hostRuntime) mainGroupExecState(chatID, itemID, state string, attempt int, errText string) {
	if r.group == nil || r.docs == nil || itemID == "" {
		return
	}
	fields, found, err := r.docs.ChatItemFields(chatID, itemID)
	if err != nil || !found {
		return
	}
	messageID := strings.TrimSpace(mobilehost.MainGroupMessageIDFromFields(fields))
	if messageID == "" {
		return
	}
	meta, ok := r.docs.ChatMeta(chatID)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	svc, ok := r.group.existing(projectID)
	if !ok {
		return
	}
	item, ok := svc.Item(messageID)
	if !ok || item.Target.ProjectID != projectID {
		return
	}
	switch state {
	case "queued", "waiting_blob":
		_ = svc.MarkState(messageID, maingroup.StateQueued, "", attempt)
	case "running":
		_ = svc.MarkState(messageID, maingroup.StateRunning, "", attempt)
	case "done":
		r.mainGroupProjectReply(projectID, chatID, itemID, messageID, attempt)
	case "error":
		_ = svc.MarkState(messageID, maingroup.StateError, errText, attempt)
	case "interrupted":
		_ = svc.MarkState(messageID, maingroup.StateInterrupted, errText, attempt)
	}
}

// mainGroupProjectReply copies the assistant rows of one settled turn into the
// feed belonging to the chat's project under a stable reply id.
func (r *hostRuntime) mainGroupProjectReply(projectID, chatID, rowID, messageID string, attempt int) {
	if r.group == nil || r.docs == nil {
		return
	}
	svc, ok := r.group.existing(projectID)
	if !ok {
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
		_ = svc.MarkState(messageID, maingroup.StateDone, "", attempt)
		return
	}
	title := ""
	if meta, ok := r.docs.ChatMeta(chatID); ok {
		title = meta.Title
	}
	if _, err := svc.AttachReply(maingroup.Item{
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
// message in the same project.
func (r *hostRuntime) mainGroupWorkChat(botChatID, workChatID, title string) {
	if r.group == nil || r.docs == nil {
		return
	}
	meta, ok := r.docs.ChatMeta(botChatID)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	svc, ok := r.group.existing(projectID)
	if !ok {
		return
	}
	messageID := r.mainGroupActiveMessage(projectID, botChatID)
	if messageID == "" {
		return
	}
	_ = svc.AddAssociation(messageID, maingroup.Association{
		ChatID: workChatID, Title: title, Kind: "work",
	})
}

// mainGroupActiveMessage names the group row whose delivered turn is running
// in botChatID, scoped to that chat's project.
func (r *hostRuntime) mainGroupActiveMessage(projectID, botChatID string) string {
	svc, ok := r.group.existing(projectID)
	if !ok {
		return ""
	}
	if r.docs != nil {
		if items, err := r.docs.LoadChatItems(botChatID); err == nil {
			for i := len(items) - 1; i >= 0; i-- {
				if items[i].Kind != core.ChatUser || items[i].ExecState != "running" {
					continue
				}
				if fields, found, err := r.docs.ChatItemFields(botChatID, items[i].DocID); err == nil && found {
					if id := strings.TrimSpace(mobilehost.MainGroupMessageIDFromFields(fields)); id != "" {
						if item, ok := svc.Item(id); ok && item.Target.ProjectID == projectID {
							return id
						}
					}
				}
			}
		}
	}
	feed := svc.Items()
	for i := len(feed) - 1; i >= 0; i-- {
		item := feed[i]
		if item.ChatID != botChatID || item.Target.ProjectID != projectID {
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
// the Bot chat that belongs to the message's project.
func (r *hostRuntime) mainGroupDeliverNow(item maingroup.Item, retry bool) (maingroup.Delivery, error) {
	if r.docs == nil || r.bot == nil {
		return maingroup.Delivery{}, fmt.Errorf("host 尚未就绪")
	}
	projectID := strings.TrimSpace(item.Target.ProjectID)
	if projectID == "" {
		return maingroup.Delivery{}, maingroup.ErrProjectRequired
	}
	if _, ok := r.bot.LocalProject(projectID); !ok {
		return maingroup.Delivery{}, fmt.Errorf("项目 %q 不存在或不属于本机", projectID)
	}
	chat, _, err := r.bot.EnsureBotChat(projectID, item.Target.BotID)
	if err != nil {
		return maingroup.Delivery{}, err
	}
	if strings.TrimSpace(chat.ProjectID) != projectID {
		return maingroup.Delivery{}, maingroup.ErrForeignTarget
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
	projectID := strings.TrimSpace(item.Target.ProjectID)
	if projectID == "" {
		return "", maingroup.ErrProjectRequired
	}
	project, ok := m.r.bot.LocalProject(projectID)
	if !ok {
		return "", fmt.Errorf("项目 %q 不存在或不属于本机", projectID)
	}
	bot, err := m.r.bot.BotRecord(projectID, item.Target.BotID)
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
	workspace := strings.TrimSpace(m.r.docs.WorkspaceID())
	if workspace == "" {
		workspace = "local"
	}
	source := "maingroup/" + workspace + "/" + projectID + "/" + item.ID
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
	svc, err := r.group.forProject(params.ProjectID)
	if err != nil {
		return result, err
	}
	result.WorkspaceID = svc.WorkspaceID()
	result.ProjectID = svc.ProjectID()
	items := svc.Items()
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
		if !r.mainGroupSourceVisible(svc.ProjectID(), item) {
			continue
		}
		result.Entries = append(result.Entries, mainGroupEntry(item, byID))
	}
	if result.Truncated && len(result.Entries) > 0 {
		result.OldestCreatedMS = result.Entries[0].CreatedMS
	}
	result.Members = r.mainGroupMembers(svc.ProjectID())
	return result, nil
}

// mainGroupSourceVisible drops a row whose source chat belongs to another
// project or host. A reference is never rewritten to point at a different
// record.
func (r *hostRuntime) mainGroupSourceVisible(projectID string, item maingroup.Item) bool {
	if item.Target.Valid() && strings.TrimSpace(item.Target.ProjectID) != projectID {
		return false
	}
	chatID := strings.TrimSpace(item.ChatID)
	if chatID == "" || r.docs == nil {
		return true
	}
	meta, ok := r.docs.ChatMeta(chatID)
	if !ok {
		return true
	}
	if metaProject := strings.TrimSpace(meta.ProjectID); metaProject != "" && metaProject != projectID {
		return false
	}
	hostID := strings.TrimSpace(meta.HostID)
	return hostID == "" || hostID == r.docs.DeviceID()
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

func (r *hostRuntime) mainGroupMembers(projectID string) []remote.MainGroupMember {
	if r.docs == nil {
		return []remote.MainGroupMember{}
	}
	out := []remote.MainGroupMember{}
	project, ok := r.bot.LocalProject(projectID)
	if !ok {
		return out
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
	sort.Slice(out, func(i, j int) bool {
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
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		return mainGroupRefusal("bad_request", "project_id required"), nil
	}
	if _, ok := r.bot.LocalProject(projectID); !ok {
		return mainGroupRefusal("unknown_project", "项目不存在或不属于本机"), nil
	}
	text := strings.TrimSpace(params.Text)
	if text == "" {
		return mainGroupRefusal("bad_request", "消息内容为空"), nil
	}
	svc, err := r.group.forProject(projectID)
	if err != nil {
		return mainGroupRefusal("unknown_project", err.Error()), nil
	}
	botID := strings.TrimSpace(params.BotID)
	var target *maingroup.Target
	if botID != "" {
		target = &maingroup.Target{ProjectID: projectID, BotID: botID}
		// A retry must resolve the captured ids, not today's names. Only a
		// first submission needs a live Bot record.
		if existing, ok := svc.Item(params.ID); !ok || !existing.Target.Valid() {
			bot, err := r.bot.BotRecord(projectID, botID)
			if err != nil {
				return mainGroupRefusal("unknown_bot", "Bot 不存在或已删除"), nil
			}
			target.BotID = bot.Key()
			target.BotName = bot.Name
			if project, ok := r.bot.LocalProject(projectID); ok {
				target.ProjectName = project.Name
				target.HostID = project.HostID
			}
		}
	}
	item, err := svc.SubmitIDFrom(deviceID, params.ID, text, target)
	if err != nil {
		code := "rejected"
		switch {
		case errors.Is(err, maingroup.ErrIDConflict):
			code = "conflict"
		case errors.Is(err, maingroup.ErrForeignTarget):
			code = "unknown_project"
		case errors.Is(err, maingroup.ErrProjectRequired):
			code = "bad_request"
		}
		return mainGroupRefusal(code, err.Error()), nil
	}
	if item.State == maingroup.StateError || item.State == maingroup.StateInterrupted ||
		item.MemoryState == maingroup.MemoryFailed {
		if _, err := svc.Retry(item.ID); err != nil && !errors.Is(err, maingroup.ErrNotRetryable) {
			return mainGroupRefusal("not_retryable", err.Error()), nil
		}
	}
	return remote.MainGroupSendResult{Accepted: true}, nil
}

func (r *hostRuntime) MainGroupRemember(deviceID string, params remote.MainGroupRememberParams) (remote.MainGroupRememberResult, error) {
	if r.group == nil {
		return remote.MainGroupRememberResult{}, remote.ErrNotReady
	}
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "bad_request", Message: "project_id required"},
		}, nil
	}
	svc, err := r.group.forProject(projectID)
	if err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_project", Message: err.Error()},
		}, nil
	}
	item, ok := svc.Item(params.ID)
	if !ok {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_message", Message: "这条消息不在该项目主群组中"},
		}, nil
	}
	if item.Target.ProjectID != projectID {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_project", Message: "这条消息属于另一个项目"},
		}, nil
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
	bot, err := r.bot.BotRecord(projectID, item.Target.BotID)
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
	if _, err := svc.Remember(item.ID, string(scope)); err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "rejected", Message: err.Error()},
		}, nil
	}
	return remote.MainGroupRememberResult{Accepted: true}, nil
}

func (r *hostRuntime) MainGroupRememberNote(deviceID string, params remote.MainGroupRememberNoteParams) (remote.MainGroupRememberResult, error) {
	if r.group == nil {
		return remote.MainGroupRememberResult{}, remote.ErrNotReady
	}
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "bad_request", Message: "project_id required"},
		}, nil
	}
	project, ok := r.bot.LocalProject(projectID)
	if !ok {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_project", Message: "项目不存在或不属于本机"},
		}, nil
	}
	bot, err := r.bot.BotRecord(projectID, strings.TrimSpace(params.BotID))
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
	svc, err := r.group.forProject(projectID)
	if err != nil {
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: "unknown_project", Message: err.Error()},
		}, nil
	}
	target := maingroup.Target{
		ProjectID: projectID, BotID: bot.Key(), BotName: bot.Name,
		ProjectName: project.Name, HostID: project.HostID,
	}
	if _, err := svc.RememberNote(deviceID, params.ID, params.Text, target, string(scope)); err != nil {
		code := "rejected"
		switch {
		case errors.Is(err, maingroup.ErrIDConflict):
			code = "conflict"
		case errors.Is(err, maingroup.ErrForeignTarget):
			code = "unknown_project"
		case errors.Is(err, maingroup.ErrEmptyMessage):
			code = "bad_request"
		case errors.Is(err, maingroup.ErrNoTarget):
			code = "unknown_bot"
		}
		return remote.MainGroupRememberResult{
			Error: &remote.MainGroupSendError{Code: code, Message: err.Error()},
		}, nil
	}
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
