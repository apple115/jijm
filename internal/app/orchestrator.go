package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jijm/internal/claude"
)

const turnTimeout = 10 * time.Second

// claudeSession is the part of claude.Session the shell uses. The
// interface exists so the chat mapping can be tested without a Node
// process or an API call.
type claudeSession interface {
	Turn(ctx context.Context, text string, images ...claude.Image) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan claude.Message
}

var _ claudeSession = (*claude.Session)(nil)

// startSidecar is claude.Start in production. Tests replace it to observe
// a restart decision without spawning Node.
var startSidecar = func(ctx context.Context, opts claude.Options) (claudeSession, error) {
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

// startChatOrchestrator lazily spawns one chat's SDK sidecar off the UI
// thread. Its project supplies the system prompt and working directory;
// its session id is resumed when present.
func (a *App) startChatOrchestrator(c *chatState) {
	if c == nil || a.runCtx == nil || a.stopping || c.orch != nil || c.orchStarting {
		return
	}
	c.orchStarting = true
	c.orchErr = ""

	prompt := claude.SupervisorPrompt
	cwd := a.cwd
	effective := ""
	if p, ok := a.projectByID(c.meta.ProjectID); ok {
		effective = p.ID
		prompt += ProjectPrompt(p)
		// The sidecar runs on this machine. Only a local project's path can
		// be its working directory; a remote path (say /srv/app) does not
		// exist here and would make exec chdir fail. Remote work goes
		// through hc, which the project contract in the prompt describes.
		if p.Path != "" && p.Machine == "" {
			cwd = p.Path
		}
	}
	prompt += ChatPrompt(c.meta)
	c.orchProjectID = effective

	// The generation marks this sidecar so its late callbacks cannot
	// outlive a restart, a tab close or a project switch.
	c.generation++
	gen := c.generation
	resume := c.meta.SessionID
	model := a.cfg.Model
	nodePath := a.cfg.NodePath
	sidecarPath := a.cfg.SidecarPath
	a.mirrorActive(c)

	go func() {
		session, err := startSidecar(a.runCtx, claude.Options{
			Cwd:          cwd,
			Resume:       resume,
			SystemPrompt: prompt,
			Model:        model,
			NodePath:     nodePath,
			SidecarPath:  sidecarPath,
		})
		if err != nil {
			a.submit(func() { a.failChatStart(c, gen, err) })
			return
		}
		a.submit(func() {
			if c.generation != gen {
				_ = session.Close()
				return
			}
			c.orch = session
			c.orchStarting = false
			c.orchErr = ""
			c.orchModel = model
			a.mirrorActive(c)
			hadPending := len(c.pending) > 0
			a.flushChatPending(c, session, gen)
			// The model changed while this sidecar was starting. With no
			// queued turn it was never used, so replace it now; queued
			// turns keep this one until the turn_end check.
			if !hadPending {
				a.syncChatModel(c)
			}
			a.syncChatOrchestratorProject(c)
		})
		a.readChatOrchestrator(c, session, gen)
	}()
}

// failChatStart records a sidecar startup failure. The typed turns stay in
// pending: the next send or the restart button starts the sidecar again and
// delivers them, so a message is never silently marked as sent.
func (a *App) failChatStart(c *chatState, gen int, err error) {
	if c == nil || c.generation != gen {
		return
	}
	c.orchStarting = false
	c.orchErr = err.Error()
	c.orchWorking = false
	c.sending = false
	a.mirrorActive(c)
	a.notify("Claude 编排器启动失败，可重试："+err.Error(), true)
}

// flushChatPending sends the turns typed while a lazily started sidecar
// was not ready yet. A failure stops the flush at that turn; the failed
// turn and everything after it go back to pending, so a message the person
// already sees is never dropped.
func (a *App) flushChatPending(c *chatState, session claudeSession, gen int) {
	if len(c.pending) == 0 {
		return
	}
	// Copy the queue: turns typed while this flush runs append to
	// c.pending, and a failure must restore the failed one plus the rest
	// of the snapshot before them.
	turns := append([]pendingTurn(nil), c.pending...)
	c.pending = nil

	go func() {
		for i, turn := range turns {
			ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
			err := session.Turn(ctx, turn.text, claudeImages(turn.images)...)
			cancel()
			if err != nil {
				failedAt := i
				a.submit(func() {
					if c.generation != gen {
						return
					}
					// Keep the failed turn and the ones behind it, plus
					// anything typed while this flush ran.
					rest := append([]pendingTurn(nil), turns[failedAt:]...)
					c.pending = append(rest, c.pending...)
					c.sending = false
					c.orchWorking = false
					a.mirrorActive(c)
					a.notify("发送失败："+err.Error(), true)
				})
				return
			}
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			c.sending = false
			a.mirrorActive(c)
		})
	}()
}

