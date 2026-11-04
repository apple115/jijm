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
	Turn(ctx context.Context, text string) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan claude.Message
}

var _ claudeSession = (*claude.Session)(nil)

// startOrchestrator spawns the SDK sidecar off the UI thread and starts
// consuming its frames. The sidecar resumes the saved session id.
func (a *App) startOrchestrator(ctx context.Context) {
	a.startOrchestratorFor(ctx, a.selectedProjectID)
}

// startOrchestratorFor starts the sidecar with the prompt of projectID. A
// project that is not loaded yet (a restored selection before doc.get
// answers) starts with the plain supervisor prompt; syncOrchestratorProject
// replaces it once the project arrives.
func (a *App) startOrchestratorFor(ctx context.Context, projectID string) {
	if a.orch != nil || a.orchStarting {
		return
	}
	a.orchStarting = true
	a.orchErr = ""

	resume := a.sessionID
	if resume == "" {
		resume = loadSettings().SessionID
	}
	prompt := claude.SupervisorPrompt
	effective := ""
	if p, ok := a.projectByID(projectID); ok {
		effective = p.ID
		prompt += ProjectPrompt(p)
	}
	a.orchProjectID = effective

	// The generation marks this sidecar so its late callbacks cannot
	// outlive a restart (see orchGen).
	a.orchGen++
	gen := a.orchGen

	go func() {
		session, err := claude.Start(ctx, claude.Options{
			Cwd:          a.cwd,
			Resume:       resume,
			SystemPrompt: prompt,
		})
		if err != nil {
			a.submit(func() {
				if a.orchGen != gen {
					return
				}
				a.orchStarting = false
				a.orchErr = err.Error()
				a.notify("Claude 编排器启动失败："+err.Error(), true)
			})
			return
		}
		a.submit(func() {
			if a.orchGen != gen {
				_ = session.Close()
				return
			}
			a.orch = session
			a.orchStarting = false
			a.orchErr = ""
			a.syncOrchestratorProject()
		})
		a.readOrchestrator(session, gen)
	}()
}

// restartOrchestrator retries a sidecar that exited or never started.
func (a *App) restartOrchestrator() {
	if a.orch != nil || a.orchStarting || a.runCtx == nil {
		return
	}
	a.startOrchestratorFor(a.runCtx, a.selectedProjectID)
}

// restartForProject replaces the sidecar so its system prompt names the
// active project. The session id is reused, so the conversation continues.
// Only an idle orchestrator is replaced: a running turn is never cut.
func (a *App) restartForProject() {
	if a.runCtx == nil || a.stopping || a.orchWorking || a.orchStarting {
		return
	}
	old := a.orch
	a.orch = nil
	a.orchErr = ""
	a.startOrchestratorFor(a.runCtx, a.selectedProjectID)
	if old != nil {
		go func() { _ = old.Close() }()
	}
}

// syncOrchestratorProject restarts an idle orchestrator whose prompt does
// not match the selected project, as when the saved selection's project
// arrived after the sidecar started.
func (a *App) syncOrchestratorProject() {
	if a.orch == nil || a.orchWorking || a.orchStarting || a.runCtx == nil {
		return
	}
	if a.orchProjectID == a.selectedProjectID {
		return
	}
	if a.selectedProjectID != "" {
		if _, ok := a.projectByID(a.selectedProjectID); !ok {
			return
		}
	}
	a.restartForProject()
}

// readOrchestrator turns the sidecar stream into UI-thread callbacks. It
// returns when the sidecar's stdout closes. gen drops callbacks queued by
// a sidecar that a restart already replaced.
func (a *App) readOrchestrator(session claudeSession, gen int) {
	for m := range session.Events() {
		m := m
		a.submit(func() {
			if a.orchGen != gen {
				return
			}
			a.onClaude(m)
		})
	}
	a.submit(func() {
		if a.orchGen != gen {
			return
		}
		a.onOrchestratorClosed()
	})
}

func (a *App) onOrchestratorClosed() {
	a.orch = nil
	a.orchWorking = false
	a.orchStarting = false
	a.orchProjectID = ""
	if a.stopping {
		return
	}
	if a.orchErr == "" {
		a.orchErr = "Claude 编排器已退出"
	}
	a.appendNotice(a.orchErr, true)
}

// onClaude maps one sidecar frame to UI state.
func (a *App) onClaude(m claude.Message) {
	switch m.Type {
	case "ready":
		a.orchStarting = false
		if m.SessionID != "" {
			a.noteSession(m.SessionID)
		}
	case "event":
		a.applySDK(m.Event)
	case "turn_end":
		a.orchWorking = false
	case "error":
		a.orchWorking = false
		a.orchErr = m.Error
		if !a.stopping {
			a.appendNotice(m.Error, true)
		}
	case "closed":
		// The reader loop's close callback adds the one notice.
	}
}

