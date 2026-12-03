package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jijm/internal/bark"
	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/layerfs"
	"jijm/internal/model"
	"jijm/internal/platform"
	"jijm/internal/sshlogs"
)

const (
	chatActionNewSession = "new-session"
	chatActionOpenLog    = "open-log"
)

const turnTimeout = 10 * time.Second

// engineSession is the part of claude.Session the shell uses. The
// interface exists so the chat mapping can be tested without a Node
// process or an API call.
type engineSession interface {
	Turn(ctx context.Context, text string, images ...claude.Image) error
	Interrupt(ctx context.Context) error
	SetModel(model string, requestID int) error
	Close() error
	Events() <-chan claude.Message
}

var _ engineSession = (*claude.Session)(nil)

// startSidecar is claude.Start in production. Tests replace it to observe
// a restart decision without spawning Node.
var startSidecar = func(ctx context.Context, opts claude.Options) (engineSession, error) {
	if opts.BotChat {
		return claude.StartBot(ctx, opts)
	}
	return claude.Start(ctx, opts)
}

// adoptLegacyOrch lets a test or an old call site assign a.orch directly.
// The sidecar belongs to the active chat; a background chat is never
// adopted from the App-level mirror.
func (a *App) adoptLegacyOrch(c *chatState) {
	if c == nil || a.activeChatID != c.meta.ID || c.orch != nil {
		return
	}
	c.orch = a.orch
}

var chatSidecarCwd = core.ChatSidecarCwd

// chatPromptBase composes the part of a chat's system prompt that is known
// before any machine is contacted: the supervisor rules always come with the
// runtime facts, so the orchestrator knows its own cwd and machine even when
// the chat has no project, and the project section scopes every worker it
// starts. A remote project's instruction files are inserted between this and
// the chat section at sidecar start (startChatOrchestrator).
func (a *App) chatPromptBase(c *chatState) (prompt, cwd string, project *Project) {
	if p, ok := a.projectByID(c.meta.ProjectID); ok {
		project = &p
	}
	cwd = chatSidecarCwd(a.cwd, project, a.localDeviceID())
	prompt = claude.SupervisorPrompt + claude.EnvironmentPrompt(cwd)
	if project != nil {
		prompt += ProjectPrompt(*project)
	}
	return prompt, cwd, project
}

// chatPrompt composes one chat's full system prompt and cwd, without the
// remote-project instruction read.
func (a *App) chatPrompt(c *chatState) (prompt, cwd string, project *Project) {
	prompt, cwd, project = a.chatPromptBase(c)
	return prompt + ChatPrompt(c.meta), cwd, project
}

// startPendingChatOrchestrators starts the sidecar for every chat that queued
// a turn before this App had a run context, so a message typed during startup
// is delivered once the orchestrator can run. Each chat keeps its pending
// turns; the ordinary ready flush delivers them exactly once.
func (a *App) startPendingChatOrchestrators() {
	if a.guiClient || a.runCtx == nil || a.stopping {
		return
	}
	for _, c := range a.chats {
		if c == nil || len(c.pending) == 0 || c.orch != nil || c.orchStarting || a.chatIsRemote(c) {
			continue
		}
		c.resultErrorShown = false
		c.orchWorking, c.sending = true, true
		a.startChatOrchestrator(c)
		c.sendingGen = c.generation
	}
	a.mirrorActive(a.active())
}

// startChatOrchestrator lazily spawns one chat's SDK sidecar off the UI
// thread. Its project supplies the system prompt and working directory;
// its session id is resumed when present.
func (a *App) startChatOrchestrator(c *chatState) {
	// A chat bound to another host is executed there; this machine never
	// starts a sidecar for it (spec 9).
	if c == nil || a.runCtx == nil || a.stopping || c.orch != nil || c.orchStarting ||
		a.chatIsRemote(c) {
		return
	}
	c.orchStarting = true
	c.orchErr = ""
	c.orchClosed = false
	a.noteChatActivity(c)

	prompt, cwd, project := a.chatPromptBase(c)
	// The chat scope is captured here so the goroutine never reads a.meta of
	// a chat the person may rename or rebind meanwhile.
	chatScope := ChatPrompt(c.meta)
	// A bot chat has exactly one owner: this sidecar. It runs under the bot
	// prompt instead of the supervisor prompt, and the sidecar registers the
	// jijm_bot server only for it. Bot event runs borrow this session instead
	// of starting a second one (bot_chat.go).
	botChat := ChatRoleOf(c.meta) == ChatRoleBot
	if botChat {
		botPrompt, botCwd, botProject := a.botChatPromptBase(c)
		prompt, cwd, project = botPrompt, botCwd, botProject
		chatScope = ""
	} else {
		chatScope += core.ChatReplyAttentionPrompt
	}
	// The engine and its handoff are resolved here, on the UI thread, because
	// the goroutine must not walk chat history while a turn appends to it.
	// Bot chats keep Claude: their prompt and tools are bound to that CLI.
	engineID := chatEngineID(c.meta)
	if botChat {
		engineID = chatengine.Claude
	}
	engineResume, engineHandoff := "", ""
	if engineID != chatengine.Claude {
		engineResume = a.chatEngineReference(c, engineID).ID
		engineHandoff = a.chatEngineHandoff(c, engineID, a.chatEngineCarry(c))
	}
	// The exec caller is captured on the UI thread for the same reason: the
	// goroutine must not read a.hc while the connection state changes.
	exec := a.projectExec()
	if project != nil {
		c.orchProjectID = project.ID
	} else {
		c.orchProjectID = ""
	}

	// Resolve the wire model before clearing c.models so alias mappings
	// reported by the previous session are still available on restart.
	model := a.wireChatModel(c)
	// The generation marks this sidecar so its late callbacks cannot
	// outlive a restart or a tab close. Switching chats keeps it alive.
	c.generation++
	a.beginChatCommands(c)
	c.commands = nil
	c.models = nil
	c.commandsLoaded = false
	c.modelsLoaded = false
	c.currentModel = ""
	c.orchModel = ""
	c.modelWriteDone = nil
	c.modelPending = false
	c.effortWriteDone = nil
	c.effortKnown, c.effortPending = false, false
	c.effortEffective, c.effortError = nil, ""
	c.modeWriteDone = nil
	c.modePending, c.modeError = false, ""
	// A permission card belongs to the sidecar generation that asked. A new
	// start replaces that sidecar, so no pending card can still be answered.
	a.expirePermissionCardsFor(c)
	gen := c.generation
	resume := c.meta.SessionID
	if botChat {
		// Isolated bot sessions use --no-session-persistence and rebuild recent
		// conversation context from jijm's own history on restart.
		resume = ""
	}
	effort := c.meta.Effort
	if botChat && strings.TrimSpace(c.meta.Model) == "" {
		if botModel, _ := a.botChatRuntimePrefs(c); botModel != "" {
			model = botModel
		}
	}
	if botChat && strings.TrimSpace(c.meta.Effort) == "" {
		if _, botEffort := a.botChatRuntimePrefs(c); botEffort != "" {
			effort = botEffort
		}
	}
	permissionMode := permissionModeForChat(c.meta)
	autoTitle := c.meta.AutoTitle
	chatID := c.meta.ID
	layerFSProject := c.meta.LayerFSProject
	claudePath := a.cfg.ClaudePath
	hcPath := a.hcPath
	ctx := a.runCtx
	a.mirrorActive(c)

	go func() {
		sidecarPrompt := prompt
		if layerFSProject != "" {
			path, err := layerfs.Open(ctx, layerFSProject, chatID)
			if err != nil {
				a.submit(func() { a.failChatStart(c, gen, resume, fmt.Errorf("LayerFS 工作区不可用: %w", err)) })
				return
			}
			sidecarPrompt = strings.Replace(sidecarPrompt, claude.EnvironmentPrompt(cwd), claude.EnvironmentPrompt(path), 1)
			if project != nil {
				workspaceProject := *project
				workspaceProject.Path = path
				sidecarPrompt = strings.Replace(sidecarPrompt, ProjectPrompt(*project), ProjectPrompt(workspaceProject), 1)
			}
			cwd = path
		}
		if project != nil && !botChat {
			sidecarPrompt += readRemoteProjectInstructions(ctx, exec, *project)
			sidecarPrompt += readRemoteProjectMemory(ctx, exec, *project)
		}
		sidecarPrompt += chatScope
		var sshLogsConfig string
		if project != nil && !botChat {
			if settings := settingsPath(); settings != "" {
				projectID := project.ID
				config, closeBridge, err := sshlogs.StartBridge(ctx, filepath.Join(filepath.Dir(settings), "ssh-logs.json"), projectID, chatID, func(callCtx context.Context) bool {
					check, cancel := context.WithTimeout(callCtx, 2*time.Second)
					defer cancel()
					result := make(chan bool, 1)
					a.submit(func() {
						_, exists := a.projectByID(projectID)
						result <- exists && !a.stopping && a.chatByID(chatID) == c && c.generation == gen && c.meta.ProjectID == projectID && !a.chatIsRemote(c)
					})
					select {
					case ok := <-result:
						return ok
					case <-check.Done():
						return false
					}
				})
				if err != nil {
					a.submit(func() { a.appendNoticeFor(c, "SSH 日志资源未加载："+err.Error(), true) })
				} else {
					defer closeBridge()
					sshLogsConfig = config
				}
			}
		}
		var botContextProvider func() string
		if botChat {
			botContextProvider = func() string {
				if ctx.Err() != nil {
					return ""
				}
				done := make(chan string, 1)
				a.submit(func() {
					if a.stopping {
						done <- ""
						return
					}
					cur := a.chatByID(chatID)
					if cur == nil || cur.generation != gen {
						done <- ""
						return
					}
					fresh, _, _ := a.botChatPromptBase(cur)
					done <- fresh
				})
				select {
				case fresh := <-done:
					return fresh
				case <-ctx.Done():
					return ""
				case <-time.After(3 * time.Second):
					return ""
				}
			}
		}
		options := claude.Options{
			Cwd:                cwd,
			SSHLogsMCPConfig:   sshLogsConfig,
			Resume:             resume,
			SystemPrompt:       sidecarPrompt,
			Model:              model,
			Effort:             effort,
			PermissionMode:     permissionMode,
			AutoTitle:          autoTitle,
			ChatID:             chatID,
			BotChat:            botChat,
			BotContextProvider: botContextProvider,
			ClaudePath:         claudePath,
			HCPath:             hcPath,
			Stderr:             a.orchLog,
		}
		var session engineSession
		var err error
		if engineID == chatengine.Claude {
			session, err = startSidecar(ctx, options)
		} else {
			session, err = startEngineSession(ctx, engineID, options, engineResume, engineHandoff)
		}
		if err != nil {
			a.submit(func() { a.failChatStart(c, gen, resume, err) })
			return
		}
		a.submit(func() {
			if c.generation != gen || a.stopping || ctx.Err() != nil {
				_ = session.Close()
				return
			}
			c.orch = session
			if layerFSProject != "" {
				c.layerFSCwd = cwd
				if a.active() == c {
					a.syncHostPanelsForActive()
				}
			}
			c.orchSSHLogs = sshLogsConfig != ""
			c.orchStarting = false
			c.orchErr = ""
			c.orchModel = model
			c.orchEffort = effort
			c.orchMode = permissionMode
			a.mirrorActive(c)
			hadPending := len(c.pending) > 0
			a.flushChatPending(c, session, gen)
			if !hadPending {
				a.syncChatModel(c)
			}
			a.syncChatOrchestratorProject(c)
			a.pumpChatExec(c.meta.ID)
			a.flushBotEventTurn(c)
		})
		a.readChatOrchestrator(c, session, gen)
	}()
}

