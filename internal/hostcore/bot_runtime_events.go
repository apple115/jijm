package hostcore

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/core"
)

const botRuntimeChatState = "chat_state"

type botRuntimeOwner struct {
	ProjectID string
	BotID     string
}

type botRuntimeEventPayload struct {
	ProjectID   string `json:"project_id,omitempty"`
	BotID       string `json:"bot_id,omitempty"`
	ChatID      string `json:"chat_id,omitempty"`
	ChatTitle   string `json:"chat_title,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	State       string `json:"state,omitempty"`
	SourceBotID string `json:"source_bot_id,omitempty"`
	TriggeredBy string `json:"triggered_by,omitempty"`
	WaitKind    string `json:"wait_kind,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Address     string `json:"address,omitempty"`
	Terminal    string `json:"terminal,omitempty"`
	Text        string `json:"text,omitempty"`
}

func (r *BotRuntime) DocumentsChanged(docID string) {
	if r == nil || !r.running() {
		return
	}
	docID = strings.TrimSpace(docID)
	if docID == "" || docID == core.ChatsDoc || docID == "workspace" {
		r.recoverBots()
		return
	}
	if strings.HasPrefix(docID, "chat-") {
		r.chatChanged(strings.TrimPrefix(docID, "chat-"))
	}
}

func (r *BotRuntime) RunsChanged(before, after []core.Run) {
	if r == nil || !r.running() {
		return
	}
	r.mu.Lock()
	r.runs = append([]core.Run(nil), after...)
	r.mu.Unlock()
	previous := make(map[string]core.Run, len(before))
	for _, run := range before {
		previous[runKey(run)] = run
	}
	for _, run := range after {
		state := strings.TrimSpace(run.Status)
		switch state {
		case "blocked", "error", "done", "lost", "removed":
		default:
			continue
		}
		if old, ok := previous[runKey(run)]; ok &&
			strings.TrimSpace(old.Status) == state &&
			strings.TrimSpace(old.State) == strings.TrimSpace(run.State) &&
			strings.TrimSpace(old.StatusMsg) == strings.TrimSpace(run.StatusMsg) &&
			old.Turn == run.Turn {
			continue
		}
		chatID := strings.TrimSpace(run.ChatID)
		if chatID == "" {
			continue
		}
		meta, ok := r.cfg.Docs.ChatMeta(chatID)
		if !ok {
			continue
		}
		owners := r.chatOwners(meta)
		if len(owners) == 0 {
			continue
		}
		turnID := fmt.Sprintf("run#%d", run.Turn)
		if terminal := strings.TrimSpace(run.Terminal); terminal != "" {
			turnID = fmt.Sprintf("%s#%d", terminal, run.Turn)
		}
		text := fmt.Sprintf("worker %s is %s", run.Title(), state)
		if message := strings.TrimSpace(run.StatusMsg); message != "" {
			text += ": " + message
		}
		for _, owner := range owners {
			r.enqueueChatState(owner, meta, turnID, state, "", "", "", "", text,
				strings.TrimSpace(run.Terminal), strings.TrimSpace(run.Terminal))
		}
	}
}

func runKey(run core.Run) string {
	if id := strings.TrimSpace(run.ID); id != "" {
		return id
	}
	return strings.TrimSpace(run.Terminal) + "#" + strconv.FormatUint(run.Turn, 10)
}

func (r *BotRuntime) chatChanged(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return
	}
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok || core.ChatRoleOf(meta) == core.ChatRoleBot {
		return
	}
	if r.localChat(meta) {
		return
	}
	owners := r.chatOwners(meta)
	if len(owners) == 0 {
		return
	}
	items, err := r.cfg.Docs.LoadChatItems(chatID)
	if err != nil {
		return
	}
	state, turnID := chatTerminalState(meta, items)
	if state == "" {
		return
	}
	signature := turnID + "\x1f" + state
	r.mu.Lock()
	if r.observed == nil {
		r.observed = make(map[string]string)
	}
	if r.observed[chatID] == signature {
		r.mu.Unlock()
		return
	}
	r.observed[chatID] = signature
	r.mu.Unlock()
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = chatID
	}
	text := fmt.Sprintf("chat %s ended its turn (%s)", title, state)
	for _, owner := range owners {
		r.enqueueChatState(owner, meta, turnID, state, "", "", "", "", text, "", "")
	}
}

