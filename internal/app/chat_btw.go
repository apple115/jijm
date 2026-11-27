package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

const (
	remoteBtwUnsupported = "远程主机版本过旧，请升级 host 后使用 /btw"
	btwBuiltinName       = "btw"
	btwBuiltinDesc       = "临时旁白：基于当前上下文提问，不污染主对话"
)

// btwIdleTimeout closes an idle forked /btw Claude process after 15 minutes
// while keeping the visible Q&A turns on screen until the card is closed.
// Replaced by tests to verify idle cleanup without sleeping.
var btwIdleTimeout = 15 * time.Minute

// chatBtwTurn is one question/answer pair inside a chat's ephemeral /btw card.
type chatBtwTurn struct {
	ID        string
	Question  string
	Answer    string
	Tools     []string
	Working   bool
	Error     string
	Collapsed bool
	// streamed marks whether Answer already received live text_delta chunks
	// for the current assistant message so a final assistant frame does not
	// duplicate them.
	streamed bool
}

// chatBtwState is one chat's in-memory ephemeral /btw side session.
// It is never persisted to localDocs or Claude session files.
type chatBtwState struct {
	open       bool
	working    bool
	err        string
	version    uint64
	turns      []chatBtwTurn
	orch       engineSession
	generation int
	idleTimer  *time.Timer
	seq        int

	// UI presentation state (L1: resizable height + expand toggle + scroll).
	expanded bool
	height   float32
	dragBase float32
	chatBtwViewState
}

// parseBtwCommand checks whether a composer submission invokes /btw.
// Matches "/btw <question>" or "/btw\n<question>".
func parseBtwCommand(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/btw") {
		return "", false
	}
	rest := trimmed[len("/btw"):]
	if rest == "" {
		return "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// withBuiltinBtwCommand ensures /btw is advertised in the slash command
// palette without duplicating it if already present.
func withBuiltinBtwCommand(cmds []claude.SlashCommand) []claude.SlashCommand {
	for _, cmd := range cmds {
		if strings.EqualFold(strings.TrimPrefix(cmd.Name, "/"), btwBuiltinName) {
			return cmds
		}
	}
	out := make([]claude.SlashCommand, 0, len(cmds)+1)
	out = append(out, claude.SlashCommand{
		Name:         btwBuiltinName,
		Description:  btwBuiltinDesc,
		ArgumentHint: "<问题>",
		Builtin:      true,
	})
	out = append(out, cmds...)
	return out
}

// sendBtw dispatches a /btw question or follow-up for chat c, whether local or
// hosted on a paired remote machine.
func (a *App) sendBtw(c *chatState, text string) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.chatIsRemote(c) {
		a.remoteSendBtw(c, text)
		return
	}
	a.localSendBtw(c, text)
}

func (a *App) interruptBtw(c *chatState) {
	if c == nil || !c.btw.open {
		return
	}
	if a.chatIsRemote(c) {
		a.remoteInterruptBtw(c)
		return
	}
	a.localInterruptBtw(c)
}

func (a *App) closeBtw(c *chatState) {
	if c == nil || !c.btw.open {
		return
	}
	if a.chatIsRemote(c) {
		a.remoteCloseBtw(c)
		return
	}
	a.localCloseBtw(c)
}

// handleBtwEscape implements layered Esc inside the composer when /btw is open:
// while generating, Esc interrupts the in-flight turn; once idle, Esc closes
// the floating card and returns the composer to the main conversation.
func (a *App) handleBtwEscape(c *chatState) bool {
	if c == nil || !c.btw.open {
		return false
	}
	if c.btw.working {
		a.interruptBtw(c)
		return true
	}
	a.closeBtw(c)
	c.composer.restoreFocus = true
	return true
}

// insertBtwIntoComposer copies the latest /btw conclusion into the main
// composer draft as a quote block and closes the /btw card without sending.
func (a *App) insertBtwIntoComposer(c *chatState) {
	if c == nil || len(c.btw.turns) == 0 {
		return
	}
	last := c.btw.turns[len(c.btw.turns)-1]
	var b strings.Builder
	b.WriteString("（来自 /btw 旁白）\n")
	if q := strings.TrimSpace(last.Question); q != "" {
		b.WriteString("问：")
		b.WriteString(q)
		b.WriteString("\n")
	}
	if ans := strings.TrimSpace(last.Answer); ans != "" {
		b.WriteString("答：")
		b.WriteString(ans)
	}
	quote := strings.TrimSpace(b.String())
	if quote != "" {
		if existing := strings.TrimSpace(a.draft); existing != "" {
			a.draft = existing + "\n\n" + quote
		} else {
			a.draft = quote + "\n\n"
		}
		if c.meta.ID == a.activeChatID {
			c.draft = a.draft
		}
	}
	a.closeBtw(c)
	c.composer.restoreFocus = true
}