// failChatStart records a sidecar startup failure. The typed turns stay in
// pending: the next send or the restart button starts the sidecar again and
// delivers them, so a message is never silently marked as sent. A failure
// while resuming an old session is the one case a retry cannot fix, so the
// error row offers a new session instead.
func (a *App) failChatStart(c *chatState, gen int, resume string, err error) {
	if c == nil || c.generation != gen || a.stopping {
		return
	}
	a.disarmTurnWatchdog(c)
	c.orchStarting = false
	c.orchWorking = false
	c.sending = false
	c.sendingGen = 0
	c.modePending = false
	// A bot event run queued on this sidecar never reached it. Fail it so
	// the engine keeps the batch retryable instead of waiting forever.
	a.failBotEventTurnFor(c, err.Error())
	// A start that never produced a sidecar cannot answer an approval card.
	a.expirePermissionCardsFor(c)
	// A document executor turn that failed on the resume while starting is
	// recovered like a failed turn: forget the id and run the item once on a
	// fresh sidecar. There is no person to offer "开始新会话" to, and leaving
	// the item running would block the chat's queue.
	if turn := a.chatExec.Active[c.meta.ID]; turn != nil && turn.Attempt <= 1 &&
		resumeFailure(resume, err.Error()) {
		for _, pending := range c.pending {
			if pending.exec == nil {
				a.markUndeliveredFor(c, pending.id)
			}
		}
		a.recoverChatExecSession(c, turn)
		return
	}
	switch {
	case resumeFailure(resume, err.Error()):
		c.orchErr = "会话不存在或已损坏，无法恢复：" + err.Error()
		a.notify("Claude 会话无法恢复，可在聊天中开始新会话", true)
	case errors.Is(err, claude.ErrUnavailable):
		c.orchErr = "Node/sidecar 不可用：" + err.Error()
		a.notify("Claude 编排器启动失败："+c.orchErr, true)
	default:
		c.orchErr = err.Error()
		a.notify("Claude 编排器启动失败，可重试："+err.Error(), true)
	}
	// A turn still waiting for a sidecar was never delivered either. A
	// document executor turn is not an undelivered typed row: its claim
	// becomes an error the phone can retry.
	for _, turn := range c.pending {
		if turn.exec != nil {
			continue
		}
		a.markUndeliveredFor(c, turn.id)
	}
	a.failPendingChatExec(c, err.Error())
	a.appendOrchErrorFor(c, c.orchErr)
	a.mirrorActive(c)
}

// resumeFailure reports whether the error says the saved SDK session could
// not be resumed, so retrying with the same id can only fail again.
func resumeFailure(resume, text string) bool {
	if strings.TrimSpace(resume) == "" {
		return false
	}
	t := strings.ToLower(text)
	for _, needle := range []string{
		"resume", "no conversation", "conversation not found",
		"session not found", "session does not exist", "invalid session",
		"找不到会话", "会话不存在", "无法恢复",
	} {
		if strings.Contains(t, needle) {
			return true
		}
	}
	return false
}

// forgetChatSession clears every in-process copy of one chat's SDK session
// id, including the legacy settings fallback, and saves the chat list. A
// host that clears the id must also write chat.session to the workspace
// document (ClearChatSession); that path is separate because only the
// document makes the change survive a restart.
func (a *App) forgetChatSession(c *chatState) {
	if c == nil {
		return
	}
	c.meta.SessionID = ""
	// New session means every engine starts over, not just the current one.
	clearChatEngineSessions(c.meta.ID)
	if c.meta.ID == a.activeChatID {
		a.sessionID = ""
	}
	a.restoreSessionID = ""
	queueSettings(func(s *settingsState) { s.SessionID = "" })
	a.saveChats()
}

// startNewSessionFor drops the chat's saved SDK session id and starts a
// fresh sidecar. The old chat history stays on screen; only the SDK's
// continuation is gone.
func (a *App) startNewSessionFor(c *chatState) {
	if c == nil {
		return
	}
	a.forgetChatSession(c)
	c.orchErr = ""
	c.resultErrorShown = false
	a.mirrorActive(c)
	if c.orch != nil || c.orchStarting {
		a.forceRestartChatOrchestrator(c)
		return
	}
	a.startChatOrchestrator(c)
}

// startNewSession is the active-chat form of startNewSessionFor.
func (a *App) startNewSession() {
	a.startNewSessionFor(a.active())
}

// markUndeliveredFor marks one user row whose turn never reached the
// sidecar. It stays in the conversation and can be sent again.
func (a *App) markUndeliveredFor(c *chatState, id string) {
	if c == nil || id == "" {
		return
	}
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatUser {
			c.items[i].Undelivered = true
			a.persistChatFields(c, c.items[i], map[string]any{"undelivered": true})
			c.touchItems()
			a.mirrorActive(c)
			return
		}
	}
}

// turnSilentLimit is how long a written turn may produce no frame before the
// chat says so. It is a notice, not a timeout: neither the sidecar nor the
// turn is cancelled, and the row stays resendable.
const turnSilentLimit = 120 * time.Second

// armTurnWatchdog starts the silence notice for one written turn.
func (a *App) armTurnWatchdog(c *chatState, id string) {
	a.armTurnWatchdogFor(c, id, turnSilentLimit)
}

// armTurnWatchdogFor is armTurnWatchdog with an explicit limit, so tests can
// observe the elapsed-time path without waiting two minutes.
func (a *App) armTurnWatchdogFor(c *chatState, id string, limit time.Duration) {
	if c == nil {
		return
	}
	a.disarmTurnWatchdog(c)
	gen := c.generation
	c.turnWatchdogID = id
	c.turnWatchdogGen = gen
	c.turnWatchdog = time.AfterFunc(limit, func() {
		a.submit(func() { a.turnSilentFor(c, id, gen) })
	})
}

// disarmTurnWatchdog stops the silence notice. Any frame of the turn calls it:
// the notice is about a sidecar that said nothing at all, not about a slow
// model or a long tool call.
func (a *App) disarmTurnWatchdog(c *chatState) {
	if c == nil || c.turnWatchdog == nil {
		return
	}
	c.turnWatchdog.Stop()
	c.turnWatchdog = nil
	c.turnWatchdogGen = 0
	c.turnWatchdogID = ""
}

// turnSilentFor writes the local silence notice for a turn that produced no
// frame. The user row is marked undelivered so it can be sent again; nothing
// is cancelled, restarted or resent here.
func (a *App) turnSilentFor(c *chatState, id string, gen int) {
	if c == nil || c.generation != gen || !c.orchWorking || a.stopping {
		return
	}
	c.turnWatchdog = nil
	c.turnWatchdogGen = 0
	c.turnWatchdogID = ""
	a.markUndeliveredFor(c, id)
	a.appendOrchErrorFor(c, fmt.Sprintf(
		"模型在 %d 秒内没有任何回应（消息已保存，可重发或点停止）",
		int(turnSilentLimit/time.Second)))
	a.mirrorActive(c)
}

// markDeliveredFor clears the mark once the kept turn was accepted.
func (a *App) markDeliveredFor(c *chatState, id string) {
	if c == nil || id == "" {
		return
	}
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatUser {
			c.items[i].Undelivered = false
			a.persistChatFields(c, c.items[i], map[string]any{"undelivered": false})
			c.touchItems()
			a.mirrorActive(c)
			return
		}
	}
}

// flushChatPending sends the turns typed while a lazily started sidecar
// was not ready yet. A failure stops the flush at that turn; the failed
// turn and everything after it go back to pending, so a message the person
// already sees is never dropped.
func (a *App) flushChatPending(c *chatState, session engineSession, gen int) {
	if len(c.pending) == 0 {
		return
	}
	// A flush for this generation is already writing the same session.
	// Starting a second one would interleave its turns with the first and
	// release sending while that turn is still pending. The running flush
	// drains whatever queued up when it finishes.
	if c.flushing && c.flushingGen == gen {
		return
	}
	// Copy the queue: turns typed while this flush runs append to
	// c.pending, and a failure must restore the failed one plus the rest
	// of the snapshot before them.
	turns := append([]pendingTurn(nil), c.pending...)
	c.pending = nil
	c.flushing = true
	c.flushingGen = gen

	// The flush is a send: claim the sending flag for its whole duration so
	// a direct send cannot overtake the queued turns. A caller that already
	// owns it for this generation (a turn typed before the sidecar was
	// ready) keeps its claim; every callback below releases it.
	if !c.sending || c.sendingGen != gen {
		c.sending = true
		c.sendingGen = gen
		a.mirrorActive(c)
	}

	modelWrite, effortWrite := c.modelWriteDone, c.effortWriteDone
	go func() {
		if modelWrite != nil {
			<-modelWrite
		}
		if effortWrite != nil {
			<-effortWrite
		}
		var delivered []pendingTurn
		sent := 0
		for i, turn := range turns {
			if turn.phone {
				a.notePhoneItemRunning(c, turn.id)
			}
			ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
			err := session.Turn(ctx, botTurnText(c.meta.Role, turn.text, time.Now()), claudeImages(turn.images)...)
			cancel()
			if err != nil {
				failedAt := i
				a.submit(func() {
					// Keep the failed turn and the ones behind it in every
					// case: they were already taken out of pending, and a
					// restart's generation change must not drop messages
					// the person can still see.
					rest := append([]pendingTurn(nil), turns[failedAt:]...)
					if c.generation != gen {
						// The turns before the failure did reach the old
						// sidecar; clearing their mark keeps them from
						// looking unsent in the replaced chat.
						for _, turn := range delivered {
							a.finishDeliveredTurnInReplacedChat(c, turn)
						}
						a.settleExecTurnsInError(c, rest, err.Error())
						a.clearFlushingFor(c, gen)
						a.restorePendingFor(c, gen, liveTurns(rest))
						return
					}
					// Anything typed while the flush ran stays after the
					// restored turns. A document turn was already claimed:
					// a failed write is its terminal error, and the document
					// queue holds whatever came after it.
					c.pending = append(liveTurns(rest), c.pending...)
					for _, kept := range liveTurns(rest) {
						a.markUndeliveredFor(c, kept.id)
					}
					for _, turn := range delivered {
						a.finishDeliveredTurn(c, turn)
					}
					if failed := turns[failedAt]; failed.exec == nil {
						a.markPhoneItemFailed(c, failed.id, err)
					}
					a.settleExecTurnsInError(c, rest, err.Error())
					a.clearSendingFor(c, gen)
					a.clearFlushingFor(c, gen)
					c.orchWorking = false
					a.appendOrchErrorFor(c, "发送失败（消息未送达，可重发）："+err.Error())
					a.mirrorActive(c)
					a.notify("发送失败："+err.Error(), true)
					a.pumpChatExec(c.meta.ID)
				})
				return
			}
			if turn.exec != nil {
				// The sidecar accepted the turn; turn_end settles it.
				turn.exec.Accepted.Store(true)
			}
			sent++
			delivered = append(delivered, turn)
		}
		a.submit(func() {
			if c.generation != gen {
				// The sidecar was replaced while this flush ran. Put back
				// any turn it did not take, so a restart never loses them;
				// the ones it did take are delivered even in the old chat.
				for _, turn := range delivered {
					a.finishDeliveredTurnInReplacedChat(c, turn)
				}
				rest := append([]pendingTurn(nil), turns[sent:]...)
				a.settleExecTurnsInError(c, rest, "会话已重启，消息未送达")
				a.clearFlushingFor(c, gen)
				a.restorePendingFor(c, gen, liveTurns(rest))
				a.pumpChatExec(c.meta.ID)
				return
			}
			for _, turn := range delivered {
				a.finishDeliveredTurn(c, turn)
			}
			a.clearSendingFor(c, gen)
			a.mirrorActive(c)
			a.finishFlushFor(c, gen)
		})
	}()
}