func (r *BotRuntime) ChatTurnEnded(meta core.Chat, turnID, state, sourceBotID, summary string) {
	if r == nil || r.cfg.Docs == nil {
		return
	}
	meta.ID = strings.TrimSpace(meta.ID)
	if meta.ID == "" || core.ChatRoleOf(meta) == core.ChatRoleBot {
		return
	}
	owners := r.chatOwners(meta)
	if len(owners) == 0 {
		return
	}
	state = strings.TrimSpace(state)
	if state == "" {
		state = "unknown"
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		turnID = fmt.Sprintf("chat#%d", meta.Updated)
	}
	source := core.NormalizeChatRef(sourceBotID)
	triggeredBy := "user"
	if source != "" {
		triggeredBy = "bot"
	}
	summary = core.BotCapRunes(strings.TrimSpace(summary), 240)
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = meta.ID
	}
	text := fmt.Sprintf("chat %s ended its turn (%s, triggered_by=%s)", title, state, triggeredBy)
	if summary != "" {
		text += ": " + summary
	}
	for _, owner := range owners {
		r.enqueueChatState(owner, meta, turnID, state, source, triggeredBy, "", summary, text, "", "")
	}
}

func (r *BotRuntime) ChatWaiting(meta core.Chat, waitID, waitKind, summary string) {
	if r == nil || r.cfg.Docs == nil {
		return
	}
	meta.ID = strings.TrimSpace(meta.ID)
	if meta.ID == "" || core.ChatRoleOf(meta) == core.ChatRoleBot {
		return
	}
	owners := r.chatOwners(meta)
	if len(owners) == 0 {
		return
	}
	waitKind = strings.TrimSpace(waitKind)
	if waitKind == "" {
		waitKind = "permission"
	}
	waitID = strings.TrimSpace(waitID)
	if waitID == "" {
		waitID = fmt.Sprintf("wait#%d", time.Now().UnixMilli())
	}
	summary = core.BotCapRunes(strings.TrimSpace(summary), 240)
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = meta.ID
	}
	text := fmt.Sprintf("chat %s is waiting for user (%s)", title, waitKind)
	if summary != "" {
		text += ": " + summary
	}
	for _, owner := range owners {
		r.enqueueChatState(owner, meta, waitID, "waiting", "", "", waitKind, summary, text, "", "")
	}
}

func (r *BotRuntime) localChat(meta core.Chat) bool {
	if _, ok := r.localProject(meta.ProjectID); !ok {
		return false
	}
	hostID := strings.TrimSpace(meta.HostID)
	return hostID == "" || hostID == strings.TrimSpace(r.cfg.Docs.DeviceID())
}

func botRuntimeChatChildOf(meta core.Chat, botID string) bool {
	if core.ChatRoleOf(meta) != core.ChatRoleWork {
		return false
	}
	owner := core.NormalizeChatRef(meta.BotID)
	return owner != "" && owner == core.NormalizeChatRef(botID) &&
		core.NormalizeChatRef(meta.ParentChat) != ""
}

func chatTerminalState(meta core.Chat, items []core.ChatItem) (string, string) {
	turns := 0
	turnID := ""
	busy := false
	failed := false
	failure := ""
	for _, item := range items {
		switch item.Kind {
		case core.ChatUser:
			turns++
			if id := strings.TrimSpace(item.DocID); id != "" {
				turnID = id
			} else if id := strings.TrimSpace(item.ID); id != "" {
				turnID = id
			}
			switch strings.TrimSpace(item.ExecState) {
			case "queued", "waiting_blob", "running":
				busy = true
			case "error", "interrupted":
				failed = true
				if text := strings.TrimSpace(item.ExecError); text != "" {
					failure = text
				}
			}
		}
	}
	if turnID == "" {
		turnID = fmt.Sprintf("chat#%d", turns)
	}
	if busy {
		return "", turnID
	}
	if len(items) == 0 {
		return "", turnID
	}
	last := items[len(items)-1]
	switch last.Kind {
	case core.ChatAssistant:
		if failed {
			text := fmt.Sprintf("chat %s reported an error", meta.ID)
			if failure != "" {
				text += ": " + failure
			}
			return "error", turnID
		}
		return "done", turnID
	case core.ChatNotice:
		if last.IsErr {
			return "error", turnID
		}
	}
	return "", turnID
}

