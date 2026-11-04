package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/claude"
)

func TestSDKMapsAssistantToolAndNotice(t *testing.T) {
	a := New("")
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"u1",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"Starting a worker."},
			{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"hc run --bg jijm-claude 'fix it'"}}
		]}
	}`))

	if len(a.chat) != 2 {
		t.Fatalf("chat %+v", a.chat)
	}
	if a.chat[0].Kind != ChatAssistant || a.chat[0].Text != "Starting a worker." {
		t.Fatalf("assistant %+v", a.chat[0])
	}
	tool := a.chat[1]
	if tool.Kind != ChatTool || tool.ToolName != "Bash" ||
		tool.ToolDetail != "hc run --bg jijm-claude 'fix it'" || tool.ToolDone {
		t.Fatalf("tool %+v", tool)
	}
	if !a.orchWorking {
		t.Fatal("an assistant event means the turn is working")
	}

	a.applySDK(json.RawMessage(`{
		"type":"user","message":{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"tu1","content":[{"type":"text","text":"t7"}]}
		]}
	}`))
	if !a.chat[1].ToolDone || !a.chat[1].ToolOK || a.chat[1].ToolSummary != "t7" {
		t.Fatalf("finished tool %+v", a.chat[1])
	}

	a.applySDK(json.RawMessage(`{"type":"result","subtype":"success","is_error":false}`))
	if a.orchWorking {
		t.Fatal("a result ends the working state")
	}

	a.applySDK(json.RawMessage(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"boom"}`))
	last := a.chat[len(a.chat)-1]
	if last.Kind != ChatNotice || !last.IsErr || last.Text != "boom" {
		t.Fatalf("notice %+v", last)
	}
}

func TestSDKRepeatedAssistantMessageUpdatesInPlace(t *testing.T) {
	a := New("")
	msg := json.RawMessage(`{
		"type":"assistant","uuid":"same",
		"message":{"role":"assistant","content":[{"type":"text","text":"one"}]}
	}`)
	a.applySDK(msg)
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"same",
		"message":{"role":"assistant","content":[{"type":"text","text":"one"}]}
	}`))
	if len(a.chat) != 1 {
		t.Fatalf("chat %+v", a.chat)
	}
}

func TestSessionIDIsSavedForResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", path)

	a := New("")
	a.applySDK(json.RawMessage(`{"type":"system","subtype":"init","session_id":"sess-1"}`))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := loadSettings().SessionID; got != "sess-1" {
		t.Fatalf("saved session id %q", got)
	}
}

func TestOrchestratorExitAddsNotice(t *testing.T) {
	a := New("")
	a.orch = &fakeOrch{}
	a.onOrchestratorClosed()
	if a.orch != nil {
		t.Fatal("a closed sidecar must disable the composer")
	}
	if len(a.chat) != 1 || a.chat[0].Kind != ChatNotice || !a.chat[0].IsErr {
		t.Fatalf("chat %+v", a.chat)
	}
}

func TestTurnEndStopsTheSpinner(t *testing.T) {
	a := New("")
	a.orchWorking = true
	a.onClaude(claude.Message{Type: "turn_end", Subtype: "success"})
	if a.orchWorking {
		t.Fatal("turn_end must stop the spinner")
	}
}