// liveTurns keeps the turns that are not document executor claims; those are
// settled by the executor, never restored to the pending queue.
func liveTurns(turns []pendingTurn) []pendingTurn {
	out := make([]pendingTurn, 0, len(turns))
	for _, turn := range turns {
		if turn.exec == nil {
			out = append(out, turn)
		}
	}
	return out
}

// finishDeliveredTurn applies the live path's delivery markers. A document
// turn waits for turn_end: its item.exec stays running until the turn ends.
func (a *App) finishDeliveredTurn(c *chatState, turn pendingTurn) {
	if turn.exec != nil {
		return
	}
	a.markDeliveredFor(c, turn.id)
	a.markPhoneItemDone(c, turn.id)
}

// finishDeliveredTurnInReplacedChat settles a document turn delivered to a
// sidecar that was replaced. Its turn_end will never be read by this chat
// generation, so the accepted turn is done now, exactly as the live path
// treats a delivered row.
func (a *App) finishDeliveredTurnInReplacedChat(c *chatState, turn pendingTurn) {
	if turn.exec != nil {
		a.settleChatExecTurn(c, turn.exec, "done", "")
		return
	}
	a.markDeliveredFor(c, turn.id)
	a.markPhoneItemDone(c, turn.id)
}

// settleExecTurnsInError writes an error state for every claimed turn in the
// failed rest. Only the first one was attempted; the rest cannot normally
// exist because the executor runs one turn per chat.
func (a *App) settleExecTurnsInError(c *chatState, turns []pendingTurn, errText string) {
	for _, turn := range turns {
		if turn.exec != nil {
			a.settleChatExecTurn(c, turn.exec, "error", errText)
		}
	}
}

// finishFlushFor clears the flush-in-flight marker of a completed flush and
// hands it anything typed while it ran. Starting the next flush here, from
// the UI thread, keeps it from running beside this one: both write the same
// session, so their turns could arrive out of order.
func (a *App) finishFlushFor(c *chatState, gen int) {
	if c == nil || !c.flushing || c.flushingGen != gen {
		return
	}
	a.clearFlushingFor(c, gen)
	if len(c.pending) > 0 && c.orch != nil && c.generation == gen {
		a.flushChatPending(c, c.orch, gen)
	}
	// A bot event run queued behind the flushed turns waits for this point.
	a.flushBotEventTurn(c)
	// The sidecar is idle for this generation: the next document item may
	// start. An executor turn still waiting for turn_end holds its slot.
	a.pumpChatExec(c.meta.ID)
}

// clearFlushingFor releases the flush marker only for the generation that
// owns it; a late callback from a replaced flush must not clear the marker
// of the flush now writing the replacement sidecar.
func (a *App) clearFlushingFor(c *chatState, gen int) {
	if c == nil || !c.flushing || c.flushingGen != gen {
		return
	}
	c.flushing = false
	c.flushingGen = 0
}

// restorePendingFor puts turns removed from pending by an interrupted
// flush back in front of the queue, marks their rows and releases the
// sending flag. It only acts on the generation that owned the send, so a
// callback from a replaced sidecar cannot clobber a newer turn.
func (a *App) restorePendingFor(c *chatState, gen int, turns []pendingTurn) {
	if c == nil {
		return
	}
	if len(turns) == 0 {
		if c.sendingGen == gen {
			a.clearSendingFor(c, gen)
			c.orchWorking = false
		}
		return
	}
	c.pending = append(append([]pendingTurn(nil), turns...), c.pending...)
	for _, kept := range turns {
		a.markUndeliveredFor(c, kept.id)
	}
	owned := c.sendingGen == gen
	a.clearSendingFor(c, gen)
	if owned {
		// The turn never reached the replacement sidecar, so it must not
		// keep this chat looking busy.
		c.orchWorking = false
	}
	a.mirrorActive(c)
	// A replacement sidecar may already have flushed an empty queue
	// before these turns came back; hand them to it now.
	if c.orch != nil && c.generation != gen {
		a.flushChatPending(c, c.orch, c.generation)
	}
}

// clearSendingFor releases the sending flag only for the turn that owns
// it. A late callback from an old sidecar must not unlock a newer turn.
func (a *App) clearSendingFor(c *chatState, gen int) {
	if c == nil || c.sendingGen != gen {
		return
	}
	c.sending = false
	c.sendingGen = 0
}

// forceRestartOrchestrator replaces the active chat's sidecar even when it
// looks alive. The person asked for it, so a stuck turn or a wedged sidecar
// must not be able to veto the restart.
func (a *App) forceRestartOrchestrator() {
	a.forceRestartChatOrchestrator(a.active())
}

// forceRestartChatOrchestrator drops a live sidecar and starts a fresh one.
// Pending turns are kept: the new sidecar flushes them, and an undelivered
// row stays visible until it does.
func (a *App) forceRestartChatOrchestrator(c *chatState) {
	if c == nil || a.runCtx == nil || a.stopping {
		return
	}
	if a.chatIsRemote(c) {
		a.restartRemoteChatOrchestrator(c)
		return
	}
	a.disarmTurnWatchdog(c)
	old := c.orch
	// An executor turn the old sidecar accepted is being interrupted by the
	// restart; spec 9 keeps it retryable rather than silently re-running it.
	// A turn not written yet stays in pending for the new sidecar.
	if turn := a.chatExec.Active[c.meta.ID]; turn != nil && turn.Accepted.Load() {
		a.settleChatExecTurn(c, turn, "interrupted", "")
	}
	// A bot event run the old sidecar accepted is interrupted like an
	// executor turn: report it as an error so the engine retries the batch.
	a.failBotEventTurnFor(c, "会话已重启，消息未送达")
	c.orch = nil
	c.orchErr = ""
	c.orchStarting = false
	c.orchWorking = false
	c.orchActing = false
	c.orchQueued = 0
	c.resultErrorShown = false
	// An in-flight turn belongs to the sidecar being replaced. Release
	// sending now; its late callback re-queues the undelivered turn for
	// the new sidecar instead of leaving this chat locked forever.
	c.sending = false
	c.sendingGen = 0
	a.settleUnknownToolsFor(c)
	a.mirrorActive(c)
	a.startChatOrchestrator(c)
	if old != nil {
		go func() { _ = old.Close() }()
	}
}

// restartChatOrchestrator replaces one chat's idle sidecar with a fresh
// one. The session id is reused, so the conversation continues, and the
// generation bump suppresses the old sidecar's exit notice.
func (a *App) restartChatOrchestrator(c *chatState) {
	if c == nil {
		return
	}
	if a.chatIsRemote(c) {
		if a.runCtx == nil || a.stopping {
			return
		}
		a.restartRemoteChatOrchestrator(c)
		return
	}
	if a.runCtx == nil || a.stopping || c.orchWorking || c.orchStarting {
		return
	}
	// The sidecar still has turns in its input queue. Restarting here would
	// close that queue and silently drop messages the person already sees.
	// Defer to a later turn_end; calling this again from alignChatProject
	// is enough, nothing is re-queued.
	if c.orchQueued > 0 {
		return
	}
	old := c.orch
	c.orch = nil
	c.orchErr = ""
	// An interrupt may still be in flight. Its callback carries the old
	// generation and will be dropped after the restart below, so clear the
	// stale acting flag here: the old sidecar is going away and the new one
	// must be stoppable from the first frame.
	c.orchActing = false
	a.mirrorActive(c)
	a.startChatOrchestrator(c)
	if old != nil {
		go func() { _ = old.Close() }()
	}
}

// syncOrchestratorProject clears a project that the document no longer
// has and restarts an idle sidecar whose prompt is out of date, as when
// the saved chat's project arrives after the sidecar started.
func (a *App) syncOrchestratorProject() {
	// Before jijm.projects arrives every lookup fails; a project id is
	// not stale until a list has actually been read. applyProjects installs
	// the list before it calls here, so a non-empty list is authoritative.
	if !a.projectsLoaded && len(a.projects) == 0 {
		for _, ch := range a.chats {
			a.syncChatOrchestratorProject(ch)
			a.replayChatHistory(ch)
		}
		return
	}

	// A deleted project must not stay bound to any chat, not only the one
	// on screen. A project this replica's list merely lacks is not deleted:
	// the list can be stale, and clearing here wrote the empty binding back
	// to every replica (the host that ungrouped Work's chats had not
	// refreshed its list since it started). Only the workspace tombstone may
	// unbind; an unknown id asks for a document read instead.
	changed := false
	stale := false
	for _, ch := range a.chats {
		if ch.meta.ProjectID == "" {
			continue
		}
		if _, ok := a.projectByID(ch.meta.ProjectID); ok {
			continue
		}
		if a.projectTombstoned(ch.meta.ProjectID) {
			ch.meta.ProjectID = ""
			changed = true
			continue
		}
		stale = true
	}
	if a.selectedProjectID != "" {
		if _, ok := a.projectByID(a.selectedProjectID); !ok {
			a.selectedProjectID = ""
			queueSettings(func(s *settingsState) { s.SelectedProject = "" })
			changed = true
		}
	}
	if stale {
		// Read the document again. A version change installs the list and
		// this pass runs again with the row that was missing.
		a.refreshProjects()
	}
	if changed {
		a.persistActiveProject()
		a.saveChats()
	}
	// The project list just arrived or changed; refresh every chat's idle
	// sidecar, not only the one on screen. A background chat must not keep
	// using the cwd of a project that was just deleted. The sidecar restart
	// goes first because it bumps the chat's generation; a replay started
	// before that bump would be discarded when its read finished.
	for _, ch := range a.chats {
		a.syncChatOrchestratorProject(ch)
		a.replayChatHistory(ch)
	}
}