// localSendBtw runs or continues the ephemeral forked Claude sidecar on this
// host for chat c.
func (a *App) localSendBtw(c *chatState, text string) {
	if c == nil || a.stopping {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if c.btw.working {
		a.notify("旁白还在回复中，请稍候或按 Esc 中断", true)
		return
	}

	// Auto-collapse previous turns (L1) so the latest answer gets full height.
	for i := range c.btw.turns {
		c.btw.turns[i].Collapsed = true
	}
	c.btw.seq++
	c.btw.open = true
	c.btw.working = true
	c.btw.err = ""
	c.btw.turns = append(c.btw.turns, chatBtwTurn{
		ID:       fmt.Sprintf("btw-%d", c.btw.seq),
		Question: text,
		Working:  true,
	})
	c.btw.version++
	a.stopBtwIdleTimer(c)
	a.publishBtwState()

	if c.btw.orch == nil {
		if err := a.startBtwSidecar(c); err != nil {
			c.btw.working = false
			c.btw.err = err.Error()
			if n := len(c.btw.turns); n > 0 {
				c.btw.turns[n-1].Working = false
				c.btw.turns[n-1].Error = err.Error()
			}
			c.btw.version++
			a.publishBtwState()
			return
		}
	}

	sess := c.btw.orch
	gen := c.btw.generation
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := sess.Turn(ctx, text)
		if err != nil {
			a.submit(func() {
				if c.btw.generation != gen || !c.btw.open {
					return
				}
				c.btw.working = false
				c.btw.err = err.Error()
				if n := len(c.btw.turns); n > 0 {
					c.btw.turns[n-1].Working = false
					c.btw.turns[n-1].Error = err.Error()
				}
				c.btw.version++
				a.publishBtwState()
			})
		}
	}()
}

func (a *App) startBtwSidecar(c *chatState) error {
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	var project *Project
	if p, ok := a.projectByID(c.meta.ProjectID); ok {
		project = &p
	}
	cwd := chatSidecarCwd(a.cwd, project, a.localDeviceID())
	if c.meta.LayerFSProject != "" {
		if c.layerFSCwd == "" {
			return errors.New("LayerFS 工作区尚未打开")
		}
		cwd = c.layerFSCwd
	}
	resume := strings.TrimSpace(c.meta.SessionID)
	opts := claude.Options{
		Cwd:                  cwd,
		Resume:               resume,
		ForkSession:          resume != "",
		NoSessionPersistence: true,
		Model:                strings.TrimSpace(c.meta.Model),
		Effort:               strings.TrimSpace(c.meta.Effort),
		PermissionMode:       strings.TrimSpace(c.meta.Mode),
		ChatID:               c.meta.ID + ":btw",
		ClaudePath:           a.cfg.ClaudePath,
	}
	sess, err := startSidecar(ctx, opts)
	if err != nil {
		return err
	}
	c.btw.generation++
	gen := c.btw.generation
	c.btw.orch = sess
	go a.readBtwEvents(c, sess, gen)
	return nil
}

func (a *App) readBtwEvents(c *chatState, sess engineSession, gen int) {
	for m := range sess.Events() {
		msg := m
		a.submit(func() {
			a.onBtwClaude(c, gen, msg)
		})
	}
	a.submit(func() {
		if c.btw.generation != gen {
			return
		}
		c.btw.orch = nil
		if c.btw.working {
			c.btw.working = false
			if n := len(c.btw.turns); n > 0 && c.btw.turns[n-1].Working {
				c.btw.turns[n-1].Working = false
			}
			c.btw.version++
			a.publishBtwState()
		}
	})
}

