//go:build e2e

package chate2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The fake Claude CLI implements the same line-delimited stream-json contract
// as the real `claude -p --input-format stream-json --output-format stream-json`
// process: it stays alive across turns, reports a session id, streams text,
// runs tools through assistant/user events, and ends every turn with a result
// line. Tests steer its behavior with markers in the user message so the chat
// set stays small and deterministic.

const fakeClaudeEnv = "JIJM_E2E_FAKE_CLAUDE"

type claudeInvocation struct {
	PID       int      `json:"pid"`
	Args      []string `json:"args"`
	SessionID string   `json:"session_id"`
	ResumeID  string   `json:"resume_id"`
}

type activeTurn struct {
	interrupt chan struct{}
	once      sync.Once
}

func (t *activeTurn) signal() { t.once.Do(func() { close(t.interrupt) }) }

type fakeClaude struct {
	outMu sync.Mutex
	out   io.Writer

	stateDir    string
	sessionID   string
	resumeID    string
	historyPath string

	histMu  sync.Mutex
	history int

	// turnMu keeps one answer at a time, the way the real CLI handles one
	// turn per process.
	turnMu sync.Mutex
	msgSeq int

	activeMu sync.Mutex
	active   *activeTurn
}

type fakeInFrame struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Request   *struct {
		Subtype string `json:"subtype"`
	} `json:"request"`
	Message *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (f fakeInFrame) userText() string {
	if f.Message == nil {
		return ""
	}
	var text string
	if json.Unmarshal(f.Message.Content, &text) == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(f.Message.Content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func runFakeClaude(args []string, stdin io.Reader, stdout io.Writer) int {
	stateDir := os.Getenv("JIJM_E2E_STATE_DIR")
	if stateDir == "" {
		fmt.Fprintln(os.Stderr, "fake claude: JIJM_E2E_STATE_DIR is not set")
		return 2
	}

	isChat := isChatInvocation(args)
	resume := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--resume" && i+1 < len(args):
			resume = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(args[i], "--resume="):
			resume = strings.TrimSpace(strings.TrimPrefix(args[i], "--resume="))
		}
	}
	sessionID := resume
	if sessionID == "" {
		sessionID = fmt.Sprintf("e2e-claude-%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	invocation := claudeInvocation{
		PID:       os.Getpid(),
		Args:      append([]string(nil), args...),
		SessionID: sessionID,
		ResumeID:  resume,
	}
	if err := appendInvocation(stateDir, invocation); err != nil {
		fmt.Fprintf(os.Stderr, "fake claude: %v\n", err)
		return 1
	}
	if !isChat {
		// The host also runs lightweight one-shot calls (for example the
		// sidebar title suggestion) through the same configured CLI. Answer
		// them with the JSON envelope those callers parse; they are not chat
		// processes and chat assertions must not count them.
		fmt.Fprintln(stdout, `{"result":"{\"title\":\"\",\"changed\":false}","is_error":false}`)
		return 0
	}

	safe := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(sessionID)
	f := &fakeClaude{
		out:         stdout,
		stateDir:    stateDir,
		sessionID:   sessionID,
		resumeID:    resume,
		historyPath: filepath.Join(stateDir, "history-"+safe+".txt"),
	}
	if raw, err := os.ReadFile(f.historyPath); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(line) != "" {
				f.history++
			}
		}
	}

	lines := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(stdin)
		scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()

	var turns sync.WaitGroup
	for line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var frame fakeInFrame
		if json.Unmarshal([]byte(line), &frame) != nil {
			continue
		}
		switch frame.Type {
		case "control_request":
			f.handleControl(frame)
		case "user":
			text := frame.userText()
			turns.Add(1)
			go func() {
				defer turns.Done()
				f.handleTurn(text)
			}()
		}
	}
	turns.Wait()
	return 0
}

// isChatInvocation reports whether args start the long-lived stream-json
// chat process, as opposed to a one-shot `claude -p --output-format json`
// helper call such as title generation.
func isChatInvocation(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--input-format" && i+1 < len(args):
			return args[i+1] == "stream-json"
		case strings.HasPrefix(args[i], "--input-format="):
			return strings.TrimPrefix(args[i], "--input-format=") == "stream-json"
		}
	}
	return false
}