// noteSession remembers the SDK session id for a resume after restart.
func (a *App) noteSession(id string) {
	if id == "" || id == a.sessionID {
		return
	}
	a.sessionID = id
	queueSettings(func(s *settingsState) { s.SessionID = id })
}

// applySDK is the ChatItem projection of one raw SDK message
// (docs/architecture.md 8.4). The sidecar forwards these verbatim.
func (a *App) applySDK(raw json.RawMessage) {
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
			a.noteSession(msg.SessionID)
		}
	case "assistant":
		if msg.Message == nil {
			return
		}
		a.orchWorking = true
		for i, block := range decodeBlocks(msg.Message.Content) {
			switch block.Type {
			case "text":
				a.appendAssistant(fmt.Sprintf("as:%s:%d", msg.UUID, i), block.Text)
			case "tool_use":
				a.appendTool(block.ID, block.Name, block.Input)
			}
		}
	case "user":
		if msg.Message == nil {
			return
		}
		a.orchWorking = true
		for _, block := range decodeBlocks(msg.Message.Content) {
			if block.Type == "tool_result" {
				a.finishTool(block.ToolUseID, block.Content, block.IsError)
			}
		}
	case "result":
		a.orchWorking = false
		if msg.IsError && strings.TrimSpace(msg.Result) != "" {
			a.appendNotice(stripANSI(msg.Result), true)
		}
	case "auth_status":
		if msg.Error != "" {
			a.appendNotice(msg.Error, true)
		}
	}
}

// appendAssistant adds or replaces one assistant text block. The id is
// the SDK message uuid plus the block index, so a replayed message
// updates its row instead of duplicating it.
func (a *App) appendAssistant(id, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if id == "" {
		a.chatSeq++
		id = fmt.Sprintf("as:%d", a.chatSeq)
	}
	for i := range a.chat {
		if a.chat[i].ID == id && a.chat[i].Kind == ChatAssistant {
			a.chat[i].Text = text
			return
		}
	}
	a.chat = append(a.chat, ChatItem{ID: id, Kind: ChatAssistant, Text: text})
}

func (a *App) appendTool(id, name string, input json.RawMessage) {
	if name == "" {
		name = "tool"
	}
	if id == "" {
		a.chatSeq++
		id = fmt.Sprintf("%d", a.chatSeq)
	}
	itemID := "tool:" + id
	for i := range a.chat {
		if a.chat[i].ID == itemID {
			return
		}
	}
	a.chat = append(a.chat, ChatItem{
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
	if toolUseID == "" {
		return
	}
	itemID := "tool:" + toolUseID
	for i := range a.chat {
		if a.chat[i].ID != itemID {
			continue
		}
		a.chat[i].ToolDone = true
		a.chat[i].ToolOK = !isErr
		a.chat[i].ToolSummary = truncate(stripANSI(contentText(content)), 2000)
		return
	}
}

func (a *App) appendNotice(text string, isErr bool) {
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	a.chatSeq++
	a.chat = append(a.chat, ChatItem{
		ID:    fmt.Sprintf("notice:%d", a.chatSeq),
		Kind:  ChatNotice,
		Text:  truncate(text, 4000),
		IsErr: isErr,
	})
}

// stopOrchestrator interrupts the current turn; the session, and every
// worker it started, stays alive (docs/architecture.md 5.3).
func (a *App) stopOrchestrator() {
	if a.orch == nil || a.orchActing {
		return
	}
	session := a.orch
	a.orchActing = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := session.Interrupt(ctx)
		a.submit(func() {
			a.orchActing = false
			if err != nil {
				a.notify("中断失败："+err.Error(), true)
			}
		})
	}()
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
// 8.3): the Claude session id so a restart resumes the same conversation,
// the run the window followed, and the window's size. An old file with
// just session_id loads with the other fields empty.
type settingsState struct {
	SessionID       string          `json:"session_id,omitempty"`
	SelectedRun     string          `json:"selected_run,omitempty"`
	SelectedProject string          `json:"selected_project,omitempty"`
	Window          *settingsWindow `json:"window,omitempty"`
}

type settingsWindow struct {
	W int `json:"w"`
	H int `json:"h"`
}

// restoreSettings applies the saved run and window size. Start calls it
// with the file it read; the run is waited for until a snapshot lists it,
// and falls back to the first run when it is gone.
func (a *App) restoreSettings(s settingsState) {
	if s.SelectedRun != "" {
		a.pendingSelect = s.SelectedRun
		a.restoringSelection = true
		a.savedSelection = s.SelectedRun
	}
	if s.SelectedProject != "" {
		a.selectedProjectID = s.SelectedProject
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

func loadSettings() settingsState {
	var s settingsState
	path := settingsPath()
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(raw, &s)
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
