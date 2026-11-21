package app

// This file is the bot chat's single execution path (docs/project-bot.md 3, 7).
// A role=bot chat has exactly one owner: the ordinary chat sidecar started by
// startChatOrchestrator, under the bot prompt. A user message is a normal turn
// on that sidecar. A bot event run borrows the same sidecar and sends its inbox
// batch as claude.BotEventsTurn.
//
// The event turn lives in its own slot (chatState.botEvent) instead of the
// typed turn queue, because its completion is reported to the engine: it is
// written only when the chat is idle and its turn_end is the next turn_end, so
// a user turn and an event run never overlap and the run's reply is
// unambiguous. The session id stays the chat's own: the runtime never starts a
// second sidecar for a bot chat.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/claude"
)

// BotTurnResult is one turn on the bot chat's sidecar: the assistant text the
// bot run reports and the SDK session the chat is using after the turn.
type BotTurnResult struct {
	Reply     string
	SessionID string
}

// botEventTurn is one queued engine event batch. It is created off the UI
// thread and then owned by the UI thread; the runtime waits on done.
type botEventTurn struct {
	text  string
	reply strings.Builder
	// sent marks the turn as written to the sidecar. Only a sent turn may
	// capture assistant text or be completed by turn_end; a turn that is
	// still queued can be abandoned without touching the sidecar.
	sent bool
	done chan botEventTurnOutcome
}

// botEventTurnOutcome is the one answer a botEventTurn reports.
type botEventTurnOutcome struct {
	SessionID string
	Reply     string
	Err       error
}

func newBotEventTurn(text string) *botEventTurn {
	return &botEventTurn{text: text, done: make(chan botEventTurnOutcome, 1)}
}

// finish answers the waiting run once. A run that was cancelled before the
// turn ended leaves the result in the buffer, so a late turn_end never blocks.
func (t *botEventTurn) finish(out botEventTurnOutcome) {
	if t == nil {
		return
	}
	select {
	case t.done <- out:
	default:
	}
}

// botChatPromptBase composes the bot chat's sidecar prompt and working
// directory. The prompt is the bot system prompt (instructions, project scene
// and the capped memory core) rather than the supervisor prompt: a bot chat
// delegates through jijm_bot tools and never runs workers itself. The snapshot
// is captured on the UI thread, like every other bot read; if the project row
// is not loaded yet the prompt still names the bot and skips the scene instead
// of falling back to the supervisor prompt.
func (a *App) botChatPromptBase(c *chatState) (string, string, *Project) {
	now := time.Now()
	projectID := ""
	botID := ""
	if c != nil {
		projectID = strings.TrimSpace(c.meta.ProjectID)
		botID = normalizeChatRef(c.meta.BotID)
	}
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	var project *Project
	if p, ok := a.projectByID(projectID); ok {
		project = &p
	}
	recentHistory := botRecentConversationText(c)
	if snap, err := a.botRunSnapshot(projectID, botID, now); err == nil {
		parts := botPromptPartsFor(snap, bot.RunRequest{})
		parts.RecentHistory = recentHistory
		return botSystemPrompt(snap, parts), snap.Cwd, project
	}
	record := DefaultBot(projectID, now)
	if project != nil {
		if stored, ok := botByKeyFold(*project, botID); ok {
			record = stored
		}
	}
	snap := BotRunSnapshot{
		ProjectID: projectID,
		Bot:       record,
		Cwd:       chatSidecarCwd(a.cwd, project, a.localDeviceID()),
		Now:       now,
	}
	if project != nil {
		snap.ProjectName = project.Name
	}
	return botSystemPrompt(snap, botPromptParts{RecentHistory: recentHistory}), snap.Cwd, project
}