func (a *App) onBtwClaude(c *chatState, gen int, m claude.Message) {
	if c == nil || c.btw.generation != gen || !c.btw.open {
		return
	}
	n := len(c.btw.turns)
	switch m.Type {
	case "event":
		if n == 0 || len(m.Event) == 0 {
			return
		}
		var ev sdkMessage
		if err := json.Unmarshal(m.Event, &ev); err != nil {
			return
		}
		if ev.subagent() {
			return
		}
		turn := &c.btw.turns[n-1]
		changed := false
		switch ev.Type {
		case "stream_event":
			if ev.Event != nil {
				switch ev.Event.Type {
				case "content_block_delta":
					if ev.Event.Delta != nil && ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
						turn.Answer += ev.Event.Delta.Text
						turn.streamed = true
						changed = true
					}
				case "content_block_start":
					if ev.Event.ContentBlock != nil && ev.Event.ContentBlock.Type == "tool_use" && ev.Event.ContentBlock.Name != "" {
						appendBtwTool(turn, ev.Event.ContentBlock.Name)
						changed = true
					}
				}
			}
		case "assistant":
			if ev.Message != nil && len(ev.Message.Content) > 0 {
				var blocks []sdkBlock
				if err := json.Unmarshal(ev.Message.Content, &blocks); err == nil {
					var fullText strings.Builder
					for _, blk := range blocks {
						switch blk.Type {
						case "text":
							if blk.Text != "" {
								fullText.WriteString(blk.Text)
							}
						case "tool_use":
							if blk.Name != "" {
								appendBtwTool(turn, blk.Name)
								changed = true
							}
						}
					}
					if text := fullText.String(); text != "" && !turn.streamed {
						if turn.Answer != "" {
							turn.Answer += "\n\n"
						}
						turn.Answer += text
						changed = true
					}
				}
				turn.streamed = false
			}
		case "result":
			if ev.IsError && ev.Result != "" {
				turn.Error = ev.Result
				c.btw.err = ev.Result
				changed = true
			} else if ev.Result != "" && strings.TrimSpace(turn.Answer) == "" {
				turn.Answer = ev.Result
				changed = true
			}
		}
		if changed {
			c.btw.version++
			a.publishBtwState()
		}
	case "turn_end":
		c.btw.working = false
		if n > 0 {
			c.btw.turns[n-1].Working = false
			c.btw.turns[n-1].streamed = false
			if m.IsError && len(m.Errors) > 0 {
				msg := strings.Join(m.Errors, "; ")
				c.btw.turns[n-1].Error = msg
				c.btw.err = msg
			}
		}
		c.btw.version++
		a.armBtwIdleTimer(c, gen)
		a.publishBtwState()
	case "error":
		if strings.TrimSpace(m.Error) != "" {
			c.btw.err = m.Error
			if n > 0 {
				c.btw.turns[n-1].Error = m.Error
			}
			c.btw.version++
			a.publishBtwState()
		}
	case "closed":
		c.btw.orch = nil
		if c.btw.working {
			c.btw.working = false
			if n > 0 {
				c.btw.turns[n-1].Working = false
			}
			c.btw.version++
			a.publishBtwState()
		}
	}
}

func appendBtwTool(turn *chatBtwTurn, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, existing := range turn.Tools {
		if existing == name {
			return
		}
	}
	turn.Tools = append(turn.Tools, name)
}

func (a *App) localInterruptBtw(c *chatState) {
	if c == nil || !c.btw.working {
		return
	}
	sess := c.btw.orch
	c.btw.working = false
	if n := len(c.btw.turns); n > 0 {
		c.btw.turns[n-1].Working = false
	}
	c.btw.version++
	a.publishBtwState()
	if sess != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = sess.Interrupt(ctx)
		}()
	}
}

func (a *App) localCloseBtw(c *chatState) {
	if c == nil {
		return
	}
	a.stopBtwIdleTimer(c)
	sess := c.btw.orch
	c.btw.generation++
	c.btw.orch = nil
	c.btw.open = false
	c.btw.working = false
	c.btw.err = ""
	c.btw.turns = nil
	c.btw.expanded = false
	c.btw.version++
	a.publishBtwState()
	if sess != nil {
		go func() { _ = sess.Close() }()
	}
}

func (a *App) armBtwIdleTimer(c *chatState, gen int) {
	a.stopBtwIdleTimer(c)
	if btwIdleTimeout <= 0 {
		return
	}
	c.btw.idleTimer = time.AfterFunc(btwIdleTimeout, func() {
		a.submit(func() {
			if c.btw.generation != gen || c.btw.working || c.btw.orch == nil {
				return
			}
			// Recycle the idle CLI process while keeping the visible Q&A card.
			sess := c.btw.orch
			c.btw.generation++
			c.btw.orch = nil
			go func() { _ = sess.Close() }()
		})
	})
}

func (a *App) stopBtwIdleTimer(c *chatState) {
	if c != nil && c.btw.idleTimer != nil {
		c.btw.idleTimer.Stop()
		c.btw.idleTimer = nil
	}
}