// projectTombstoned reports whether the workspace document itself marks one
// project deleted. A project missing from the loaded list is not enough: that
// list can be stale, and only the document's tombstone may unbind a chat.
func (a *App) projectTombstoned(projectID string) bool {
	return a.localDocs != nil && a.localDocs.ProjectDeleted(projectID)
}

// syncChatOrchestratorProject restarts an idle sidecar whose prompt does
// not carry the chat's current project.
func (a *App) syncChatOrchestratorProject(c *chatState) {
	a.restartIdleForProject(c, false)
}

// alignChatProject replaces an idle sidecar whose prompt names a different
// project. It runs when a turn ends, which is the first moment a binding
// that changed mid-turn can be applied without cutting work.
func (a *App) alignChatProject(c *chatState) {
	a.restartIdleForProject(c, true)
}

// restartIdleForProject is the one project-alignment rule. afterTurn adds
// the checks a turn-end caller needs: an interrupt or a send still in flight
// must not be cut. The other caller runs from the document sync, where those
// flags are already settled.
func (a *App) restartIdleForProject(c *chatState, afterTurn bool) {
	if c == nil || c.orch == nil || a.runCtx == nil || a.stopping {
		return
	}
	if c.orchWorking || c.orchStarting {
		return
	}
	if afterTurn && (c.orchActing || c.sending) {
		return
	}
	// The sidecar still has queued turns. The queued frame that drains the
	// queue arrives before that turn's end, so a later turn_end retries.
	if c.orchQueued > 0 {
		return
	}
	if c.orchProjectID == c.meta.ProjectID {
		return
	}
	if c.meta.ProjectID != "" {
		if _, ok := a.projectByID(c.meta.ProjectID); !ok {
			return
		}
	}
	a.restartChatOrchestrator(c)
}

// syncChatModel replaces an idle ClaudeModel process when the chat's model,
// effort, or permission mode changed. A change made during a turn waits for
// turn_end so in-flight work is never cut.
func (a *App) syncChatModel(c *chatState) {
	if c == nil || c.orch == nil || a.runCtx == nil || a.stopping {
		return
	}
	// Claude, agy, Codex and Pi all honor per-chat model, effort and
	// permission mode on their live sessions; other engines wait for their
	// next start.
	engineID := chatEngineID(c.meta)
	if engineID != chatengine.Claude && engineID != chatengine.Agy && engineID != chatengine.Codex && engineID != chatengine.Pi {
		return
	}
	if c.orchWorking || c.orchStarting || c.orchActing || c.sending {
		return
	}
	if c.orchQueued > 0 {
		return
	}
	if c.modelPending {
		return
	}
	wantModel := a.wireChatModel(c)
	wantEffort := c.meta.Effort
	if ChatRoleOf(c.meta) == ChatRoleBot {
		if strings.TrimSpace(c.meta.Model) == "" {
			if botModel, _ := a.botChatRuntimePrefs(c); botModel != "" {
				wantModel = botModel
			}
		}
		if strings.TrimSpace(c.meta.Effort) == "" {
			if _, botEffort := a.botChatRuntimePrefs(c); botEffort != "" {
				wantEffort = botEffort
			}
		}
	}
	wantMode := permissionModeForChat(c.meta)
	modelMatch := sameWireModel(c, c.orchModel, wantModel)
	effortMatch := c.orchEffort == wantEffort
	modeMatch := c.orchMode == "" || c.orchMode == wantMode
	if modelMatch && effortMatch && modeMatch {
		return
	}
	if !modelMatch && effortMatch && modeMatch && c.modelRestarts >= 1 {
		return
	}
	if !modelMatch {
		c.modelRestarts++
	}
	a.restartChatOrchestrator(c)
}

// syncAllChatModels applies a model change to every chat that can take
// it now; a working chat is picked up when its turn ends.
func (a *App) syncAllChatModels() {
	for _, c := range a.chats {
		c.modelRestarts = 0
		a.syncChatModel(c)
	}
}

// readChatOrchestrator turns one sidecar stream into UI-thread callbacks.
// gen drops frames queued by a sidecar the chat already replaced.
func (a *App) readChatOrchestrator(c *chatState, session engineSession, gen int) {
	for m := range session.Events() {
		m := m
		imageText := botReplyImageTextForMessage(m)
		a.submit(func() {
			if c.generation != gen || a.stopping {
				return
			}
			a.onClaudeForImages(c, m, imageText)
		})
	}
	a.submit(func() {
		if c.generation != gen {
			return
		}
		a.onChatOrchestratorClosed(c)
	})
}

// onClaude is the active-chat entry point used by tests and callers that
// still hold the App-level mirror.
func (a *App) onClaude(m claude.Message) {
	c := a.active()
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
	a.onClaudeFor(c, m)
}

// frameDisarmsTurnWatchdog reports whether one sidecar frame proves the turn
// itself is making progress. SDK events, turn ends, approval cards, tool
// requests and the sidecar closing all count; control frames that arrive
// around a turn (ready, queued, commands, models, title, model and permission
// state) do not, because the sidecar sends them even when the model never
// answers.
func frameDisarmsTurnWatchdog(kind string) bool {
	switch kind {
	case "event", "engine_event", "turn_end", "closed", "error",
		"permission_request", "question_request", "bot_request":
		return true
	}
	return false
}

func (a *App) onClaudeFor(c *chatState, m claude.Message) {
	a.onClaudeForImages(c, m, "")
}

func (a *App) onClaudeForImages(c *chatState, m claude.Message, imageText string) {
	a.noteChatActivity(c)
	if frameDisarmsTurnWatchdog(m.Type) {
		a.disarmTurnWatchdog(c)
	}
	if !a.trackChatCommands(c, m) {
		return
	}
	a.trackNotificationTurn(c, m)
	switch m.Type {
	case "ready":
		c.orchStarting = false
		if m.SessionID != "" {
			a.noteChatSession(c, m.SessionID)
		}
	case "engine_session":
		// A non-Claude engine's own conversation id, kept apart from the
		// Claude session field so switching never overwrites either.
		a.noteNativeChatSession(c, m.SessionID)
	case "effort":
		a.onEffort(c, m)
	case "model":
		a.onModel(c, m)
	case "permission_mode":
		a.onPermissionMode(c, m)
	case "permission_request", "question_request":
		a.onPermissionRequest(c, m)
	case "permission_expired":
		a.setPermissionCardState(c, m.RequestID, "expired", "")
	case "bot_request":
		a.onBotRequest(c, m)
	case "commands":
		c.commands = append([]claude.SlashCommand(nil), m.Commands...)
		c.commandsLoaded = true
	case "models":
		c.models = append([]claude.ModelInfo(nil), m.Models...)
		c.modelsLoaded = true
		if isCatalogEngine(c.meta) {
			c.modelError = ""
		}
	case "context_snapshot":
		a.recordChatContext(c, m.Event)
	case "event":
		a.applySDKForImages(c, m.Event, imageText)
		// A bot event run's reply is the assistant text of its own turn; the
		// run reports it once turn_end arrives.
		a.captureBotEventReply(c, m.Event)
	case "engine_event":
		a.applyEngineEventFor(c, m.EngineEvent, imageText)
	case "queued":
		if m.Queued != nil {
			prev := c.orchQueued
			c.orchQueued = *m.Queued
			if *m.Queued < prev {
				// The sidecar popped a queued turn and started running it.
				c.orchWorking = true
			}
		}
	case "title":
		a.onChatTitle(c, m)
	case "turn_end":
		c.stream = nil
		c.orchWorking = false
		sourceBotID := a.peekBotTurnSource(c.meta.ID)
		// This engine's native session now covers the rows through this
		// reply; a later switch back needs only what came after it.
		if !m.IsError {
			a.noteChatEngineCompletion(c)
		}
		// A watched or bot-owned chat reports its turn end as a durable
		// inbox event; the bot reads it on its next run (bot_events.go).
		a.botChatTurnEnd(c, m.IsError)
		// The result frame before this one already showed its error. The
		// turn_end frame is the fallback for a sidecar that reported the
		// failure only there (and a test feeds it on its own).
		turnErrText := ""
		if m.IsError {
			turnErrText = sdkErrorText(chatEngineID(c.meta), m.Subtype, "", m.Errors)
			if c.resultErrorShown {
				c.resultErrorShown = false
			} else {
				a.appendOrchErrorFor(c, turnErrText)
			}
		} else {
			c.resultErrorShown = false
		}
		// A positive queue means the sidecar already holds the next turn;
		// do not restart it. The queued frame that empties the queue comes
		// before that turn's end, which aligns then.
		a.alignChatProject(c)
		// A model changed during the turn was deferred; this is the first
		// safe moment to replace the idle sidecar.
		a.syncChatModel(c)
		retrying := false
		if m.IsError {
			if turn := a.chatExec.Active[c.meta.ID]; turn != nil && turn.Attempt <= 1 &&
				resumeFailure(c.meta.SessionID, turnErrText) {
				retrying = true
			}
		}
		if !retrying {
			a.notifyTurnCompleted(c, m.IsError, turnErrText, sourceBotID)
		}
		a.notifyTurnEnd(c, m.IsError)
		// A document executor turn ends here: settle done or error, then
		// hand the chat to the next queued item. The tracker and orch flags
		// are clear by now, so the pump is allowed to start.
		a.finishChatExecTurn(c, m)
		a.syncSSHLogsChat(c)
		// A bot event run ends with its own turn_end; finishing it releases
		// the chat so a queued user turn or the next run can start.
		a.finishBotEventTurn(c, m)
		a.flushBotEventTurn(c)
		a.pumpChatExec(c.meta.ID)
	case "error":
		if m.Scope != "" {
			if m.Scope == "set_model" {
				a.onModelError(c, m)
				break
			}
			if m.Scope == "set_effort" {
				if m.RequestID != c.effortSeq {
					break
				}
				c.effortPending = false
				c.effortError = m.Error
			}
			if m.Scope == "set_permission_mode" {
				if m.RequestID != c.modeSeq {
					break
				}
				c.modePending = false
				c.modeError = m.Error
			}
			if m.Scope == "commands" {
				c.commandsLoaded = true
			}
			if m.Scope == "models" {
				if isCatalogEngine(c.meta) {
					c.modelError = m.Error
				} else {
					c.modelsLoaded = true
				}
			}
			if !a.stopping {
				a.notify(m.Error, true)
			}
			break
		}
		c.orchWorking = false
		c.orchErr = m.Error
		// A sidecar error may not be followed by turn_end; report it as the
		// chat's error state through the same inbox path.
		a.botChatTurnError(c, c.orchErr)
		if !a.stopping {
			if resumeFailure(c.meta.SessionID, m.Error) {
				c.orchErr = "会话不存在或已损坏，无法恢复：" + m.Error
			}
			a.appendOrchErrorFor(c, c.orchErr)
		}
	case "closed":
		// The sidecar's SDK session ended. Its process can linger on stdin,
		// so Events never closes and this frame is the only signal that the
		// chat has no orchestrator left. Settle a claimed item and reap the
		// process; the reader loop's final callback is then a no-op.
		old := c.orch
		a.onChatOrchestratorClosed(c)
		if old != nil {
			go func() { _ = old.Close() }()
		}
	}
	a.mirrorActive(c)
}