// restartOrchestrator retries a chat's sidecar that exited or never
// started.
func (a *App) restartOrchestrator() {
	c := a.active()
	if c == nil || c.orch != nil || c.orchStarting || a.runCtx == nil {
		return
	}
	a.startChatOrchestrator(c)
}

// restartForProject gives the active chat the project from the App-level
// selection and replaces its idle sidecar so the prompt names that
// project. A running turn is never cut.
func (a *App) restartForProject() {
	c := a.active()
	if c == nil {
		return
	}
	if c.meta.ProjectID != a.selectedProjectID {
		c.meta.ProjectID = a.selectedProjectID
		a.saveChats()
	}
	if a.runCtx == nil || a.stopping || c.orchWorking || c.orchStarting {
		return
	}
	a.restartChatOrchestrator(c)
}

// restartChatOrchestrator replaces one chat's idle sidecar with a fresh
// one. The session id is reused, so the conversation continues, and the
// generation bump suppresses the old sidecar's exit notice.
func (a *App) restartChatOrchestrator(c *chatState) {
	if c == nil || a.runCtx == nil || a.stopping || c.orchWorking || c.orchStarting {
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
	c := a.active()

	// Before jijm.projects arrives every lookup fails; a project id is
	// not stale until a list has actually been read. applyProjects installs
	// the list before it calls here, so a non-empty list is authoritative.
	if !a.projectsLoaded && len(a.projects) == 0 {
		a.syncChatOrchestratorProject(c)
		a.replayChatHistory(c)
		return
	}

	// A deleted project must not stay bound to any chat, not only the one
	// on screen.
	changed := false
	for _, ch := range a.chats {
		if ch.meta.ProjectID == "" {
			continue
		}
		if _, ok := a.projectByID(ch.meta.ProjectID); !ok {
			ch.meta.ProjectID = ""
			changed = true
		}
	}
	if a.selectedProjectID != "" {
		if _, ok := a.projectByID(a.selectedProjectID); !ok {
			a.selectedProjectID = ""
			queueSettings(func(s *settingsState) { s.SelectedProject = "" })
			changed = true
		}
	}
	if changed {
		a.persistActiveProject()
		a.saveChats()
	}
	// The project list just arrived or changed; retry the history reads
	// that needed a project path.
	for _, ch := range a.chats {
		a.replayChatHistory(ch)
	}
	a.syncChatOrchestratorProject(c)
}

// syncChatOrchestratorProject restarts an idle sidecar whose prompt does
// not carry the chat's current project.
func (a *App) syncChatOrchestratorProject(c *chatState) {
	if c == nil || c.orch == nil || c.orchWorking || c.orchStarting || a.runCtx == nil {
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

// alignChatProject replaces an idle sidecar whose prompt names a different
// project. It runs when a turn ends, which is the first moment a binding
// that changed mid-turn can be applied without cutting work.
func (a *App) alignChatProject(c *chatState) {
	if c == nil || c.orch == nil || a.runCtx == nil || a.stopping {
		return
	}
	if c.orchWorking || c.orchStarting || c.orchActing || c.sending {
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

// syncChatModel replaces an idle sidecar started with a different model.
// The SDK fixes its model at start, so a change made during a turn waits
// for turn_end, and a queued turn defers it like a project change.
func (a *App) syncChatModel(c *chatState) {
	if c == nil || c.orch == nil || a.runCtx == nil || a.stopping {
		return
	}
	if c.orchWorking || c.orchStarting || c.orchActing || c.sending {
		return
	}
	if c.orchQueued > 0 {
		return
	}
	if c.orchModel == a.cfg.Model {
		return
	}
	a.restartChatOrchestrator(c)
}

// syncAllChatModels applies a model change to every chat that can take
// it now; a working chat is picked up when its turn ends.
func (a *App) syncAllChatModels() {
	for _, c := range a.chats {
		a.syncChatModel(c)
	}
}

// readChatOrchestrator turns one sidecar stream into UI-thread callbacks.
// gen drops frames queued by a sidecar the chat already replaced.
func (a *App) readChatOrchestrator(c *chatState, session claudeSession, gen int) {
	for m := range session.Events() {
		m := m
		a.submit(func() {
			if c.generation != gen {
				return
			}
			a.onClaudeFor(c, m)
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

func (a *App) onClaudeFor(c *chatState, m claude.Message) {
	switch m.Type {
	case "ready":
		c.orchStarting = false
		if m.SessionID != "" {
			a.noteChatSession(c, m.SessionID)
		}
	case "event":
		a.applySDKFor(c, m.Event)
	case "queued":
		if m.Queued != nil {
			c.orchQueued = *m.Queued
		}
	case "turn_end":
		c.orchWorking = false
		// A positive queue means the sidecar already holds the next turn;
		// do not restart it. The queued frame that empties the queue comes
		// before that turn's end, which aligns then.
		a.alignChatProject(c)
		// A model changed during the turn was deferred; this is the first
		// safe moment to replace the idle sidecar.
		a.syncChatModel(c)
		a.notifyTurnEnd(c)
	case "error":
		c.orchWorking = false
		c.orchErr = m.Error
		if !a.stopping {
			a.appendNoticeFor(c, m.Error, true)
		}
	case "closed":
		// The reader loop's close callback adds the one notice.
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
	c.orch = nil
	c.orchWorking = false
	c.orchStarting = false
	c.orchActing = false
	c.sending = false
	c.orchQueued = 0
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
	a.appendNoticeFor(c, c.orchErr, true)
	a.mirrorActive(c)
}

// noteChatSession remembers one chat's SDK session id so a restart
// resumes that conversation. The settings field stays as a fallback for
// an old settings file.
func (a *App) noteChatSession(c *chatState, id string) {
	if id == "" || id == c.meta.SessionID {
		return
	}
	c.meta.SessionID = id
	a.sessionID = id
	queueSettings(func(s *settingsState) { s.SessionID = id })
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
	a.applySDKFor(c, raw)
}

// applySDKFor is the ChatItem projection of one raw SDK message
// (docs/architecture.md 8.4). The sidecar forwards these verbatim.
func (a *App) applySDKFor(c *chatState, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var msg sdkMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}

	switch msg.Type {
	case "system":
		if msg.Subtype == "init" && msg.SessionID != "" {
			a.noteChatSession(c, msg.SessionID)
		}
	case "assistant":
		if msg.Message == nil {
			return
		}
		c.orchWorking = true
		for i, block := range decodeBlocks(msg.Message.Content) {
			switch block.Type {
			case "text":
				a.appendAssistantFor(c, fmt.Sprintf("as:%s:%d", msg.UUID, i), block.Text)
			case "tool_use":
				a.appendToolFor(c, block.ID, block.Name, block.Input)
			}
		}
	case "user":
		if msg.Message == nil {
			return
		}
		c.orchWorking = true
		for _, block := range decodeBlocks(msg.Message.Content) {
			if block.Type == "tool_result" {
				a.finishToolFor(c, block.ToolUseID, block.Content, block.IsError)
			}
		}
	case "result":
		c.orchWorking = false
		if msg.IsError && strings.TrimSpace(msg.Result) != "" {
			a.appendNoticeFor(c, stripANSI(msg.Result), true)
		}
	case "auth_status":
		if msg.Error != "" {
			a.appendNoticeFor(c, msg.Error, true)
		}
	}
	a.mirrorActive(c)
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
			c.items[i].Text = text
			a.mirrorActive(c)
			return
		}
	}
	a.appendChatItem(c, ChatItem{ID: id, Kind: ChatAssistant, Text: text})
}

func (a *App) appendTool(id, name string, input json.RawMessage) {
	if c := a.active(); c != nil {
		a.appendToolFor(c, id, name, input)
	}
}

func (a *App) appendToolFor(c *chatState, id, name string, input json.RawMessage) {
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
			return
		}
	}
	a.appendChatItem(c, ChatItem{
		ID:         itemID,
		Kind:       ChatTool,
		ToolName:   name,
		ToolDetail: toolCommand(name, input),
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

func (a *App) finishToolFor(c *chatState, toolUseID string, content json.RawMessage, isErr bool) {
	if toolUseID == "" {
		return
	}
	itemID := "tool:" + toolUseID
	for i := range c.items {
		if c.items[i].ID != itemID {
			continue
		}
		c.items[i].ToolDone = true
		c.items[i].ToolOK = !isErr
		c.items[i].ToolSummary = truncate(stripANSI(contentText(content)), 2000)
		a.mirrorActive(c)
		return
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

// stopOrchestrator interrupts the active chat's current turn; the
// session, and every worker it started, stays alive
// (docs/architecture.md 5.3).
func (a *App) stopOrchestrator() {
	c := a.active()
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
	if c.orch == nil || c.orchActing {
		return
	}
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
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	UUID      string          `json:"uuid"`
	SessionID string          `json:"session_id"`
	Message   *sdkMessageBody `json:"message"`
	Result    string          `json:"result"`
	IsError   bool            `json:"is_error"`
	Error     string          `json:"error"`
}

type sdkMessageBody struct {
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

// settingsState is the only thing jijm persists (docs/architecture.md
// 8.3): the last Claude session id as a fallback, the run the window
// followed, the active chat, the window's size, the Browser tab's last
// URL, and the preferences from the settings modal (model, theme,
// notifications and the hc, Node and sidecar paths). An old file with just
// session_id loads with the other fields at their defaults.
type settingsState struct {
	SessionID       string          `json:"session_id,omitempty"`
	SelectedRun     string          `json:"selected_run,omitempty"`
	SelectedProject string          `json:"selected_project,omitempty"`
	ActiveChat      string          `json:"active_chat,omitempty"`
	Window          *settingsWindow `json:"window,omitempty"`
	BrowserURL      string          `json:"browser_url,omitempty"`

	// Model is the SDK model id sent to a new sidecar; empty means the
	// CLI's configured model.
	Model string `json:"model,omitempty"`
	// Theme is "light" or "dark"; empty follows the system.
	Theme string `json:"theme,omitempty"`
	// HCPath is an explicit hc executable; empty means autodetect.
	HCPath string `json:"hc_path,omitempty"`
	// NodePath is an explicit Node executable for the Claude sidecar;
	// empty means autodetect. A change takes effect after a restart.
	NodePath string `json:"node_path,omitempty"`
	// SidecarPath is an explicit sidecar/main.mjs; empty means autodetect.
	// A change takes effect after a restart.
	SidecarPath string `json:"sidecar_path,omitempty"`
	// Notifications is nil when the setting was never written, which
	// means on.
	Notifications *bool `json:"notifications,omitempty"`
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

// restoreSettings applies the saved run, chat, project, window size and
// Browser URL. Start calls it with the file it read; the run is waited
// for until a snapshot lists it, the chat id is resolved when jijm.chats
// arrives, and the Browser address is filled without loading the page.
func (a *App) restoreSettings(s settingsState) {
	if url := strings.TrimSpace(s.BrowserURL); url != "" {
		a.browser.address = url
		a.browser.saved = url
	}
	if s.SelectedRun != "" {
		a.pendingSelect = s.SelectedRun
		a.restoringSelection = true
		a.savedSelection = s.SelectedRun
	}
	if s.SelectedProject != "" {
		a.selectedProjectID = s.SelectedProject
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

func settingsPath() string {
	if p := os.Getenv("JIJM_SETTINGS"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "jijm", "settings.json")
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