func appendInvocation(stateDir string, invocation claudeInvocation) error {
	line, err := json.Marshal(invocation)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	file, err := os.OpenFile(filepath.Join(stateDir, "invocations.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(line)
	return err
}

func (f *fakeClaude) handleControl(frame fakeInFrame) {
	if frame.Request == nil {
		return
	}
	switch frame.Request.Subtype {
	case "interrupt":
		f.write(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": frame.RequestID,
				"response":   map[string]any{"still_queued": []any{}},
			},
		})
		f.activeMu.Lock()
		active := f.active
		f.activeMu.Unlock()
		if active != nil {
			active.signal()
		}
	case "initialize":
		f.write(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": frame.RequestID,
				"response":   map[string]any{"commands": []string{}},
			},
		})
	}
}

func (f *fakeClaude) handleTurn(text string) {
	f.turnMu.Lock()
	defer f.turnMu.Unlock()

	f.write(map[string]any{"type": "system", "subtype": "init", "session_id": f.sessionID})
	turn := f.recordTurn(text)

	switch {
	case strings.Contains(text, "[slow]"):
		active := &activeTurn{interrupt: make(chan struct{})}
		f.activeMu.Lock()
		f.active = active
		f.activeMu.Unlock()
		f.emitAssistant("working")
		select {
		case <-active.interrupt:
			f.clearActive(active)
			f.write(map[string]any{
				"type":       "result",
				"subtype":    "interrupted",
				"is_error":   false,
				"session_id": f.sessionID,
			})
		case <-time.After(60 * time.Second):
			f.clearActive(active)
			f.emitAssistant("slow finished")
			f.write(map[string]any{
				"type":       "result",
				"subtype":    "success",
				"is_error":   false,
				"session_id": f.sessionID,
				"result":     "slow finished",
			})
		}
	case strings.Contains(text, "[fail]"):
		f.write(map[string]any{
			"type":       "result",
			"subtype":    "error_during_execution",
			"is_error":   true,
			"session_id": f.sessionID,
			"errors":     []string{"e2e synthetic failure"},
		})
	case strings.Contains(text, "[tool]"):
		f.emitAssistant("running tool")
		f.write(map[string]any{
			"type": "assistant",
			"uuid": "e2e-tool-call",
			"message": map[string]any{
				"id":   f.nextMessageID(),
				"role": "assistant",
				"content": []any{map[string]any{
					"type":  "tool_use",
					"id":    "toolu_e2e_1",
					"name":  "Bash",
					"input": map[string]any{"command": "echo e2e-ok"},
				}},
			},
		})
		f.write(map[string]any{
			"type": "user",
			"uuid": "e2e-tool-result",
			"message": map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type":        "tool_result",
					"tool_use_id": "toolu_e2e_1",
					"content":     "e2e-ok",
					"is_error":    false,
				}},
			},
		})
		f.emitAssistant("tool output ready")
		f.write(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": f.sessionID,
			"result":     "tool output ready",
		})
	default:
		reply := fmt.Sprintf("echo[%d]: %s", turn, text)
		f.emitStreamingAnswer(reply)
		f.write(map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"session_id": f.sessionID,
			"result":     reply,
		})
	}
}

func (f *fakeClaude) clearActive(active *activeTurn) {
	f.activeMu.Lock()
	if f.active == active {
		f.active = nil
	}
	f.activeMu.Unlock()
}

func (f *fakeClaude) recordTurn(text string) int {
	f.histMu.Lock()
	defer f.histMu.Unlock()
	f.history++
	if file, err := os.OpenFile(f.historyPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		fmt.Fprintf(file, "%s\n", text)
		file.Close()
	}
	return f.history
}

func (f *fakeClaude) nextMessageID() string {
	f.msgSeq++
	return fmt.Sprintf("msg-%d-%d", os.Getpid(), f.msgSeq)
}

func (f *fakeClaude) emitStreamingAnswer(reply string) {
	messageID := f.nextMessageID()
	f.write(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "message_start", "message": map[string]any{"id": messageID}},
	})
	f.write(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_start", "index": 0},
	})
	mid := len(reply) / 2
	for _, part := range []string{reply[:mid], reply[mid:]} {
		f.write(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": part},
			},
		})
	}
	f.write(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "content_block_stop", "index": 0},
	})
	f.write(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "message_stop"},
	})
	f.emitAssistantWithID(messageID, reply)
}

func (f *fakeClaude) emitAssistant(text string) {
	f.emitAssistantWithID(f.nextMessageID(), text)
}

func (f *fakeClaude) emitAssistantWithID(messageID, text string) {
	f.write(map[string]any{
		"type": "assistant",
		"uuid": "e2e-" + messageID,
		"message": map[string]any{
			"id":      messageID,
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	})
}

func (f *fakeClaude) write(frame map[string]any) {
	line, err := json.Marshal(frame)
	if err != nil {
		return
	}
	f.outMu.Lock()
	defer f.outMu.Unlock()
	_, _ = f.out.Write(append(line, '\n'))
}