// onOrchestratorClosed is the active-chat close entry point used by tests.
func (a *App) onOrchestratorClosed() {
	c := a.active()
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
	a.onChatOrchestratorClosed(c)
}

func (a *App) onChatOrchestratorClosed(c *chatState) {
	if c == nil || c.orchClosed {
		// Already settled: the closed frame reaches this first when the
		// process outlives its SDK session. A second pass would duplicate
		// the exit notice and could clobber a replacement sidecar.
		return
	}
	c.orchClosed = true
	a.disarmTurnWatchdog(c)
	c.orch = nil
	c.orchModel = ""
	c.orchWorking = false
	c.orchStarting = false
	c.orchActing = false
	c.sending = false
	c.sendingGen = 0
	c.orchQueued = 0
	// A dead sidecar can never emit turn_end; clear the turn-in-flight marker
	// so the document executor can start a fresh sidecar for queued items.
	a.clearNotificationTurn(c)
	// A dead sidecar can never acknowledge a model or permission-mode request.
	c.modelPending = false
	c.modelWriteDone = nil
	c.modePending = false
	c.modeWriteDone = nil
	// Its approval cards have no sidecar left to answer them.
	a.expirePermissionCardsFor(c)
	// pending is kept: a sidecar that exited before the flush still owes
	// those turns, and the next start delivers them.
	c.orchProjectID = ""
	if a.stopping {
		a.mirrorActive(c)
		return
	}
	if c.orchErr == "" {
		c.orchErr = "Claude 编排器已退出"
	}
	// A bot event run queued or written on the dead sidecar never finishes;
	// report it so the engine keeps the batch retryable.
	a.failBotEventTurnFor(c, c.orchErr)
	// A document item claimed for the dead sidecar never finishes: its
	// turn_end cannot arrive, so it settles as an error the phone can retry.
	// It leaves the pending queue so a restart does not run the same claim
	// twice.
	a.failPendingChatExec(c, c.orchErr)
	a.settleUnknownToolsFor(c)
	a.appendOrchErrorFor(c, c.orchErr)
	// A background chat's sidecar can die without the person looking at
	// it; the tab row marks it, and this toast says which chat.
	if c.meta.ID != a.activeChatID {
		a.notify("后台聊天「"+sidebarChatTitle(c.meta.Title)+"」的 Claude 编排器已退出："+c.orchErr, true)
	}
	a.mirrorActive(c)
	// Items queued behind the dead sidecar must not wait for an unrelated
	// document change: the next one starts a fresh sidecar.
	a.pumpChatExec(c.meta.ID)
}

// noteChatSession remembers one chat's SDK session id so a restart
// resumes that conversation. The settings field stays as a fallback for
// an old settings file.
func (a *App) noteChatSession(c *chatState, id string) {
	if id == "" || id == c.meta.SessionID {
		return
	}
	c.meta.SessionID = id
	if c.meta.ID == a.activeChatID {
		a.sessionID = id
		queueSettings(func(s *settingsState) { s.SessionID = id })
	}
	a.saveChats()
}

// noteSession is the active-chat form of noteChatSession.
func (a *App) noteSession(id string) {
	c := a.active()
	if c == nil {
		return
	}
	a.noteChatSession(c, id)
}

// applySDK is the active-chat entry point for the raw SDK projection.
func (a *App) applySDK(raw json.RawMessage) {
	c := a.active()
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
	a.applySDKForImages(c, raw, "")
}

// applySDKFor is the ChatItem projection of one raw SDK message
// (docs/architecture.md 8.4). The sidecar forwards these verbatim.
func (a *App) applySDKFor(c *chatState, raw json.RawMessage) {
	a.applySDKForImages(c, raw, "")
}

func (a *App) applySDKForImages(c *chatState, raw json.RawMessage, imageText string) {
	if len(raw) == 0 {
		return
	}
	var msg sdkMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}

	switch msg.Type {
	case "system":
		if msg.Subtype == "init" {
			c.currentModel = msg.Model
			// A fresh process reports the model it actually runs, so a
			// failure from the replaced one no longer describes it.
			if msg.Model != "" {
				c.modelError = ""
			}
			if msg.SessionID != "" {
				a.noteChatSession(c, msg.SessionID)
			}
		}
		if msg.Subtype == "local_command_output" {
			a.appendAssistantFor(c, "local:"+msg.UUID, msg.Content)
		}
	case "assistant":
		if msg.Message == nil {
			return
		}
		c.orchWorking = true
		subagent := msg.subagent()
		blocks := decodeBlocks(msg.Message.Content)
		if len(msg.JijmImages) == 0 {
			imageText = ""
		}
		lastText := -1
		for i := range blocks {
			if blocks[i].Type == "text" {
				lastText = i
			}
		}
		for i, block := range blocks {
			switch block.Type {
			case "text":
				text := block.Text
				if imageText != "" && i == lastText {
					text = strings.TrimRight(text, "\n") + imageText
				}
				// A text block the stream already showed keeps its row, so
				// the complete message corrects the text in place instead of
				// adding a second, identical bubble.
				id := a.claimStreamRowFor(c, msg.Message.ID, msg.UUID, i)
				a.appendAssistantItemFor(c, id, text, subagent)
			case "tool_use":
				a.appendToolItemFor(c, block.ID, block.Name, block.Input, subagent)
			}
		}
	case "stream_event":
		a.applyStreamEventFor(c, msg)
	case "user":
		if msg.Message == nil {
			return
		}
		c.orchWorking = true
		if msg.IsCompactSummary {
			id := ""
			if msg.UUID != "" {
				id = "compact:" + msg.UUID
			}
			a.appendAssistantItemFor(c, id, contentText(msg.Message.Content), msg.subagent())
			a.mirrorActive(c)
			return
		}
		blocks := decodeBlocks(msg.Message.Content)
		results := 0
		for _, block := range blocks {
			if block.Type == "tool_result" {
				results++
			}
		}
		var structured json.RawMessage
		if results == 1 {
			structured = msg.ToolUseResult
		}
		for _, block := range blocks {
			if block.Type == "tool_result" {
				a.finishToolFor(c, block.ToolUseID, block.Content, block.IsError, structured)
			}
		}
	case "result":
		// The turn is over: nothing else claims the streaming rows.
		c.stream = nil
		c.orchWorking = false
		a.markChatUnread(c.meta.ID)
		a.logTurnUsage(c, msg)
		if msg.IsError {
			c.resultErrorShown = true
			a.appendOrchErrorFor(c, sdkErrorText(chatEngineID(c.meta), msg.Subtype, msg.Result, msg.Errors))
		} else {
			c.resultErrorShown = false
		}
	case "auth_status":
		if msg.Error != "" {
			a.appendNoticeFor(c, msg.Error, true)
		}
	}
	a.mirrorActive(c)
}

// applyEngineEventFor projects one typed model.ChatEvent directly onto c
// without round-tripping through synthetic Claude stream-json frames.
func (a *App) applyEngineEventFor(c *chatState, ev *model.ChatEvent, _ string) {
	if c == nil || ev == nil {
		return
	}
	switch ev.Kind {
	case model.TextDelta:
		if ev.Text == "" || ev.ReplyID == "" {
			return
		}
		c.orchWorking = true
		s := c.streamState()
		key := streamBlockKey(ev.ReplyID, 0)
		block := s.blocks[key]
		if block == nil {
			block = &streamBlock{id: fmt.Sprintf("as:%s:b0", ev.ReplyID), key: key}
			s.blocks[key] = block
			addStreamRow(s, ev.ReplyID, block.id)
		}
		block.text += ev.Text
		a.upsertStreamTextFor(c, block, ev.Subagent)
	case model.TextFlush:
		if ev.ReplyID == "" {
			return
		}
		c.orchWorking = true
		s := c.streamState()
		key := streamBlockKey(ev.ReplyID, 0)
		block := s.blocks[key]
		if block == nil {
			return
		}
		delete(s.blocks, key)
		delete(s.shown, block.id)
		a.appendAssistantItemFor(c, block.id, block.text, ev.Subagent)
		if strings.TrimSpace(block.text) != "" && block.saved != strings.TrimSpace(block.text) {
			if item, ok := c.chatItemByID(block.id); ok {
				block.savedAt, block.saved = time.Now(), item.Text
				a.persistChatText(c, item, item.Text)
			}
		}
	case model.TextFinal:
		c.orchWorking = true
		id := a.claimStreamRowFor(c, ev.ReplyID, "", 0)
		a.appendAssistantItemFor(c, id, ev.Text, ev.Subagent)
		if s := c.stream; s != nil {
			if block := s.blocks[streamBlockKey(ev.ReplyID, 0)]; block != nil {
				text := strings.TrimSpace(ev.Text)
				if text != "" && block.saved != text {
					if item, ok := c.chatItemByID(id); ok {
						block.savedAt, block.saved = time.Now(), text
						a.persistChatText(c, item, text)
					}
				}
			}
		}
	case model.ToolStart:
		c.orchWorking = true
		a.appendToolItemFor(c, ev.ToolID, ev.ToolName, ev.Data, ev.Subagent)
	case model.ToolEnd:
		c.orchWorking = true
		a.finishToolFor(c, ev.ToolID, ev.Data, ev.Status == model.Failed, ev.Structured)
	}
	a.mirrorActive(c)
}

