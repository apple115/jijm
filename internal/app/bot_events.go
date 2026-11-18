package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/hc"
)

// This file is the app's event-source layer for the project bot
// (docs/project-bot.md 3, 6, 7). Every source funnels through one rule: if the
// chat belongs to a bot (a work chat the bot opened, or a chat registered with
// chat_watch), the change becomes a durable inbox event instead of a turn
// injected into the chat. The engine owns dedupe (`chat_id + turn_id + state`),
// consecutive-event grouping, the serial run and the cursor; this layer only
// decides that a change is news, attributes its source, and asks for one tick.
//
// Non-bot chats are untouched: park_wake still injects its [event] turn exactly
// as before.

const (
	// botEventChatState is the event type for every chat and worker state
	// change. The state itself travels in Event.State.
	botEventChatState = "chat_state"

	botEventStateDone    = "done"
	botEventStateError   = "error"
	botEventStateBlocked = "blocked"
	botEventStateLost    = "lost"
	botEventStateRemoved = "removed"
)

// botChatStateDetail is the human-readable part of a state event. The prompt
// renders the payload, so it carries what the bot would otherwise have to read
// the chat or the terminal again to learn.
type botChatStateDetail struct {
	Text     string
	Address  string
	Terminal string
}

// botChatStatePayload is the JSON payload of one chat_state event.
type botChatStatePayload struct {
	ProjectID string `json:"project_id,omitempty"`
	// BotID names the bot this event belongs to. SourceBotID names the bot
	// whose turn produced it, when one did; keeping both lets a prompt (and a
	// log) say whose chat changed and who caused it.
	BotID       string `json:"bot_id,omitempty"`
	ChatID      string `json:"chat_id,omitempty"`
	ChatTitle   string `json:"chat_title,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	State       string `json:"state,omitempty"`
	SourceBotID string `json:"source_bot_id,omitempty"`
	Address     string `json:"address,omitempty"`
	Terminal    string `json:"terminal,omitempty"`
	Text        string `json:"text,omitempty"`
}

// botTriggerState is one bot's coalescing slot. A tick in flight keeps at
// most one pending request: events that arrive during a run must cause one
// more run, never a queue of runs.
type botTriggerState struct {
	running   bool
	pending   bool
	projectID string
	ctx       context.Context
}

// TickBot asks for one bot run. It is the only entry point event sources call.
// Repeated calls while a run is in flight collapse into one follow-up tick, so
// a batch of events produces one run per batch rather than one per event.
// Callers must be on the UI thread: the snapshot for the run is captured
// there. Two bots of one project have separate slots, so one busy bot never
// delays the other.
func (a *App) TickBot(ctx context.Context, projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = projectID
	}
	if projectID == "" || botID == "" || a.stopping {
		return
	}
	if ctx == nil {
		ctx = a.botEventContext()
	}
	store := &a.bots
	store.mu.Lock()
	if store.triggers == nil {
		store.triggers = make(map[string]*botTriggerState)
	}
	trigger := store.triggers[botID]
	if trigger == nil {
		trigger = &botTriggerState{}
		store.triggers[botID] = trigger
	}
	trigger.projectID = projectID
	if trigger.running {
		trigger.pending = true
		trigger.ctx = ctx
		store.mu.Unlock()
		return
	}
	trigger.running = true
	trigger.ctx = ctx
	store.mu.Unlock()
	a.runBotTick(ctx, projectID, botID)
}

// TickProjectBot is the primary bot's tick: the compatibility entry point for
// callers that predate per-bot routing.
func (a *App) TickProjectBot(ctx context.Context, projectID string) {
	a.TickBot(ctx, projectID, projectID)
}

// finishBotTrigger releases one bot's trigger slot and starts the one pending
// tick, if an event arrived while the previous run was busy.
func (a *App) finishBotTrigger(botID string) {
	botID = normalizeChatRef(botID)
	store := &a.bots
	store.mu.Lock()
	trigger := store.triggers[botID]
	if trigger == nil {
		store.mu.Unlock()
		return
	}
	if trigger.pending && !a.stopping {
		trigger.pending = false
		ctx := trigger.ctx
		if ctx == nil {
			ctx = a.botEventContext()
		}
		projectID := trigger.projectID
		store.mu.Unlock()
		a.runBotTick(ctx, projectID, botID)
		return
	}
	trigger.pending = false
	trigger.running = false
	store.mu.Unlock()
}

// markBotTurnSource records that the bot started the chat's live turn. The
// next turn_end consumes it; an event whose source bot equals the owner is not
// allowed to wake that bot, except for a chat the bot created itself, whose
// turn is the delegated work (docs/project-bot.md 6, 回流规则).
func (a *App) markBotTurnSource(chatID, botID string) {
	chatID = strings.TrimSpace(chatID)
	botID = normalizeChatRef(botID)
	if chatID == "" || botID == "" {
		return
	}
	store := &a.bots
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.turnSource == nil {
		store.turnSource = make(map[string]string)
	}
	store.turnSource[chatID] = botID
}

// peekBotTurnSource reports the bot that started the live turn without
// consuming the marker. Sources that may be followed by a turn_end use it.
func (a *App) peekBotTurnSource(chatID string) string {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return ""
	}
	store := &a.bots
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.turnSource[chatID]
}

// takeBotTurnSource consumes the marker. A turn_end is the end of the turn the
// bot may have started, so later sources cannot inherit that attribution.
func (a *App) takeBotTurnSource(chatID string) string {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return ""
	}
	store := &a.bots
	store.mu.Lock()
	defer store.mu.Unlock()
	source := store.turnSource[chatID]
	delete(store.turnSource, chatID)
	return source
}

// botEventContext is the run context event sources pass to a tick.
func (a *App) botEventContext() context.Context {
	if a.runCtx != nil {
		return a.runCtx
	}
	return context.Background()
}

// botEventOwner is one live bot a chat's state change belongs to.
type botEventOwner struct {
	ProjectID string
	BotID     string
}

// resolveBotOwner resolves a project and bot id to a live bot record. It is
// the rule that turns Chat.BotID and a watch entry's BotID into a routing
// target: no record, no owner. A deleted bot keeps its old chats and watch
// entries, but they wake nothing.
//
// An empty project scans the loaded projects for the bot id, because a watch
// or a work chat may name only its bot. The old projectID=botID fallback is
// deliberately gone: a bot id is an identity, not a shorthand for a project.
func (a *App) resolveBotOwner(projectID, botID string) (string, string, bool) {
	botID = normalizeChatRef(botID)
	if botID == "" {
		return "", "", false
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		project, ok := a.projectByID(projectID)
		if !ok {
			return "", "", false
		}
		if _, ok := botByKeyFold(project, botID); !ok {
			return "", "", false
		}
		return projectID, botID, true
	}
	for _, project := range a.projects {
		if _, ok := botByKeyFold(project, botID); !ok {
			continue
		}
		if id := strings.TrimSpace(project.ID); id != "" {
			return id, botID, true
		}
	}
	return "", "", false
}

// botChatStateOwners resolves every live bot a chat's state change belongs to.
// A work chat is owned through Chat.BotID; a chat registered by chat_watch is
// owned by each bot whose entry names it. A bot chat itself has no owner:
// state changes on the bot's own conversation must not wake it.
//
// The registry lives once at the project root, but an entry carries its bot,
// so one bot's watch never makes another bot claim the event. Two bots may
// watch the same chat: each gets the completion in its own inbox.
func (a *App) botChatStateOwners(c *chatState) []botEventOwner {
	if c == nil || a.stopping {
		return nil
	}
	projectID := strings.TrimSpace(c.meta.ProjectID)
	if ChatRoleOf(c.meta) == ChatRoleBot {
		return nil
	}
	var out []botEventOwner
	seen := make(map[string]bool, 2)
	add := func(candidateProject, candidateBot string) {
		ownerProject, ownerBot, ok := a.resolveBotOwner(candidateProject, candidateBot)
		if !ok {
			return
		}
		key := ownerProject + "\x1f" + ownerBot
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, botEventOwner{ProjectID: ownerProject, BotID: ownerBot})
	}
	if role := ChatRoleOf(c.meta); role == ChatRoleWork {
		if botID := normalizeChatRef(c.meta.BotID); botID != "" {
			add(projectID, botID)
		}
	}
	// A watch registration is the explicit opt-in and also names the project
	// the event belongs to, so a chat with a stale or empty project field is
	// still routed through the registry it was registered in.
	if projectID != "" {
		if root, err := BotRuntimeRoot(projectID); err == nil {
			if watches, err := loadBotWatches(root); err == nil {
				for _, watch := range watches {
					if watch.ChatID != c.meta.ID {
						continue
					}
					owner := normalizeChatRef(watch.BotID)
					if owner == "" {
						owner = normalizeChatRef(watch.ProjectID)
					}
					if owner == "" {
						owner = normalizeChatRef(projectID)
					}
					add(projectID, owner)
				}
			}
		}
	}
	return out
}

// botChatStateOwner returns the first live owner of a chat. It is the
// compatibility shape for a caller that only needs one; enqueue uses the full
// list so two watchers both receive the event.
func (a *App) botChatStateOwner(c *chatState) (projectID, botID string, ok bool) {
	owners := a.botChatStateOwners(c)
	if len(owners) == 0 {
		return "", "", false
	}
	return owners[0].ProjectID, owners[0].BotID, true
}

// botChatChildOf reports a work chat this bot created through chat_new: it
// carries the owner as BotID and the bot chat as ParentChat. Its brief turn is
// started by the bot, but the turn is the work itself, so its end (done or
// error) is the delegation's return event, not an echo. Ownership through
// Chat.BotID also means such a chat needs no watch slot.
func botChatChildOf(c *chatState, botID string) bool {
	if c == nil || ChatRoleOf(c.meta) != ChatRoleWork {
		return false
	}
	owner := normalizeChatRef(c.meta.BotID)
	return owner != "" && owner == normalizeChatRef(botID) &&
		normalizeChatRef(c.meta.ParentChat) != ""
}

// botChatStateEnqueue appends one deduped state event to each owning bot's
// inbox and asks for one tick per bot when the event was new. A source bot
// equal to an owner is dropped for that owner on a chat it did not create: its
// own message there is an echo. A child chat it created is different: the turn
// the bot started carries the delegated work, so its completion must reach the
// bot. Two bots watching one chat each get their own copy, and one bot's own
// turn suppresses only that bot.
func (a *App) botChatStateEnqueue(c *chatState, turnID, state, sourceBotID string, detail botChatStateDetail) (bool, error) {
	owners := a.botChatStateOwners(c)
	if len(owners) == 0 {
		return false, nil
	}
	sourceBotID = normalizeChatRef(sourceBotID)
	state = strings.TrimSpace(state)
	if state == "" {
		state = "unknown"
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		turnID = strconv.Itoa(c.seq)
	}
	appendedAny := false
	var firstErr error
	for _, owner := range owners {
		if sourceBotID != "" && sourceBotID == owner.BotID && !botChatChildOf(c, owner.BotID) {
			continue
		}
		payload, err := json.Marshal(botChatStatePayload{
			ProjectID:   owner.ProjectID,
			BotID:       owner.BotID,
			ChatID:      c.meta.ID,
			ChatTitle:   strings.TrimSpace(c.meta.Title),
			TurnID:      turnID,
			State:       state,
			SourceBotID: sourceBotID,
			Address:     strings.TrimSpace(detail.Address),
			Terminal:    strings.TrimSpace(detail.Terminal),
			Text:        strings.TrimSpace(detail.Text),
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		event := bot.Event{
			Type:      botEventChatState,
			ChatID:    c.meta.ID,
			TurnID:    turnID,
			State:     state,
			Payload:   payload,
			DedupeKey: bot.DedupeKey(c.meta.ID, turnID, state),
		}
		rt, err := a.botRuntimeFor(owner.ProjectID, owner.BotID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		_, appended, err := rt.Enqueue(event)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if appended {
			appendedAny = true
			a.TickBot(a.botEventContext(), owner.ProjectID, owner.BotID)
		}
	}
	return appendedAny, firstErr
}

// botChatTurnID names one completed chat turn. The SDK result uuid is stable
// across the result and turn_end frames, so a repeated turn_end dedupes. A
// turn without a result falls back to the sidecar generation and the row
// count, which still changes between two different turns.
func (a *App) botChatTurnID(c *chatState) string {
	if c == nil {
		return ""
	}
	if turn, ok := a.notifications.turns[c.meta.ID]; ok {
		if id := strings.TrimSpace(turn.resultID); id != "" {
			return id
		}
	}
	return fmt.Sprintf("g%d#%d", c.generation, c.seq)
}

// botChatTurnEnd is the chat-side state source. It reports the turn's terminal
// state and consumes the source marker, so a bot-initiated turn in a chat the
// bot did not create does not wake that same bot. A child chat the bot created
// is the exception: its turn end is the completion the bot is waiting for.
func (a *App) botChatTurnEnd(c *chatState, failed bool) {
	if c == nil {
		return
	}
	source := a.takeBotTurnSource(c.meta.ID)
	state := botEventStateDone
	if failed {
		state = botEventStateError
	}
	title := strings.TrimSpace(c.meta.Title)
	if title == "" {
		title = c.meta.ID
	}
	a.botChatStateEnqueue(c, a.botChatTurnID(c), state, source, botChatStateDetail{
		Text: fmt.Sprintf("chat %s ended its turn (%s)", title, state),
	})
}

// botChatTurnError reports a sidecar error frame that may not be followed by a
// turn_end. It peeks at the source marker instead of consuming it: the
// turn_end that may still follow carries the same attribution.
func (a *App) botChatTurnError(c *chatState, errText string) {
	if c == nil {
		return
	}
	source := a.peekBotTurnSource(c.meta.ID)
	title := strings.TrimSpace(c.meta.Title)
	if title == "" {
		title = c.meta.ID
	}
	text := fmt.Sprintf("chat %s reported an error", title)
	if msg := strings.TrimSpace(errText); msg != "" {
		text += ": " + msg
	}
	a.botChatStateEnqueue(c, a.botChatTurnID(c), botEventStateError, source,
		botChatStateDetail{Text: text})
}

// botNotifyRunState is the worker-side state source. The watch notification
// pass calls it for every run whose status can be news; statuses the bot does
// not need (working, idle, heartbeat) are ignored here.
func (a *App) botNotifyRunState(r Run) {
	state := strings.TrimSpace(r.Status)
	switch state {
	case botEventStateBlocked, botEventStateError, botEventStateDone,
		botEventStateLost, botEventStateRemoved:
	default:
		return
	}
	chatID := strings.TrimSpace(r.ChatID)
	if chatID == "" {
		return
	}
	c := a.chatByID(chatID)
	if c == nil {
		return
	}
	turnID := fmt.Sprintf("run#%d", r.Turn)
	if id := strings.TrimSpace(r.Terminal); id != "" {
		turnID = fmt.Sprintf("%s#%d", id, r.Turn)
	}
	text := fmt.Sprintf("worker %s is %s", r.Title(), state)
	if msg := strings.TrimSpace(r.StatusMsg); msg != "" {
		text += ": " + msg
	}
	a.botChatStateEnqueue(c, turnID, state, a.peekBotTurnSource(chatID), botChatStateDetail{
		Text:     text,
		Address:  strings.TrimSpace(r.Terminal),
		Terminal: strings.TrimSpace(r.Terminal),
	})
}

// routeParkWakeToBot turns one park_wake event for a bot-owned or watched chat
// into an inbox event and reports true, so the caller stops before injecting a
// turn. It reports false for every chat park_wake handled before this rule and
// leaves that path unchanged. Self-wake suppression is per bot: a chat two
// bots watch still delivers the turn to the other one.
func (a *App) routeParkWakeToBot(c *chatState, t hc.Terminal, turn uint64, turnState, eventType string) bool {
	if c == nil {
		return false
	}
	if len(a.botChatStateOwners(c)) == 0 {
		return false
	}
	state := strings.TrimSpace(eventType)
	turnIDTurn := turn
	if eventType != "turn" {
		// finished/lost name the terminal's current turn, which is the
		// same value the existing park_wake key uses.
		turnIDTurn = t.Turn
	}
	text := parkEventText(t, eventType)
	source := ""
	if eventType == "turn" {
		if state = strings.TrimSpace(turnState); state == "" {
			state = "turn"
		}
		text = parkTurnText(t, turn, turnState)
		// The turn may be the one the bot just sent; peek so the later
		// turn_end still carries the same attribution.
		source = a.peekBotTurnSource(c.meta.ID)
	}
	turnID := fmt.Sprintf("%s#%d", strings.TrimSpace(t.Address), turnIDTurn)
	a.botChatStateEnqueue(c, turnID, state, source, botChatStateDetail{
		Text:     text,
		Address:  strings.TrimSpace(t.Address),
		Terminal: strings.TrimSpace(t.Address),
	})
	return true
}

// botDueBots returns the bots whose inbox still has work or whose follow-up
// timer is due. It reads only cached runtimes, so it is safe from the
// reconcile goroutine and never opens a runtime or touches UI state.
func (a *App) botDueBots(now time.Time) []botRuntimeRef {
	store := &a.bots
	store.mu.Lock()
	runtimes := make([]*BotRuntime, 0, len(store.byBot))
	for _, rt := range store.byBot {
		if rt == nil {
			continue
		}
		runtimes = append(runtimes, rt)
	}
	store.mu.Unlock()
	out := make([]botRuntimeRef, 0, len(runtimes))
	for _, rt := range runtimes {
		engine := rt.Engine()
		if engine == nil {
			continue
		}
		if len(engine.Due(now)) > 0 || len(engine.Inbox().Pending(1)) > 0 {
			out = append(out, botRuntimeRef{ProjectID: rt.ProjectID(), BotID: rt.BotID()})
		}
	}
	return out
}

// botWorkDue reports whether any cached bot runtime has an event or a due
// follow-up. reconcileTick uses it to avoid queueing an idle UI callback.
func (a *App) botWorkDue(now time.Time) bool {
	return len(a.botDueBots(now)) > 0
}

// tickDueProjectBots is the low-frequency timer hook. reconcileLoop already
// runs every 30 seconds; this reuses it rather than adding a bot ticker or a
// polling goroutine. It triggers a project whose inbox still has work (crash
// recovery, an event enqueued while no runtime was open) or whose follow-up
// timer is due.
func (a *App) tickDueProjectBots(ctx context.Context) {
	if a.stopping {
		return
	}
	for _, ref := range a.botDueBots(time.Now()) {
		a.TickBot(ctx, ref.ProjectID, ref.BotID)
	}
}