func (a *App) closeAllBtwSessions() {
	for _, c := range a.chats {
		if c != nil && (c.btw.orch != nil || c.btw.open) {
			a.localCloseBtw(c)
		}
	}
}

func (a *App) publishBtwState() {
	a.mobileStateChanged()
}

// --- Host remote.ChatBtwBackend implementation ---

func (a *App) ChatBtwSnapshot(chatID string) (remote.ChatBtwState, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatBtwState{}, remote.ErrUnknownChat
	}
	turns := make([]remote.ChatBtwTurn, 0, len(c.btw.turns))
	for _, t := range c.btw.turns {
		turns = append(turns, remote.ChatBtwTurn{
			ID:       t.ID,
			Question: t.Question,
			Answer:   t.Answer,
			Tools:    append([]string(nil), t.Tools...),
			Working:  t.Working,
			Error:    t.Error,
		})
	}
	return remote.ChatBtwState{
		ChatID:  chatID,
		Version: c.btw.version,
		Open:    c.btw.open,
		Working: c.btw.working,
		Error:   c.btw.err,
		Turns:   turns,
	}, nil
}

func (a *App) SendChatBtw(chatID, text string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.localSendBtw(c, text)
	return nil
}

func (a *App) InterruptChatBtw(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.localInterruptBtw(c)
	return nil
}

func (a *App) CloseChatBtw(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.localCloseBtw(c)
	return nil
}

// --- Remote client /btw routing ---

func (a *App) remoteBtwLink(c *chatState) (*remoteChatLink, string) {
	if c == nil {
		return nil, "没有打开的聊天"
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil {
		return nil, "远程主机未连接"
	}
	if !l.Caps().HasChatBtw() {
		return nil, remoteBtwUnsupported
	}
	return l, ""
}

func (a *App) remoteSendBtw(c *chatState, text string) {
	l, reason := a.remoteBtwLink(c)
	if l == nil {
		a.notify(reason, true)
		return
	}
	// Optimistically open the card so the user gets instant visual feedback.
	for i := range c.btw.turns {
		c.btw.turns[i].Collapsed = true
	}
	c.btw.open = true
	c.btw.working = true
	c.btw.err = ""
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := l.Call(ctx, "chat.btw.send", map[string]any{
			"chat_id": chatID,
			"text":    text,
		}, nil)
		if err != nil {
			a.submit(func() {
				c.btw.working = false
				c.btw.err = err.Error()
			})
		}
	}()
}

func (a *App) remoteInterruptBtw(c *chatState) {
	l, reason := a.remoteBtwLink(c)
	if l == nil {
		a.notify(reason, true)
		return
	}
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.Call(ctx, "chat.btw.interrupt", map[string]any{"chat_id": chatID}, nil)
	}()
}

func (a *App) remoteCloseBtw(c *chatState) {
	l, _ := a.remoteBtwLink(c)
	c.btw.open = false
	c.btw.working = false
	c.btw.err = ""
	c.btw.turns = nil
	c.btw.expanded = false
	if l == nil {
		return
	}
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.Call(ctx, "chat.btw.close", map[string]any{"chat_id": chatID}, nil)
	}()
}

func applyRemoteChatBtw(l *remoteChatLink, st remote.ChatBtwState) {
	if l == nil || st.ChatID == "" || st.ChatID != l.chatID {
		return
	}
	c := l.app.chatByID(st.ChatID)
	if c == nil || !l.app.chatIsRemote(c) ||
		strings.TrimSpace(c.meta.HostID) != l.record.HostID {
		return
	}
	// Preserve manual collapse toggles on existing turn IDs; auto-collapse older
	// turns when new ones arrive (L1).
	prevCollapsed := make(map[string]bool, len(c.btw.turns))
	for _, t := range c.btw.turns {
		prevCollapsed[t.ID] = t.Collapsed
	}
	turns := make([]chatBtwTurn, 0, len(st.Turns))
	for i, t := range st.Turns {
		collapsed, known := prevCollapsed[t.ID]
		if !known {
			collapsed = i < len(st.Turns)-1
		}
		turns = append(turns, chatBtwTurn{
			ID:        t.ID,
			Question:  t.Question,
			Answer:    t.Answer,
			Tools:     append([]string(nil), t.Tools...),
			Working:   t.Working,
			Error:     t.Error,
			Collapsed: collapsed,
		})
	}
	c.btw.open = st.Open
	c.btw.working = st.Working
	c.btw.err = st.Error
	c.btw.version = st.Version
	c.btw.turns = turns
}