// chatStream is a chat's partial-message state for the live turn
// (sidecar include_partial, SDK stream_event frames). It exists only while
// a turn streams: applySDKFor drops it on result.
type chatStream struct {
	// current maps a frame's parent_tool_use_id ("" for the main
	// conversation) to the API message id its newest message_start
	// announced. Only message_start carries the id, so every later block
	// frame of that message is attributed through this map.
	current map[string]string
	// blocks accumulates one text block's deltas, keyed message id + block
	// index. content_block_start resets the entry, so a replayed block
	// replaces its text instead of doubling it.
	blocks map[string]*streamBlock
	// rows holds the row ids streaming created for one message id, in the
	// order their blocks started. The complete message claims them in the
	// same order (claimStreamRowFor).
	rows map[string][]string
	// claimed is how many of rows the complete message already took.
	claimed map[string]int
	// applied remembers the row each complete text block already went to,
	// keyed SDK message uuid + block index. A replayed complete message
	// (same frame twice: a resumed reader, a repeated delivery) then updates
	// the same row instead of claiming the next one.
	applied map[string]string
	// live holds the row ids whose text is still streaming, until their
	// complete message claims them or the turn ends.
	live  map[string]bool
	shown map[string]string
}

// streamBlock is one text block being streamed into one row.
type streamBlock struct {
	id           string
	key          string
	text         string
	flushPending bool
	// savedAt is when the row's text last reached the document and saved is
	// the text that reached it. Deltas update the screen every time but the
	// document only every streamPersistInterval; the block's stop flushes
	// whatever the last delta left unwritten.
	savedAt time.Time
	saved   string
	shownAt time.Time
}

// streamPersistInterval bounds how often a streaming block rewrites its
// chat document. A token is not a transaction: 200ms keeps a resume's
// transcript close to the screen without a document write per delta, and
// the block's stop and the complete message flush the rest.
const streamPersistInterval = 200 * time.Millisecond

const (
	streamShowInterval  = 120 * time.Millisecond
	streamShowThreshold = 1024
)

// streamState returns this chat's streaming state, creating it lazily.
func (c *chatState) streamState() *chatStream {
	if c.stream == nil {
		c.stream = &chatStream{
			current: map[string]string{},
			blocks:  map[string]*streamBlock{},
			rows:    map[string][]string{},
			claimed: map[string]int{},
			applied: map[string]string{},
			live:    map[string]bool{},
			shown:   map[string]string{},
		}
	}
	return c.stream
}

// streamBlockKey names one block of one API message.
func streamBlockKey(messageID string, index int) string {
	return fmt.Sprintf("%s:%d", messageID, index)
}

// addStreamRow records the row one block of one API message streams into, at
// most once per row id. A reconnect replays content_block_start for a block
// the projection already has; appending the id again would make a later block
// claim this row and overwrite it. Rows stay sorted by block index so the
// complete message claims them in content order.
func addStreamRow(s *chatStream, messageID, id string) {
	if s.live == nil {
		s.live = map[string]bool{}
	}
	s.live[id] = true
	rows := s.rows[messageID]
	for _, existing := range rows {
		if existing == id {
			return
		}
	}
	rows = append(rows, id)
	slices.SortStableFunc(rows, func(x, y string) int {
		return cmp.Compare(streamBlockIndex(x), streamBlockIndex(y))
	})
	s.rows[messageID] = rows
}

// streamBlockIndex reads the block index out of a stream row id. Ids are built
// as as:<message>:b<index>; an id in another shape sorts last.
func streamBlockIndex(id string) int {
	at := strings.LastIndex(id, ":b")
	if at < 0 {
		return int(^uint(0) >> 1)
	}
	n, err := strconv.Atoi(id[at+2:])
	if err != nil {
		return int(^uint(0) >> 1)
	}
	return n
}

// applyStreamEventFor projects one partial-message frame: the assistant text
// already grows its row while the model is writing it, and the complete
// assistant message that follows corrects the same row (claimStreamRowFor).
// Only text deltas are projected; thinking, tool-input and signature deltas
// arrive with the complete message anyway.
func (a *App) applyStreamEventFor(c *chatState, msg sdkMessage) {
	ev := msg.Event
	if ev == nil {
		return
	}
	parent := msg.ParentToolUseID
	s := c.streamState()
	switch ev.Type {
	case "message_start":
		if ev.Message == nil || ev.Message.ID == "" {
			return
		}
		s.current[parent] = ev.Message.ID
	case "content_block_start":
		if ev.ContentBlock == nil || ev.ContentBlock.Type != "text" {
			return
		}
		messageID := s.current[parent]
		if messageID == "" {
			return
		}
		key := streamBlockKey(messageID, ev.Index)
		block := &streamBlock{id: fmt.Sprintf("as:%s:b%d", messageID, ev.Index), key: key}
		s.blocks[key] = block
		// A text row appears with its first text, never empty. A replay
		// of this block must not add the row twice: the complete message
		// claims rows in block order, so a duplicate would make a later
		// block overwrite this row.
		addStreamRow(s, messageID, block.id)
	case "content_block_delta":
		if ev.Delta == nil || ev.Delta.Type != "text_delta" || ev.Delta.Text == "" {
			return
		}
		messageID := s.current[parent]
		if messageID == "" {
			return
		}
		key := streamBlockKey(messageID, ev.Index)
		block := s.blocks[key]
		if block == nil {
			// A frame stream that lost its content_block_start (a
			// reconnected reader, or a producer that skips it) still
			// streams into one row per block index.
			block = &streamBlock{id: fmt.Sprintf("as:%s:b%d", messageID, ev.Index), key: key}
			s.blocks[key] = block
			addStreamRow(s, messageID, block.id)
		}
		block.text += ev.Delta.Text
		a.upsertStreamTextFor(c, block, msg.subagent())
	case "content_block_stop":
		messageID := s.current[parent]
		if messageID == "" {
			return
		}
		key := streamBlockKey(messageID, ev.Index)
		block := s.blocks[key]
		if block == nil {
			return
		}
		delete(s.blocks, key)
		delete(s.shown, block.id)
		// One real update per block: the whole text, its file references,
		// and the document text the throttled deltas left behind.
		a.appendAssistantItemFor(c, block.id, block.text, msg.subagent())
		if strings.TrimSpace(block.text) != "" && block.saved != strings.TrimSpace(block.text) {
			if item, ok := c.chatItemByID(block.id); ok {
				block.savedAt, block.saved = time.Now(), item.Text
				a.persistChatText(c, item, item.Text)
			}
		}
	case "message_stop":
		delete(s.current, parent)
	}
}

// upsertStreamTextFor writes a growing text block into its row. It skips the
// file-reference scan and the document write on most deltas: both are turned
// into one update at the block's stop, so a token costs a string rebuild and
// a redraw instead of a document read and write.
func (a *App) upsertStreamTextFor(c *chatState, block *streamBlock, subagent bool) {
	text := strings.TrimSpace(block.text)
	if text == "" {
		return
	}
	now := time.Now()
	save := block.savedAt.IsZero() || now.Sub(block.savedAt) >= streamPersistInterval
	show := len(text) <= streamShowThreshold || block.shownAt.IsZero() || now.Sub(block.shownAt) >= streamShowInterval
	if show {
		block.shownAt = now
		if s := c.stream; s != nil {
			if s.shown == nil {
				s.shown = map[string]string{}
			}
			s.shown[block.id] = text
		}
	} else if s := c.stream; s != nil {
		a.scheduleStreamShow(c, s, block)
	}
	for i := range c.items {
		if c.items[i].ID != block.id || c.items[i].Kind != ChatAssistant {
			continue
		}
		c.items[i].Text = text
		// An id is one block, so a row never changes origin.
		c.items[i].Subagent = c.items[i].Subagent || subagent
		c.touchItems()
		a.mirrorActive(c)
		if save {
			block.savedAt, block.saved = now, text
			a.persistChatText(c, c.items[i], text)
		}
		return
	}
	a.appendChatItem(c, ChatItem{ID: block.id, Kind: ChatAssistant, Text: text, Subagent: subagent, ReplyTo: a.activeReplyTo(c)})
	block.savedAt, block.saved = now, text
	a.mirrorActive(c)
}

func (a *App) scheduleStreamShow(c *chatState, s *chatStream, block *streamBlock) {
	if block.flushPending {
		return
	}
	block.flushPending = true
	wait := streamShowInterval - time.Since(block.shownAt)
	if wait < 0 {
		wait = 0
	}
	time.AfterFunc(wait, func() {
		a.submit(func() {
			if c.stream != s || s.blocks[block.key] != block {
				return
			}
			block.flushPending = false
			text := strings.TrimSpace(block.text)
			if text == "" || s.shown[block.id] == text {
				return
			}
			if s.shown == nil {
				s.shown = map[string]string{}
			}
			block.shownAt = time.Now()
			s.shown[block.id] = text
			c.touchItems()
			a.mirrorActive(c)
		})
	})
}

// chatItemByID returns one row of this chat, by row id.
func (c *chatState) chatItemByID(id string) (ChatItem, bool) {
	for i := range c.items {
		if c.items[i].ID == id {
			return c.items[i], true
		}
	}
	return ChatItem{}, false
}

// claimStreamRowFor returns the row a complete assistant message's text block
// belongs to: the row its stream already showed, or the message-uuid id when
// streaming is off or produced no row for it. Rows and complete blocks are
// both in block order, so a message with several text blocks keeps each in
// its own row.
func (a *App) claimStreamRowFor(c *chatState, messageID, uuid string, contentIndex int) string {
	fallback := fmt.Sprintf("as:%s:%d", uuid, contentIndex)
	if messageID == "" {
		return fallback
	}
	s := c.streamState()
	frame := fmt.Sprintf("%s:%d", uuid, contentIndex)
	if id, ok := s.applied[frame]; ok {
		delete(s.live, id)
		delete(s.shown, id)
		return id
	}
	claim := func(id string) string {
		if uuid != "" {
			s.applied[frame] = id
		}
		delete(s.live, id)
		delete(s.shown, id)
		return id
	}
	rows := s.rows[messageID]
	if len(rows) == 0 {
		// The stream is not in memory (the feature is off, or the app
		// restarted mid-turn and the rows came back from the document):
		// the message's existing rows are still the right targets.
		rows = streamRowIDs(c.items, messageID)
		if len(rows) == 0 {
			return claim(fallback)
		}
		s.rows[messageID] = rows
	}
	at := s.claimed[messageID]
	if at >= len(rows) {
		return claim(fallback)
	}
	s.claimed[messageID] = at + 1
	return claim(rows[at])
}

