package hostcore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/core"
	"jijm/internal/memory"
)

var botRuntimeTickEvery = 30 * time.Second

func (r *BotRuntime) Prompt(meta core.Chat) (string, string) {
	projectID := strings.TrimSpace(meta.ProjectID)
	botID := core.NormalizeChatRef(meta.BotID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	var recentHistory string
	if r != nil && r.cfg.Docs != nil && strings.TrimSpace(meta.ID) != "" {
		if items, err := r.cfg.Docs.LoadChatItems(meta.ID); err == nil {
			recentHistory = core.FormatBotRecentHistory(items, core.StripDSML)
		}
	}
	if r != nil && r.cfg.Docs != nil {
		if snap, err := r.snapshot(projectID, botID); err == nil {
			parts := core.BotPromptPartsFor(snap, bot.RunRequest{})
			parts.RecentHistory = recentHistory
			return core.BotSystemPrompt(snap, parts), snap.Cwd
		}
	}
	now := time.Now()
	snap := core.BotRunSnapshot{
		ProjectID: projectID,
		Bot:       core.DefaultBot(projectID, now),
		BotChat:   meta,
		Now:       now,
	}
	if r != nil && r.cfg.Docs != nil {
		snap.Cwd = r.cfg.Docs.Dir()
		if project, ok := r.localProject(projectID); ok {
			snap.ProjectName = project.Name
			if strings.TrimSpace(project.Path) != "" {
				snap.Cwd = project.Path
			}
			if stored, ok := botByKeyFold(project, botID); ok {
				snap.Bot = stored
			}
		}
	}
	return core.BotSystemPrompt(snap, core.BotPromptScene{RecentHistory: recentHistory}), snap.Cwd
}

func (r *BotRuntime) runtimeFor(projectID, botID string) (*core.BotRuntime, error) {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	if _, ok := r.localProject(projectID); !ok {
		return nil, core.ErrBotProjectMissing
	}
	key := botRuntimeKey(projectID, botID)
	r.mu.Lock()
	if rt := r.runtimes[key]; rt != nil {
		r.mu.Unlock()
		return rt, nil
	}
	r.mu.Unlock()
	root, err := core.BotRuntimeRootFor(projectID, botID)
	if err != nil {
		return nil, err
	}
	rt, err := core.OpenBotRuntime(core.BotRuntimeConfig{
		ProjectID:      projectID,
		BotID:          botID,
		Root:           root,
		ProactiveLevel: bot.ProactiveQuiet,
		Turn:           r.turn,
	})
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if existing := r.runtimes[key]; existing != nil {
		r.mu.Unlock()
		_ = rt.Close()
		return existing, nil
	}
	if r.stopped {
		r.mu.Unlock()
		_ = rt.Close()
		return nil, errors.New("hostcore: bot runtime stopped")
	}
	if r.runtimes == nil {
		r.runtimes = make(map[string]*core.BotRuntime)
	}
	r.runtimes[key] = rt
	r.mu.Unlock()
	return rt, nil
}

func (r *BotRuntime) CronTimers(projectID, botID string) (*bot.Timers, error) {
	rt, err := r.runtimeFor(projectID, botID)
	if err != nil {
		return nil, err
	}
	return rt.Engine().Timers(), nil
}

func (r *BotRuntime) UpsertTimer(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error {
	rt, err := r.runtimeFor(projectID, botID)
	if err != nil {
		return err
	}
	_, err = rt.Engine().Timers().Upsert(bot.Timer{
		ID:        timerID,
		ChatID:    chatID,
		EventType: eventType,
		FireAt:    at,
		Payload:   payload,
	})
	return err
}

func (r *BotRuntime) CancelTimer(projectID, botID, timerID string) error {
	rt, err := r.runtimeFor(projectID, botID)
	if err != nil {
		return err
	}
	_, err = rt.Engine().Timers().Cancel(timerID)
	return err
}

func (r *BotRuntime) turn(ctx context.Context, snap core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
	if r.cfg.Turn == nil {
		return core.BotTurnResult{SessionID: snap.BotChat.SessionID},
			errors.New("hostcore: bot turn is not configured")
	}
	return r.cfg.Turn(ctx, snap, text)
}

func (r *BotRuntime) trigger(projectID, botID string) {
	if !r.running() {
		return
	}
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	key := botRuntimeKey(projectID, botID)
	r.mu.Lock()
	if r.triggers == nil {
		r.triggers = make(map[string]*botRuntimeTrigger)
	}
	trigger := r.triggers[key]
	if trigger == nil {
		trigger = &botRuntimeTrigger{}
		r.triggers[key] = trigger
	}
	if trigger.quietTimer != nil {
		trigger.quietTimer.Stop()
		trigger.quietTimer = nil
	}
	trigger.quietUntil = time.Time{}
	if trigger.running {
		trigger.pending = true
		r.mu.Unlock()
		return
	}
	trigger.running = true
	r.wg.Add(1)
	r.mu.Unlock()
	go r.runBot(projectID, botID)
}

func (r *BotRuntime) triggerAfter(projectID, botID string, fireAt time.Time) {
	if !r.running() {
		return
	}
	delay := time.Until(fireAt)
	if delay <= 0 {
		r.trigger(projectID, botID)
		return
	}
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	key := botRuntimeKey(projectID, botID)
	r.mu.Lock()
	if r.triggers == nil {
		r.triggers = make(map[string]*botRuntimeTrigger)
	}
	trigger := r.triggers[key]
	if trigger == nil {
		trigger = &botRuntimeTrigger{}
		r.triggers[key] = trigger
	}
	if trigger.quietTimer != nil {
		trigger.quietTimer.Stop()
	}
	trigger.quietUntil = fireAt
	trigger.quietTimer = time.AfterFunc(delay, func() {
		r.trigger(projectID, botID)
	})
	r.mu.Unlock()
}

func (r *BotRuntime) userPresence(projectID, botID string, now time.Time) (core.UserPresence, time.Time) {
	botChat, ok := r.findBotChat(projectID, botID)
	if !ok || r.cfg.Docs == nil {
		return core.PresenceNormal, time.Time{}
	}
	items, err := r.cfg.Docs.LoadChatItems(botChat.ID)
	if err != nil {
		return core.PresenceNormal, time.Time{}
	}
	lastUserAt := core.LatestUserMessageTime(items)
	if lastUserAt.IsZero() {
		return core.PresenceNormal, time.Time{}
	}
	return core.ClassifyUserPresence(lastUserAt, now), lastUserAt
}

func (r *BotRuntime) runBot(projectID, botID string) {
	defer r.wg.Done()
	key := botRuntimeKey(projectID, botID)
	finish := func() {
		r.post(func() { r.finishTrigger(key, projectID, botID) })
	}
	if !r.running() {
		finish()
		return
	}
	rt, err := r.runtimeFor(projectID, botID)
	if err != nil {
		r.notice("Bot 运行时不可用："+err.Error(), true)
		finish()
		return
	}
	snap, err := r.snapshot(projectID, botID)
	if err != nil {
		r.notice("Bot 场景读取失败："+err.Error(), true)
		finish()
		return
	}
	if _, err := rt.Tick(r.ctx, snap); err != nil && !errors.Is(err, bot.ErrRunInProgress) {
		r.notice("Bot 运行失败："+err.Error(), true)
	}
	finish()
}

func (r *BotRuntime) finishTrigger(key, projectID, botID string) {
	r.mu.Lock()
	trigger := r.triggers[key]
	if trigger == nil {
		r.mu.Unlock()
		return
	}
	if trigger.pending && r.started && !r.stopped {
		trigger.pending = false
		r.wg.Add(1)
		r.mu.Unlock()
		go r.runBot(projectID, botID)
		return
	}
	trigger.pending = false
	trigger.running = false
	r.mu.Unlock()
}

func (r *BotRuntime) tickLoop(ctx context.Context) {
	ticker := time.NewTicker(botRuntimeTickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.tickDue(now)
		}
	}
}

func (r *BotRuntime) tickDue(now time.Time) {
	if r == nil || !r.running() {
		return
	}
	r.mu.Lock()
	type runtimeRef struct {
		projectID string
		botID     string
		rt        *core.BotRuntime
	}
	refs := make([]runtimeRef, 0, len(r.runtimes))
	for key, rt := range r.runtimes {
		if rt == nil {
			continue
		}
		parts := strings.Split(key, "\x1f")
		if len(parts) != 2 {
			continue
		}
		refs = append(refs, runtimeRef{projectID: parts[0], botID: parts[1], rt: rt})
	}
	r.mu.Unlock()
	for _, ref := range refs {
		engine := ref.rt.Engine()
		if engine == nil {
			continue
		}
		if len(engine.Due(now)) > 0 {
			r.trigger(ref.projectID, ref.botID)
			continue
		}
		if len(engine.Inbox().Pending(1)) > 0 && !r.isQuietDeferred(ref.projectID, ref.botID, now) {
			r.trigger(ref.projectID, ref.botID)
		}
	}
}

func (r *BotRuntime) isQuietDeferred(projectID, botID string, now time.Time) bool {
	key := botRuntimeKey(projectID, botID)
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.triggers[key]
	return tr != nil && !tr.quietUntil.IsZero() && now.Before(tr.quietUntil)
}

func (r *BotRuntime) snapshot(projectID, botID string) (core.BotRunSnapshot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	project, ok := r.localProject(projectID)
	if !ok {
		return core.BotRunSnapshot{}, core.ErrBotProjectMissing
	}
	botChat, ok := r.findBotChat(projectID, botID)
	if !ok {
		return core.BotRunSnapshot{}, core.ErrProjectBotMissing
	}
	record, err := r.botRecord(projectID, botID)
	if err != nil {
		return core.BotRunSnapshot{}, err
	}
	chats := make([]core.BoardChat, 0, len(r.cfg.Docs.ChatList()))
	for _, meta := range r.cfg.Docs.ChatList() {
		items, err := r.cfg.Docs.LoadChatItems(meta.ID)
		if err != nil {
			continue
		}
		chats = append(chats, boardChatFromHeadless(meta, items))
	}
	r.mu.Lock()
	runs := append([]core.Run(nil), r.runs...)
	r.mu.Unlock()
	boardRuns := make([]core.BoardRun, 0, len(runs))
	for _, run := range runs {
		boardRuns = append(boardRuns, core.BoardRun{
			ChatID: run.ChatID, State: run.State, Status: run.Status,
			StatusKind: run.StatusKind, Message: run.StatusMsg,
			CreatedMS: run.CreatedMS, FinishedMS: run.FinishedMS,
		})
	}
	modelName := strings.TrimSpace(botChat.Model)
	if modelName == "" {
		modelName = strings.TrimSpace(record.Model)
	}
	effort := strings.TrimSpace(botChat.Effort)
	if effort == "" {
		effort = strings.TrimSpace(record.Effort)
	}
	cwd := strings.TrimSpace(project.Path)
	if cwd == "" {
		cwd = r.cfg.Docs.Dir()
	}
	memoryCore, goals := r.memorySnapshot(projectID, botID)
	var peers []core.Bot
	for _, candidate := range core.ProjectBots(project) {
		if core.NormalizeChatRef(candidate.Key()) == core.NormalizeChatRef(record.Key()) {
			continue
		}
		peers = append(peers, candidate)
	}
	var work []core.Project
	for _, candidate := range core.BotProjects(r.cfg.Docs.ProjectList(), projectID, botID) {
		if local, ok := r.localProject(candidate.ID); ok {
			work = append(work, local)
		}
	}
	now := time.Now()
	var lastUserAt time.Time
	var presence core.UserPresence
	if botItems, err := r.cfg.Docs.LoadChatItems(botChat.ID); err == nil {
		lastUserAt = core.LatestUserMessageTime(botItems)
		if !lastUserAt.IsZero() {
			presence = core.ClassifyUserPresence(lastUserAt, now)
		}
	}
	return core.BotRunSnapshot{
		ProjectID:      projectID,
		ProjectName:    project.Name,
		Bot:            record,
		PeerBots:       peers,
		BotHome:        project.BotHome,
		WorkProjects:   work,
		BotChat:        botChat,
		Cwd:            cwd,
		Model:          modelName,
		Effort:         effort,
		PermissionMode: core.NormalizePermissionMode(botChat.Mode),
		Now:            now,
		LastUserAt:     lastUserAt,
		UserPresence:   presence,
		Board:          core.BuildBotBoard(r.cfg.Docs.ProjectList(), projectID, botID, chats, boardRuns),
		Chats:          chats,
		Goals:          goals,
		MemoryCore:     memoryCore,
	}, nil
}

func boardChatFromHeadless(meta core.Chat, items []core.ChatItem) core.BoardChat {
	out := core.BoardChat{
		ID:        meta.ID,
		Title:     meta.Title,
		Role:      core.ChatRoleOf(meta),
		ProjectID: strings.TrimSpace(meta.ProjectID),
		BotID:     core.NormalizeChatRef(meta.BotID),
		UpdatedMS: meta.Updated,
	}
	if out.UpdatedMS == 0 {
		out.UpdatedMS = meta.Created * 1000
	}
	for _, item := range items {
		if item.Kind == core.ChatUser {
			out.Turns++
			if strings.TrimSpace(item.ExecState) == "running" {
				out.Running = true
			}
		}
		if item.Kind == core.ChatPermission &&
			(item.PermissionState == "" || item.PermissionState == core.PermissionPending) {
			out.Waiting = true
			out.WaitKind = "permission"
		}
		if len(item.Questions) > 0 && !item.IsErr {
			out.Waiting = true
			out.WaitKind = "question"
		}
		if item.Kind == core.ChatNotice && item.IsErr {
			out.Error = item.Text
		}
	}
	return out
}

func (r *BotRuntime) memorySnapshot(projectID, botID string) (string, []memory.Goal) {
	var store *memory.Store
	if r.cfg.Memory != nil {
		if opened, err := r.cfg.Memory(); err == nil {
			store = opened
		}
	}
	if store == nil {
		root, err := core.BotMemoryRoot()
		if err != nil {
			return "", nil
		}
		opened, err := memory.Open(root)
		if err != nil {
			return "", nil
		}
		store = opened
	}
	coreText, err := store.Core(memory.ScopeProject, projectID, botID)
	if err != nil {
		coreText = ""
	}
	goals, err := store.ActiveGoals(projectID, botID)
	if err != nil {
		goals = nil
	}
	return coreText, goals
}