// botRecentConversationText renders the tail of a bot chat's own local
// messages so a fresh --no-session-persistence bot process rebuilds recent
// context after a restart.
func botRecentConversationText(c *chatState) string {
	if c == nil || len(c.items) == 0 {
		return ""
	}
	const maxItems = 20
	const maxRunes = 800
	var lines []string
	for i := len(c.items) - 1; i >= 0 && len(lines) < maxItems; i-- {
		item := c.items[i]
		text := strings.TrimSpace(item.Text)
		if text == "" {
			continue
		}
		var role string
		switch item.Kind {
		case ChatUser:
			role = "User"
		case ChatAssistant:
			role = "Assistant"
		default:
			continue
		}
		runes := []rune(text)
		if len(runes) > maxRunes {
			text = string(runes[:maxRunes]) + "…"
		}
		lines = append(lines, role+": "+text)
	}
	if len(lines) == 0 {
		return ""
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n\n")
}

// botTurnText is the model-facing text of one turn typed into a bot chat. The
// exact local time travels with the turn so the system prompt scene can stay a
// stable, cacheable prefix and the bot can still answer "现在几点" and judge
// which day "today" means. A work chat is unchanged.
func botTurnText(role, text string, now time.Time) string {
	if normalizeChatRole(role) != ChatRoleBot {
		return text
	}
	return "Current time: " + now.Format(time.RFC3339) + "\n\n" + text
}

// botChatRuntimePrefs is the Bot record's model and effort. A bot chat with no
// per-chat choice inherits them, so the unified sidecar runs the model the bot
// was configured with instead of the global default.
func (a *App) botChatRuntimePrefs(c *chatState) (model, effort string) {
	if c == nil {
		return "", ""
	}
	project, ok := a.projectByID(strings.TrimSpace(c.meta.ProjectID))
	if !ok {
		return "", ""
	}
	botID := normalizeChatRef(c.meta.BotID)
	if botID == "" {
		botID = normalizeChatRef(project.ID)
	}
	record, ok := botByKeyFold(project, botID)
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(record.Model), strings.TrimSpace(record.Effort)
}

// botChatEventTurn delivers one bot run's event batch as a turn on the bot
// chat's own sidecar. It is the BotRuntime's Turn hook: the run never starts a
// sidecar of its own. The returned reply is the assistant text of this turn,
// which the chat projection already shows, so the run does not enqueue it in
// the outbox a second time.
func (a *App) botChatEventTurn(ctx context.Context, snap BotRunSnapshot, text string) (BotTurnResult, error) {
	chatID := strings.TrimSpace(snap.BotChat.ID)
	if chatID == "" {
		return BotTurnResult{}, errors.New("app: bot run has no bot chat")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turn := newBotEventTurn(text)
	a.submit(func() { a.queueBotEventTurn(chatID, turn) })
	select {
	case out := <-turn.done:
		return BotTurnResult{Reply: out.Reply, SessionID: out.SessionID}, out.Err
	case <-ctx.Done():
		cause := ctx.Err()
		a.submit(func() { a.abandonBotEventTurn(chatID, turn, cause) })
		return BotTurnResult{SessionID: strings.TrimSpace(snap.BotChat.SessionID)}, cause
	}
}

// queueBotEventTurn installs one event turn on its chat and tries to write it.
// A bot chat carries at most one event turn: the engine is single-flight and
// the runtime returns before the second batch is claimed, so an occupied slot
// is a stale run after a timeout and is refused instead of replacing a live
// waiter.
func (a *App) queueBotEventTurn(chatID string, turn *botEventTurn) {
	if a.stopping {
		turn.finish(botEventTurnOutcome{Err: errors.New("app: shutting down")})
		return
	}
	c := a.chatByID(chatID)
	if c == nil {
		turn.finish(botEventTurnOutcome{Err: fmt.Errorf("app: bot chat %q is not loaded", chatID)})
		return
	}
	if ChatRoleOf(c.meta) != ChatRoleBot {
		turn.finish(botEventTurnOutcome{Err: fmt.Errorf("app: chat %q is not a bot chat", chatID)})
		return
	}
	if c.botEvent != nil {
		turn.finish(botEventTurnOutcome{Err: errors.New("app: a bot turn is already queued or running on this chat")})
		return
	}
	c.botEvent = turn
	a.flushBotEventTurn(c)
}

// abandonBotEventTurn drops a queued turn whose run was cancelled. An already
// written turn belongs to the sidecar; its turn_end finishes it, and the next
// run waits for the chat to be idle instead of overlapping.
func (a *App) abandonBotEventTurn(chatID string, turn *botEventTurn, cause error) {
	c := a.chatByID(chatID)
	if c == nil || c.botEvent != turn {
		return
	}
	if !turn.sent {
		c.botEvent = nil
		turn.finish(botEventTurnOutcome{SessionID: c.meta.SessionID, Err: cause})
		return
	}
	if !errors.Is(cause, context.DeadlineExceeded) {
		// A written turn owns its turn_end; only the run timeout replaces
		// the sidecar it may be stuck on.
		return
	}
	// botRunTimeout expired while the sidecar held the turn. The batch is
	// already in the inbox, so the run fails and stays retryable; replacing
	// the sidecar stops every retry from hitting the same wedged turn.
	// forceRestartChatOrchestrator fails the event turn, which clears
	// c.botEvent so the next batch can be queued.
	a.forceRestartChatOrchestrator(c)
	a.failBotEventTurnFor(c, "Bot 回合超时，事件将重试")
}

// flushBotEventTurn writes the queued event turn when the chat is idle. Idle
// means no typed turn, no flush, no document turn and no sidecar start in
// flight, so the event turn is the only turn the sidecar holds and its turn_end
// is unambiguous. Every path that can make a chat idle again calls this.
func (a *App) flushBotEventTurn(c *chatState) {
	if c == nil || a.stopping {
		return
	}
	turn := c.botEvent
	if turn == nil || turn.sent || ChatRoleOf(c.meta) != ChatRoleBot {
		return
	}
	if c.orch == nil {
		if a.runCtx == nil {
			return
		}
		// Starting the sidecar goes through the ordinary chat start, so the
		// bot chat gets the bot prompt and the bot MCP flag exactly once.
		a.startChatOrchestrator(c)
		return
	}
	if c.sending || c.flushing || c.orchStarting || c.orchWorking ||
		a.chatTurnInFlight(c) || len(c.pending) > 0 {
		return
	}
	turn.sent = true
	c.sending = true
	c.sendingGen = c.generation
	c.orchWorking = true
	session := c.orch
	gen := c.generation
	// A model or effort change is a control command the sidecar orders before
	// the turn; wait for its acknowledgement like every other send path.
	modelWrite, effortWrite := c.modelWriteDone, c.effortWriteDone
	a.mirrorActive(c)
	go func() {
		if modelWrite != nil {
			<-modelWrite
		}
		if effortWrite != nil {
			<-effortWrite
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		if err := session.Turn(ctx, turn.text); err != nil {
			a.submit(func() { a.failBotEventTurn(c, turn, gen, session, err) })
		}
	}()
}

// failBotEventTurn reports a turn the sidecar never accepted. The run fails and
// keeps its inbox batch; a rejected stdin also means the sidecar is unusable,
// so it is replaced the way a failed typed send replaces it.
func (a *App) failBotEventTurn(c *chatState, turn *botEventTurn, gen int, session claudeSession, err error) {
	if c == nil || turn == nil || c.botEvent != turn {
		return
	}
	c.botEvent = nil
	if c.sendingGen == gen {
		c.sending = false
		c.sendingGen = 0
	}
	c.orchWorking = false
	turn.finish(botEventTurnOutcome{SessionID: c.meta.SessionID, Err: err})
	a.appendOrchErrorFor(c, "发送失败（消息未送达，可重发）："+err.Error())
	a.notify("Bot 发送失败："+err.Error(), true)
	if c.orch == session && c.generation == gen {
		c.generation++
		c.orch = nil
		c.orchActing = false
		c.orchQueued = 0
		go func() { _ = session.Close() }()
	}
	a.mirrorActive(c)
	a.startChatOrchestrator(c)
	a.pumpChatExec(c.meta.ID)
}

// finishBotEventTurn settles the event turn when its turn_end arrives. Only a
// sent turn owns that frame: a turn still queued behind a typed turn is left
// for flushBotEventTurn.
func (a *App) finishBotEventTurn(c *chatState, m claude.Message) {
	if c == nil {
		return
	}
	turn := c.botEvent
	if turn == nil || !turn.sent {
		return
	}
	c.botEvent = nil
	if c.sending && c.sendingGen == c.generation {
		c.sending = false
		c.sendingGen = 0
	}
	c.orchWorking = false
	out := botEventTurnOutcome{
		SessionID: c.meta.SessionID,
		Reply:     strings.TrimSpace(turn.reply.String()),
	}
	if m.IsError {
		out.Err = errors.New("app: bot turn failed: " + sdkErrorText(m.Subtype, "", m.Errors))
	}
	turn.finish(out)
}

// captureBotEventReply appends one assistant text block to the active event
// turn's reply. It runs on the UI thread before turn_end, so the run reports
// exactly the text of its own turn.
func (a *App) captureBotEventReply(c *chatState, raw json.RawMessage) {
	if c == nil {
		return
	}
	turn := c.botEvent
	if turn == nil || !turn.sent {
		return
	}
	appendBotAssistantText(&turn.reply, raw)
}

// appendBotAssistantText adds one SDK assistant text block to a run reply. The
// chat transcript stays the source of record; this only feeds the run summary.
func appendBotAssistantText(reply *strings.Builder, raw json.RawMessage) {
	if reply == nil || len(raw) == 0 {
		return
	}
	var msg sdkMessage
	if err := json.Unmarshal(raw, &msg); err != nil || msg.Type != "assistant" || msg.Message == nil ||
		msg.subagent() {
		return
	}
	for _, block := range decodeBlocks(msg.Message.Content) {
		if block.Type != "text" {
			continue
		}
		text := strings.TrimSpace(block.Text)
		if text == "" {
			continue
		}
		if reply.Len() > 0 {
			reply.WriteString("\n\n")
		}
		reply.WriteString(text)
	}
}

// failBotEventTurnFor reports a queued or active event turn whose sidecar could
// not start, closed, or was replaced. The engine keeps the batch retryable; the
// cause is the chat's own error text.
func (a *App) failBotEventTurnFor(c *chatState, cause string) {
	if c == nil {
		return
	}
	turn := c.botEvent
	if turn == nil {
		return
	}
	c.botEvent = nil
	if strings.TrimSpace(cause) == "" {
		cause = "Claude 编排器已退出"
	}
	turn.finish(botEventTurnOutcome{SessionID: c.meta.SessionID, Err: errors.New(cause)})
}