// streamRowIDs lists the rows a stream created for one API message, in the
// order of their block indexes. It repairs the mapping after a restart, when
// the in-memory stream state is gone but the rows are in the document.
func streamRowIDs(items []ChatItem, messageID string) []string {
	prefix := "as:" + messageID + ":b"
	type row struct {
		id    string
		index int
	}
	var found []row
	for _, item := range items {
		if item.Kind != ChatAssistant || !strings.HasPrefix(item.ID, prefix) {
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(item.ID, prefix))
		if err != nil {
			continue
		}
		found = append(found, row{id: item.ID, index: index})
	}
	slices.SortFunc(found, func(x, y row) int { return cmp.Compare(x.index, y.index) })
	out := make([]string, 0, len(found))
	for _, r := range found {
		out = append(out, r.id)
	}
	return out
}

// appendAssistant adds or replaces one assistant text block. The id is
// the SDK message uuid plus the block index, so a replayed message
// updates its row instead of duplicating it.
func (a *App) appendAssistant(id, text string) {
	if c := a.active(); c != nil {
		a.appendAssistantFor(c, id, text)
	}
}

func (a *App) appendAssistantFor(c *chatState, id, text string) {
	a.appendAssistantItemFor(c, id, text, false)
}

func (a *App) activeReplyTo(c *chatState) string {
	if a == nil || c == nil {
		return ""
	}
	if active := a.chatExec.Active[c.meta.ID]; active != nil && active.ItemID != "" {
		return active.ItemID
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		if c.items[i].Kind == ChatUser && c.items[i].DocID != "" {
			return c.items[i].DocID
		}
	}
	return ""
}

// appendAssistantItemFor is appendAssistantFor with the row's origin: a
// subagent's narration is kept and tagged, never dropped.
func (a *App) appendAssistantItemFor(c *chatState, id, text string, subagent bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if id == "" {
		c.seq++
		id = fmt.Sprintf("as:%d", c.seq)
	}
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatAssistant {
			files := chatAssistantFiles(c, text)
			textChanged := c.items[i].Text != text
			filesChanged := !sameChatFileRefs(c.items[i].Files, files)
			c.items[i].Text = text
			c.items[i].Files = files
			// An id is the SDK message uuid plus its block index, so a row
			// never changes origin. Keeping the mark is harmless and makes a
			// duplicate subagent frame stay hidden.
			c.items[i].Subagent = c.items[i].Subagent || subagent
			if textChanged {
				a.persistChatText(c, c.items[i], text)
			}
			if filesChanged {
				a.persistChatFields(c, c.items[i], map[string]any{
					"files": chatFilesFieldValue(files),
				})
			}
			c.touchItems()
			a.mirrorActive(c)
			return
		}
	}
	a.appendChatItem(c, ChatItem{ID: id, Kind: ChatAssistant, Text: text, Subagent: subagent, ReplyTo: a.activeReplyTo(c)})
}

func (a *App) appendTool(id, name string, input json.RawMessage) {
	if c := a.active(); c != nil {
		a.appendToolFor(c, id, name, input)
	}
}

func (a *App) appendToolFor(c *chatState, id, name string, input json.RawMessage) {
	a.appendToolItemFor(c, id, name, input, false)
}

// appendToolItemFor is appendToolFor with the row's origin. A subagent's
// tool call is kept and tagged so the view can leave it out.
func (a *App) appendToolItemFor(c *chatState, id, name string, input json.RawMessage, subagent bool) {
	if name == "" {
		name = "tool"
	}
	if id == "" {
		c.seq++
		id = fmt.Sprintf("%d", c.seq)
	}
	itemID := "tool:" + id
	for i := range c.items {
		if c.items[i].ID == itemID {
			c.items[i].Subagent = c.items[i].Subagent || subagent
			return
		}
	}
	a.appendChatItem(c, ChatItem{
		ID:         itemID,
		Kind:       ChatTool,
		ToolName:   name,
		ToolDetail: toolCommand(name, input),
		ToolInput:  input,
		Files:      chatToolFiles(name, input),
		Subagent:   subagent,
		ReplyTo:    a.activeReplyTo(c),
	})
}

// finishTool attaches the tool_result to the activity line that started
// it. The full result stays in the SDK transcript; the row keeps a short
// summary for its tooltip.
func (a *App) finishTool(toolUseID string, content json.RawMessage, isErr bool) {
	if c := a.active(); c != nil {
		a.finishToolFor(c, toolUseID, content, isErr)
	}
}

func (a *App) finishToolFor(c *chatState, toolUseID string, content json.RawMessage, isErr bool, result ...json.RawMessage) {
	if toolUseID == "" {
		return
	}
	itemID := "tool:" + toolUseID
	for i := range c.items {
		if c.items[i].ID != itemID {
			continue
		}
		ok := !isErr
		summary := truncate(stripANSI(contentText(content)), 2000)
		finished := time.Now()
		c.items[i].ToolDone = true
		c.items[i].ToolOK = ok
		c.items[i].ToolEnd = finished
		c.items[i].ToolSummary = summary
		var structured json.RawMessage
		if len(result) == 1 {
			structured = result[0]
		}
		updateChatToolFiles(&c.items[i], content, structured)
		// One batch for the whole completion: the row settles with a single
		// document write instead of one per field.
		a.persistChatFields(c, c.items[i], map[string]any{
			"tool_done":    true,
			"tool_ok":      ok,
			"tool_unknown": false,
			"tool_summary": summary,
			"tool_end_ms":  finished.UnixMilli(),
			"files":        chatFilesFieldValue(c.items[i].Files),
		})
		c.touchItems()
		a.mirrorActive(c)
		return
	}
}

// settleUnknownToolsFor marks any in-flight tool rows as ToolUnknown when
// their sidecar exits or is replaced, because their tool_result can never
// arrive. Otherwise the row stays spinning forever.
func (a *App) settleUnknownToolsFor(c *chatState) {
	if c == nil {
		return
	}
	changed := false
	for i := range c.items {
		if c.items[i].Kind != ChatTool || c.items[i].ToolDone || c.items[i].ToolUnknown {
			continue
		}
		c.items[i].ToolUnknown = true
		a.persistChatFields(c, c.items[i], map[string]any{
			"tool_unknown": true,
		})
		changed = true
	}
	if changed {
		c.touchItems()
	}
}

func (a *App) appendNotice(text string, isErr bool) {
	if c := a.active(); c != nil {
		a.appendNoticeFor(c, text, isErr)
	}
}

func (a *App) appendNoticeFor(c *chatState, text string, isErr bool) {
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	c.seq++
	a.appendChatItem(c, ChatItem{
		ID:    fmt.Sprintf("notice:%d", c.seq),
		Kind:  ChatNotice,
		Text:  truncate(text, 4000),
		IsErr: isErr,
	})
}

// logTurnUsage appends one grep-able line per result frame to the sidecar log.
// It is pure observation: a missing usage block or an unwritable log never
// affects the turn.
func (a *App) logTurnUsage(c *chatState, msg sdkMessage) {
	if c == nil || msg.Usage == nil || a.orchLog == nil {
		return
	}
	u := msg.Usage
	line := fmt.Sprintf(
		"turn-usage chat=%s gen=%d in=%d out=%d cache_read=%d cache_write=%d num_turns=%d cost_usd=%.4f\n",
		c.meta.ID, c.generation, u.InputTokens, u.OutputTokens,
		u.CacheReadTokens, u.CacheCreationTokens, msg.NumTurns, msg.TotalCostUSD)
	_, _ = a.orchLog.Write([]byte(line))
}

// appendOrchErrorFor adds one orchestrator error row. Two frames describe
// the same failure (the result event and the turn_end summary), so an
// identical row right after another error is dropped.
func (a *App) appendOrchErrorFor(c *chatState, text string) {
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	text = truncate(text, 4000)
	if n := len(c.items); n > 0 {
		last := c.items[n-1]
		if last.Kind == ChatNotice && last.IsErr && last.Text == text {
			return
		}
	}
	c.seq++
	a.appendChatItem(c, ChatItem{
		ID:    fmt.Sprintf("notice:%d", c.seq),
		Kind:  ChatNotice,
		Text:  text,
		IsErr: true,
	})
}

// sdkErrorText is the row an SDK error result shows: the subtype always
// appears, and the result text and errors carry the SDK's own words. An
// error with no text still leaves a visible subtype instead of nothing.
func sdkErrorText(engine chatengine.ID, subtype, result string, errs []string) string {
	label := engine.ErrorLabel() + " 错误"
	var parts []string
	for _, s := range append([]string{result}, errs...) {
		if s = strings.TrimSpace(stripANSI(s)); s != "" {
			parts = append(parts, s)
		}
	}
	body := strings.Join(parts, "\n")
	switch {
	case subtype == "" && body == "":
		return label
	case subtype == "":
		return body
	case body == "":
		return label + "：" + subtype
	default:
		return label + "：" + subtype + "\n" + body
	}
}

// stopOrchestrator interrupts the active chat's current turn; the
// session, and every worker it started, stays alive
// (docs/architecture.md 5.3).
func (a *App) stopOrchestrator() {
	c := a.active()
	if c == nil {
		return
	}
	// The session owns where the turn lives: a local sidecar or the chat's
	// host. Every worker either one started stays alive.
	a.chatSessionFor(c).Interrupt()
}

// interruptChatTurn interrupts one local chat's current turn on the UI
// thread; it only marks the turn as acting and starts the interrupt in the
// background. The sidecar, and every worker it started, stays alive
// (docs/architecture.md 5.3).
func (a *App) interruptChatTurn(c *chatState) {
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
	if c.orch == nil || c.orchActing {
		return
	}
	a.disarmTurnWatchdog(c)
	session := c.orch
	gen := c.generation
	c.orchActing = true
	a.mirrorActive(c)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := session.Interrupt(ctx)
		a.submit(func() { a.finishInterrupt(c, gen, err) })
	}()
}

// finishInterrupt clears the acting flag of the interrupt it started. A
// generation bump means the chat was restarted meanwhile (which also
// cleared the flag) or closed, so the late result belongs to nobody.
func (a *App) finishInterrupt(c *chatState, gen int, err error) {
	if c.generation != gen {
		return
	}
	c.orchActing = false
	a.mirrorActive(c)
	if err != nil {
		a.notify("中断失败："+err.Error(), true)
	}
}