func (r *BotRuntime) chatOwners(meta core.Chat) []botRuntimeOwner {
	if core.ChatRoleOf(meta) == core.ChatRoleBot {
		return nil
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	target, ok := r.localProject(projectID)
	if !ok || target.BotHome {
		return nil
	}
	assignedHome, assignedBot := core.ProjectOwner(target)
	var out []botRuntimeOwner
	seen := make(map[string]bool, 2)
	add := func(candidateProject, candidateBot string) {
		ownerProject, ownerBot, ok := r.resolveOwner(candidateProject, candidateBot)
		if !ok {
			return
		}
		if ownerProject != projectID || target.OwnerHomeID != "" {
			if assignedHome != ownerProject || assignedBot != ownerBot {
				return
			}
		}
		key := botRuntimeKey(ownerProject, ownerBot)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, botRuntimeOwner{ProjectID: ownerProject, BotID: ownerBot})
	}
	if core.ChatRoleOf(meta) == core.ChatRoleWork {
		add(projectID, meta.BotID)

		if project, ok := r.localProject(projectID); ok {
			home, key := core.ProjectOwner(project)
			if home != "" && home != projectID && key == core.NormalizeChatRef(meta.BotID) {
				add(home, key)
			}
		}
	}
	scan := func(root, fallbackProject, fallbackBot string) {
		watches, err := core.LoadBotWatches(root)
		if err != nil {
			return
		}
		for _, watch := range watches {
			if strings.TrimSpace(watch.ChatID) != strings.TrimSpace(meta.ID) {
				continue
			}
			watchProject := strings.TrimSpace(watch.ProjectID)
			if watchProject == "" {
				watchProject = fallbackProject
			}
			watchBot := core.NormalizeChatRef(watch.BotID)
			if watchBot == "" {
				watchBot = core.NormalizeChatRef(fallbackBot)
			}
			add(watchProject, watchBot)
		}
	}
	if projectID != "" {
		if root, err := core.BotRuntimeRoot(projectID); err == nil {
			scan(root, projectID, projectID)
		}
	}
	r.mu.Lock()
	runtimes := make(map[string]string, len(r.runtimes))
	for key, rt := range r.runtimes {
		if rt != nil {
			runtimes[key] = rt.Root()
		}
	}
	r.mu.Unlock()
	for key, root := range runtimes {
		parts := strings.Split(key, "\x1f")
		if len(parts) != 2 {
			continue
		}
		scan(root, parts[0], parts[1])
	}
	return out
}

func (r *BotRuntime) resolveOwner(projectID, botID string) (string, string, bool) {
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		return "", "", false
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		project, ok := r.localProject(projectID)
		if !ok {
			return "", "", false
		}
		if _, ok := botByKeyFold(project, botID); !ok {
			return "", "", false
		}
		return projectID, botID, true
	}
	for _, project := range r.cfg.Docs.ProjectList() {
		if !runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) {
			continue
		}
		if _, ok := botByKeyFold(project, botID); !ok {
			continue
		}
		if id := strings.TrimSpace(project.ID); id != "" {
			return id, botID, true
		}
	}
	return "", "", false
}

func (r *BotRuntime) enqueueChatState(owner botRuntimeOwner, meta core.Chat, turnID, state, sourceBotID, triggeredBy, waitKind, summary, text, address, terminal string) {
	sourceBotID = core.NormalizeChatRef(sourceBotID)
	if sourceBotID != "" && sourceBotID == core.NormalizeChatRef(owner.BotID) &&
		!botRuntimeChatChildOf(meta, owner.BotID) {
		return
	}
	payload, err := json.Marshal(botRuntimeEventPayload{
		ProjectID:   owner.ProjectID,
		BotID:       owner.BotID,
		ChatID:      meta.ID,
		ChatTitle:   strings.TrimSpace(meta.Title),
		TurnID:      turnID,
		State:       state,
		SourceBotID: sourceBotID,
		TriggeredBy: strings.TrimSpace(triggeredBy),
		WaitKind:    strings.TrimSpace(waitKind),
		Summary:     strings.TrimSpace(summary),
		Address:     strings.TrimSpace(address),
		Terminal:    strings.TrimSpace(terminal),
		Text:        strings.TrimSpace(text),
	})
	if err != nil {
		return
	}
	rt, err := r.runtimeFor(owner.ProjectID, owner.BotID)
	if err != nil {
		r.notice("Bot 运行时不可用："+err.Error(), true)
		return
	}
	event := bot.Event{
		Type:      botRuntimeChatState,
		ChatID:    meta.ID,
		TurnID:    turnID,
		State:     state,
		Payload:   payload,
		DedupeKey: bot.DedupeKey(meta.ID, turnID, state),
		At:        time.Now(),
	}
	_, appended, err := rt.Enqueue(event)
	if err != nil {
		r.notice("Bot 事件写入失败："+err.Error(), true)
		return
	}
	if appended {
		if isUrgentChatState(state) {
			r.trigger(owner.ProjectID, owner.BotID)
			return
		}
		now := time.Now()
		if presence, lastUserAt := r.userPresence(owner.ProjectID, owner.BotID, now); presence == core.PresenceActive {
			fireAt := lastUserAt.Add(core.BotQuietWakeDelay)
			if minFire := now.Add(5 * time.Second); fireAt.Before(minFire) {
				fireAt = minFire
			}
			r.triggerAfter(owner.ProjectID, owner.BotID, fireAt)
			return
		}
		r.trigger(owner.ProjectID, owner.BotID)
	}
}

func isUrgentChatState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "waiting", "blocked", "error", "failed", "lost", "removed":
		return true
	default:
		return false
	}
}