// sdkMessage is the subset of SDKMessage the chat maps. Unknown fields
// are ignored; the sidecar remains the source of truth.
type sdkMessage struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	UUID             string          `json:"uuid"`
	SessionID        string          `json:"session_id"`
	Message          *sdkMessageBody `json:"message"`
	ToolUseResult    json.RawMessage `json:"tool_use_result"`
	Result           string          `json:"result"`
	Errors           []string        `json:"errors"`
	IsError          bool            `json:"is_error"`
	Error            string          `json:"error"`
	Content          string          `json:"content"`
	Model            string          `json:"model"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	// ParentToolUseID is non-null on a frame a subagent produced inside the
	// Task/Agent call with that tool_use id. The SDK's own message type
	// documents it; the main conversation leaves it null.
	ParentToolUseID string `json:"parent_tool_use_id"`
	// IsSidechain is the session transcript's spelling of the same fact.
	// The SDK message type does not require it, but keeping it costs nothing
	// and hides a subagent frame if a CLI build forwards it anyway.
	IsSidechain bool `json:"isSidechain"`
	// Usage is the result frame main-loop token counts for one turn. The
	// cache counters exist only here, which is why the app parses usage at
	// all (logTurnUsage).
	Usage *sdkUsage `json:"usage"`
	// ModelUsage is the session per-model total; unlike Usage it also
	// covers subagent and internal calls the main loop excludes.
	ModelUsage map[string]sdkUsage `json:"modelUsage"`
	// NumTurns and TotalCostUSD are the frame own turn and cost telemetry.
	NumTurns     int     `json:"num_turns"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	// Event is the one raw Messages API event a stream_event frame carries
	// (sidecar include_partial). Only its message id, block index, block
	// type and text delta are projected.
	Event      *sdkStreamEvent `json:"event"`
	JijmImages []string        `json:"jijm_images"`
}

// sdkUsage is the subset of a Messages API usage block the app logs. The
// cache counters tell whether a turn reused the prompt prefix or paid for it
// again.
type sdkUsage struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
}

// sdkStreamEvent is the subset of a raw stream event the projection reads.
type sdkStreamEvent struct {
	Type         string          `json:"type"`
	Index        int             `json:"index"`
	Message      *sdkMessageBody `json:"message"`
	ContentBlock *sdkBlock       `json:"content_block"`
	Delta        *sdkStreamDelta `json:"delta"`
}

// sdkStreamDelta is one content_block_delta's payload. A text block sends
// text_delta; thinking and tool-input blocks send their own kinds, which the
// complete assistant message already carries.
type sdkStreamDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// subagent reports whether a frame belongs to a subagent's own conversation
// rather than the chat the person is reading.
func (m sdkMessage) subagent() bool {
	return m.IsSidechain || strings.TrimSpace(m.ParentToolUseID) != ""
}

type sdkMessageBody struct {
	// ID is the Messages API message id (msg_...). A stream_event's
	// message_start and the complete assistant messages of that response
	// share it, which is how a streamed row and its final text meet.
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type sdkBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func decodeBlocks(raw json.RawMessage) []sdkBlock {
	var blocks []sdkBlock
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}

// contentText reads a tool_result content, which is either a string or
// an array of text blocks.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []string
	for _, block := range decodeBlocks(raw) {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// toolCommand is the line the human needs: the actual command for Bash,
// compact JSON for anything else.
func toolCommand(name string, input json.RawMessage) string {
	if name == "Bash" {
		var v struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &v) == nil && strings.TrimSpace(v.Command) != "" {
			return truncate(v.Command, 400)
		}
	}
	var buf bytes.Buffer
	if json.Compact(&buf, input) == nil && buf.Len() > 0 {
		return truncate(buf.String(), 300)
	}
	return name
}

func truncate(s string, limit int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

// sidecarLog is the file the sidecars write their stderr to. Opening is
// lazy so a test with a stubbed sidecar never touches the log directory;
// the first real write (or "open logs") creates it.
type sidecarLog struct {
	mu   sync.Mutex
	file *os.File
	path string
}

func (l *sidecarLog) Write(p []byte) (int, error) {
	if l == nil {
		return len(p), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		l.file, l.path = openSidecarLog()
	}
	if l.file == nil {
		// A log failure must never break the orchestrator.
		return len(p), nil
	}
	return l.file.Write(p)
}

// Ensure opens the file without writing and returns its path.
func (l *sidecarLog) Ensure() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		l.file, l.path = openSidecarLog()
	}
	return l.path
}

func (l *sidecarLog) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// openSidecarLog resolves the log directory (platform.LogDir, or the user
// cache as a fallback) and appends to sidecar.log.
func openSidecarLog() (*os.File, string) {
	dir := strings.TrimSpace(os.Getenv("JIJM_LOG_DIR"))
	if dir == "" {
		var err error
		if dir, err = platform.LogDir("jijm"); err != nil {
			dir = ""
		}
	}
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, ""
		}
		dir = filepath.Join(cache, "jijm", "logs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, ""
	}
	path := filepath.Join(dir, "sidecar.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, ""
	}
	return f, path
}

// openOrchestratorLog opens the sidecar log from an error row. The open
// runs off the UI thread; a missing file is reported as a toast.
func (a *App) openOrchestratorLog() {
	path := ""
	if a.orchLog != nil {
		path = a.orchLog.Ensure()
	}
	if path == "" {
		a.notify("日志文件不可用", true)
		return
	}
	go func() { _ = openLocalPath(path) }()
}

// openLocalPath opens one file with the system's default application.
var openLocalPath = platform.OpenPath

// settingsState is the only thing jijm persists (docs/architecture.md
// 8.3): the last Claude session id as a fallback, the run the window
// followed, the active chat, the window's size, the Browser tabs and their
// active index, and the preferences from the settings modal (model, theme,
// notifications and the hc, Node and sidecar paths). An old file with just
// session_id loads with the other fields at their defaults.
type settingsState struct {
	SessionID       string          `json:"session_id,omitempty"`
	SelectedRun     string          `json:"selected_run,omitempty"`
	SelectedProject string          `json:"selected_project,omitempty"`
	ActiveChat      string          `json:"active_chat,omitempty"`
	Window          *settingsWindow `json:"window,omitempty"`

	// Model is the SDK model id sent to a new sidecar; empty means the
	// CLI's configured model.
	Model string `json:"model,omitempty"`
	// Theme is "light" or "dark"; empty follows the system.
	Theme string          `json:"theme,omitempty"`
	Fonts fontPreferences `json:"fonts,omitempty"`
	// Sizes are each text category's offset from its standard size. A
	// missing or zero field is Standard.
	Sizes textSizePreferences `json:"sizes,omitempty"`
	// HCPath is an explicit hc executable; empty means autodetect.
	HCPath string `json:"hc_path,omitempty"`
	// ClaudePath is an explicit local claude CLI executable; empty means
	// autodetect. A change takes effect after a restart.
	ClaudePath string `json:"claude_path,omitempty"`
	// Notifications is nil when the setting was never written, which
	// means on.
	Notifications *bool `json:"notifications,omitempty"`
	// GitHubReposDir is the folder whose immediate subdirectories are
	// scanned for .git checkouts. Empty means ~/Develop.
	GitHubReposDir string `json:"github_repos_dir,omitempty"`
	// GitHubPath is an explicit gh executable; empty means autodetect.
	GitHubPath string `json:"github_path,omitempty"`
	// GitHubRecent is the repository picker's recent paths, newest first.
	GitHubRecent []string `json:"github_recent,omitempty"`
	// GitHubChatRepo maps a chat id to the repository it last showed.
	GitHubChatRepo map[string]string `json:"github_chat_repo,omitempty"`
	// UnreadChats names chats whose latest turn ended while this machine was
	// not showing them.
	UnreadChats map[string]bool `json:"unread_chats,omitempty"`

	// TerminalNames remembers a personal terminal's display name. hc has no
	// call that updates a terminal's labels, so a rename lives on this
	// machine, keyed by hc address. The label it was renamed from is kept as
	// the guard: hc reuses addresses, and a record whose label no longer
	// matches the terminal belongs to a different one.
	TerminalNames map[string]settingsTerminalName `json:"terminal_names,omitempty"`

	// Bark is the phone push configuration; nil means not configured.
	Bark *bark.Config `json:"bark,omitempty"`
}

// settingsTerminalName is one persisted terminal rename.
type settingsTerminalName struct {
	Label string `json:"label,omitempty"`
	Name  string `json:"name,omitempty"`
}

// notificationsEnabled is the default for a file that predates the
// switch: a missing field is on.
func (s settingsState) notificationsEnabled() bool {
	return s.Notifications == nil || *s.Notifications
}

// themePreference is the settings modal's choice, "system" when unset.
func (s settingsState) themePreference() string {
	if s.Theme == "" {
		return "system"
	}
	return s.Theme
}

type settingsWindow struct {
	W int `json:"w"`
	H int `json:"h"`
}

// restoreSettings applies the saved run, chat, project and window size.
// Start calls it with the file it read; the run is waited for until a
// snapshot lists it, and the chat id is resolved when jijm.chats arrives.
func (a *App) restoreSettings(s settingsState) {
	if s.SelectedRun != "" {
		a.pendingSelect = s.SelectedRun
		a.restoringSelection = true
		a.savedSelection = s.SelectedRun
	}
	if s.SelectedProject != "" {
		a.selectedProjectID = s.SelectedProject
		// Keep the legacy project with the startup chat if the person
		// selects another project before the chat document arrives.
		if initial := a.chatByID(a.startupChatID); initial.isPlaceholderChat() && initial.meta.ProjectID == "" {
			initial.meta.ProjectID = s.SelectedProject
		}
	}
	if s.ActiveChat != "" {
		a.restoreChatID = s.ActiveChat
	}
	if s.SessionID != "" {
		a.restoreSessionID = s.SessionID
		a.sessionID = s.SessionID
	}
	if s.Window == nil || a.win == nil {
		return
	}
	if s.Window.W > 0 && s.Window.H > 0 {
		a.win.SetSize(s.Window.W, s.Window.H)
	}
}

// readSettings reads the file and reports a parse failure, so the caller
// can fall back to defaults and tell the person. A missing file is not an
// error: a first run has no settings yet.
func readSettings() (settingsState, error) {
	var s settingsState
	path := settingsPath()
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return settingsState{}, err
	}
	return s, nil
}

func loadSettings() settingsState {
	s, _ := readSettings()
	return s
}

// saveSettings writes atomically so a crash mid-write cannot leave a
// broken settings file.
func saveSettings(s settingsState) error {
	path := settingsPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

var (
	settingsMu      sync.Mutex
	settingsStarted sync.Once
	settingsPending sync.WaitGroup
	settingsUpdates = make(chan func(*settingsState), 64)
)

// queueSettings patches the settings file in the background. One writer
// goroutine applies patches in the order they were queued, so a later
// selection cannot be overwritten by an earlier save. Callers only hand
// over plain data, never *ui.Context or ui.Element.
func queueSettings(patch func(*settingsState)) {
	settingsStarted.Do(func() { go writeSettings() })
	settingsPending.Add(1)
	settingsUpdates <- patch
}

func writeSettings() {
	for patch := range settingsUpdates {
		settingsMu.Lock()
		s := loadSettings()
		patch(&s)
		_ = saveSettings(s)
		settingsMu.Unlock()
		settingsPending.Done()
	}
}

// waitSettings blocks until the queued writes finish. Tests use it before
// removing their temporary config directory; the app never waits.
func waitSettings() {
	settingsPending.Wait()
}
