//go:build !windows

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/model"
)

// init wires the real session engines for the conformance scripts, as
// cmd/jijm-host does in production.
func init() {
	SetClaudeStarter(testClaudeStarter{})
	SetNativeFactory(testNativeFactory{})
}

type testClaudeStarter struct{}

func (testClaudeStarter) Start(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeSession, error) {
	return claude.Start(ctx, opts)
}

func (testClaudeStarter) StartBot(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeBotSession, error) {
	return claude.StartBot(ctx, opts)
}

func (testClaudeStarter) LocalModels() []model.ClaudeModelInfo { return claude.LocalModels() }

type testNativeFactory struct{}

func (testNativeFactory) Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error) {
	switch id {
	case model.Codex:
		return chatengine.CodexEngine{}.Models(ctx, cwd)
	case model.Agy:
		return chatengine.AgyEngine{}.Models(ctx, cwd)
	case model.Pi:
		return chatengine.PiEngine{}.Models(ctx, cwd)
	default:
		return nil, model.ErrEngineUnsupported
	}
}

func (testNativeFactory) OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts core.ClaudeOptions, resume, handoff string) (core.NativeSession, error) {
	var native chatengine.Engine
	switch id {
	case model.Agy:
		native = chatengine.AgyEngine{Path: path}
	case model.Codex:
		native = chatengine.CodexEngine{Path: path}
	case model.Pi:
		native = chatengine.PiEngine{Path: path}
	default:
		return nil, model.ErrEngineUnsupported
	}
	return chatengine.OpenNativeSessionEngine(ctx, id, native, opts, resume, handoff)
}

const conformanceTimeout = 8 * time.Second

func conformanceScript(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func openConformance(t *testing.T, adapter Engine, path, resume, mode string) (Turn, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return adapter.Open(ctx, Options{
		Cwd:            t.TempDir(),
		Resume:         resume,
		PermissionMode: mode,
		ClaudePath:     path,
	})
}

func openWithScript(t *testing.T, adapter func(string) Engine, script, resume, mode string) (Turn, error) {
	t.Helper()
	path := conformanceScript(t, script)
	return openConformance(t, adapter(path), path, resume, mode)
}

func untilEvent(t *testing.T, turn Turn, what string, match func(Event) bool) Event {
	t.Helper()
	deadline := time.After(conformanceTimeout)
	for {
		select {
		case ev, ok := <-turn.Events():
			if !ok {
				t.Fatalf("events closed while waiting for %s", what)
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func sendTurn(t *testing.T, turn Turn, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), conformanceTimeout)
	defer cancel()
	if err := turn.Send(ctx, text); err != nil {
		t.Fatalf("Send(%q): %v", text, err)
	}
}

func waitTurnEnd(t *testing.T, turn Turn, wantError bool) Event {
	t.Helper()
	return untilEvent(t, turn, "turn end", func(ev Event) bool {
		if ev.Kind != Ended {
			return false
		}
		if ev.IsError != wantError {
			t.Fatalf("turn end error = %v, want %v (%+v)", ev.IsError, wantError, ev)
		}
		return true
	})
}

func assertTextTool(t *testing.T, adapter func(string) Engine, script string) {
	turn, err := openWithScript(t, adapter, script, "", "auto")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer turn.Close()
	sendTurn(t, turn, "hello")
	var (
		textSeen bool
		tool     Event
		toolDone bool
	)
	deadline := time.After(conformanceTimeout)
	for {
		select {
		case ev, ok := <-turn.Events():
			if !ok {
				t.Fatal("events closed before turn end")
			}
			switch ev.Kind {
			case TextFinal, TextDelta:
				if strings.Contains(ev.Text, "Hi there") {
					textSeen = true
				}
			case ToolStart:
				if ev.ToolName != "" {
					tool = ev
				}
			case ToolEnd:
				if tool.ToolID != "" && ev.ToolID == tool.ToolID && ev.Status == Completed {
					toolDone = true
				}
			case Ended:
				if ev.IsError {
					t.Fatalf("turn ended with error: %+v", ev)
				}
				if !textSeen || tool.ToolID == "" || !toolDone {
					t.Fatalf("text=%v tool=%+v toolDone=%v", textSeen, tool, toolDone)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn end")
		}
	}
}

func assertPermission(t *testing.T, adapter func(string) Engine, script string, allow bool) {
	turn, err := openWithScript(t, adapter, script, "", "ask")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer turn.Close()
	sendTurn(t, turn, "permission")
	request := untilEvent(t, turn, "permission request", func(ev Event) bool {
		return ev.Kind == PermissionRequest && ev.RequestID > 0
	})
	if request.ToolName == "" {
		t.Fatalf("permission request has no tool name: %+v", request)
	}
	if err := turn.Decide(request.RequestID, allow); err != nil {
		t.Fatalf("Decide(%v): %v", allow, err)
	}
	waitTurnEnd(t, turn, false)
}

func assertCancel(t *testing.T, adapter func(string) Engine, script string) {
	turn, err := openWithScript(t, adapter, script, "", "auto")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer turn.Close()
	sendTurn(t, turn, "cancel")
	untilEvent(t, turn, "streaming before cancel", func(ev Event) bool {
		return (ev.Kind == TextDelta || ev.Kind == TextFinal) && strings.TrimSpace(ev.Text) != ""
	})
	ctx, cancel := context.WithTimeout(context.Background(), conformanceTimeout)
	defer cancel()
	if err := turn.Interrupt(ctx); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	waitTurnEnd(t, turn, true)
}

func assertResumeFailure(t *testing.T, adapter func(string) Engine, script string) {
	turn, err := openWithScript(t, adapter, script, "missing-session", "auto")
	if err != nil {
		assertResumeError(t, err)
		return
	}
	defer turn.Close()
	sendTurn(t, turn, "resume")
	end := untilEvent(t, turn, "resume failure", func(ev Event) bool {
		return ev.Kind == Ended && ev.IsError
	})
	assertResumeText(t, strings.Join(end.Errors, "\n"))
}

func assertResumeError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("resume failure was not reported")
	}
	assertResumeText(t, err.Error())
}

func assertResumeText(t *testing.T, text string) {
	t.Helper()
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "no conversation found") && !strings.Contains(lower, "not found") {
		t.Fatalf("resume error = %q, want a missing-session failure", text)
	}
}

func TestConformanceClaude(t *testing.T) {
	adapter := func(string) Engine { return claudeEngine{} }
	t.Run("text and tool", func(t *testing.T) {
		assertTextTool(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"claude-sess","slash_commands":["review"]}'
      printf '%s\n' '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}'
      printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}}'
      printf '%s\n' '{"type":"assistant","uuid":"u1","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Hi there"}]}}'
      printf '%s\n' '{"type":"assistant","uuid":"u2","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"tool-1","name":"Bash","input":{"command":"echo ok"}}]}}'
      printf '%s\n' '{"type":"user","uuid":"u3","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":"ok","is_error":false}]}}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"claude-sess","num_turns":1,"uuid":"r1","result":"done"}'
      ;;
  esac
done
`)
	})
	t.Run("permission allow", func(t *testing.T) {
		assertPermission(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"claude-perm"}'
      printf '%s\n' '{"type":"control_request","request_id":"perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm -rf /tmp/x"}}}'
      ;;
    *'"behavior":"allow"'*)
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"claude-perm","num_turns":1,"uuid":"r2","result":"allowed"}'
      ;;
    *'"behavior":"deny"'*)
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"claude-perm","num_turns":1,"uuid":"r3","result":"denied"}'
      ;;
  esac
done
`, true)
	})
	t.Run("permission deny", func(t *testing.T) {
		assertPermission(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"claude-perm"}'
      printf '%s\n' '{"type":"control_request","request_id":"perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm -rf /tmp/x"}}}'
      ;;
    *'"behavior":"allow"'*)
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"claude-perm","num_turns":1,"uuid":"r2","result":"allowed"}'
      ;;
    *'"behavior":"deny"'*)
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"claude-perm","num_turns":1,"uuid":"r3","result":"denied"}'
      ;;
  esac
done
`, false)
	})
	t.Run("cancel", func(t *testing.T) {
		assertCancel(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      printf '%s\n' '{"type":"assistant","uuid":"u4","message":{"id":"m4","role":"assistant","content":[{"type":"text","text":"working"}]}}'
      ;;
    *'"subtype":"interrupt"'*)
      printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"jijm-interrupt-1","response":{"still_queued":[]}}}'
      printf '%s\n' '{"type":"result","subtype":"interrupted","is_error":false,"session_id":"claude-cancel","num_turns":1,"uuid":"r4"}'
      ;;
  esac
done
`)
	})
	t.Run("resume failure", func(t *testing.T) {
		assertResumeFailure(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"missing-session","errors":["No conversation found with session ID missing-session"]}'
      ;;
  esac
done
`)
	})
}

func TestConformanceCodex(t *testing.T) {
	adapter := func(path string) Engine { return NewNative(Codex, path) }
	t.Run("text and tool", func(t *testing.T) {
		assertTextTool(t, adapter, codexScript(`
    *'"method":"turn/start"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"codex-sess","turn":{"id":"srv-turn"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"codex-sess","turnId":"srv-turn","itemId":"reply","delta":"Hi"}}'
      printf '%s\n' '{"method":"item/completed","params":{"threadId":"codex-sess","turnId":"srv-turn","item":{"id":"reply","type":"agentMessage","text":"Hi there"}}}'
      printf '%s\n' '{"method":"item/started","params":{"threadId":"codex-sess","turnId":"srv-turn","item":{"id":"cmd-1","type":"commandExecution","command":"echo ok"}}}'
      printf '%s\n' '{"method":"item/completed","params":{"threadId":"codex-sess","turnId":"srv-turn","item":{"id":"cmd-1","type":"commandExecution","status":"completed","aggregatedOutput":"ok"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"completed"}}}'
      ;;
`))
	})
	t.Run("permission allow", func(t *testing.T) {
		assertPermission(t, adapter, codexScript(`
    *'"method":"turn/start"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"codex-sess","turn":{"id":"srv-turn"}}}'
      printf '%s\n' '{"id":"approval-1","method":"item/commandExecution/requestApproval","params":{"threadId":"codex-sess","turnId":"srv-turn","command":"rm -rf /tmp/x"}}'
      ;;
    *'"id":"approval-1"'*'"decision":"accept"'*)
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"completed"}}}'
      ;;
    *'"id":"approval-1"'*'"decision":"decline"'*)
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"completed"}}}'
      ;;
`), true)
	})
	t.Run("permission deny", func(t *testing.T) {
		assertPermission(t, adapter, codexScript(`
    *'"method":"turn/start"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"codex-sess","turn":{"id":"srv-turn"}}}'
      printf '%s\n' '{"id":"approval-1","method":"item/commandExecution/requestApproval","params":{"threadId":"codex-sess","turnId":"srv-turn","command":"rm -rf /tmp/x"}}'
      ;;
    *'"id":"approval-1"'*'"decision":"accept"'*)
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"completed"}}}'
      ;;
    *'"id":"approval-1"'*'"decision":"decline"'*)
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"completed"}}}'
      ;;
`), false)
	})
	t.Run("cancel", func(t *testing.T) {
		assertCancel(t, adapter, codexScript(`
    *'"method":"turn/start"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"codex-sess","turn":{"id":"srv-turn"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"codex-sess","turnId":"srv-turn","itemId":"reply","delta":"working"}}'
      ;;
    *'"method":"turn/interrupt"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{}}\n' "$id"
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"codex-sess","turn":{"id":"srv-turn","status":"interrupted"}}}'
      ;;
`))
	})
	t.Run("resume failure", func(t *testing.T) {
		assertResumeFailure(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"thread/resume"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"error":{"message":"session not found"}}\n' "$id"
      ;;
  esac
done
`)
	})
}

func codexScript(middle string) string {
	return `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*|*'"method":"thread/resume"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{"thread":{"id":"codex-sess"}}}\n' "$id"
      ;;
    *'"method":"model/list"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{"data":[]}}\n' "$id"
      ;;
` + middle + `  esac
done
`
}

func TestConformancePi(t *testing.T) {
	adapter := func(path string) Engine { return NewNative(Pi, path) }
	t.Run("text and tool", func(t *testing.T) {
		assertTextTool(t, adapter, piScript(`
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Hi"}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"Hi there"}}'
      printf '%s\n' '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hi there"}],"stopReason":"stop"}}'
      printf '%s\n' '{"type":"tool_execution_start","toolCallId":"tool-1","toolName":"bash","args":{"command":"echo ok"}}'
      printf '%s\n' '{"type":"tool_execution_end","toolCallId":"tool-1","toolName":"bash","result":{"content":[{"type":"text","text":"ok"}]},"isError":false}'
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
`))
	})
	t.Run("permission allow", func(t *testing.T) {
		assertPermission(t, adapter, piScript(`
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"extension_ui_request","id":"ui-1","method":"confirm","title":"Run command?"}'
      ;;
    *'"confirmed":true'*)
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
    *'"confirmed":false'*)
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
`), true)
	})
	t.Run("permission deny", func(t *testing.T) {
		assertPermission(t, adapter, piScript(`
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"extension_ui_request","id":"ui-1","method":"confirm","title":"Run command?"}'
      ;;
    *'"confirmed":true'*)
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
    *'"confirmed":false'*)
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
`), false)
	})
	t.Run("cancel", func(t *testing.T) {
		assertCancel(t, adapter, piScript(`
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"working"}}'
      ;;
    *'"type":"abort"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","success":true}\n' "$id"
      printf '%s\n' '{"type":"agent_settled","aborted":true}'
      ;;
`))
	})
	t.Run("resume failure", func(t *testing.T) {
		assertResumeFailure(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_state","success":false,"error":"session not found"}\n' "$id"
      ;;
  esac
done
`)
	})
}

func piScript(middle string) string {
	return `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_state","success":true,"data":{"sessionId":"pi-sess","model":{"id":"fixture","provider":"magpie","name":"Fixture"}}}\n' "$id"
      ;;
    *'"type":"get_available_models"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}\n' "$id"
      ;;
` + middle + `  esac
done
`
}

func TestConformanceAgy(t *testing.T) {
	adapter := func(path string) Engine { return NewNative(Agy, path) }
	t.Run("text and tool", func(t *testing.T) {
		assertTextTool(t, adapter, agyScript(`
    *'"method":"session/prompt"'*)
      prompt_id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-sess","update":{"sessionUpdate":"tool_call","toolCallId":"tool-1","name":"run_command","rawInput":{"CommandLine":"echo ok"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-sess","update":{"sessionUpdate":"tool_call_update","toolCallId":"tool-1","status":"completed","rawOutput":{"output":"ok"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hi there"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      ;;
`))
	})
	t.Run("permission allow", func(t *testing.T) {
		assertPermission(t, adapter, agyScript(`
    *'"method":"session/prompt"'*)
      prompt_id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '%s\n' '{"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{"sessionId":"agy-sess","toolCall":{"toolCallId":"tool-1","name":"run_command","title":"echo ok","rawInput":{"CommandLine":"rm -rf /tmp/x"}},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}'
      ;;
    *'"id":"perm-1"'*'"optionId":"allow"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      ;;
    *'"id":"perm-1"'*'"optionId":"deny"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      ;;
`), true)
	})
	t.Run("permission deny", func(t *testing.T) {
		assertPermission(t, adapter, agyScript(`
    *'"method":"session/prompt"'*)
      prompt_id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '%s\n' '{"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{"sessionId":"agy-sess","toolCall":{"toolCallId":"tool-1","name":"run_command","title":"echo ok","rawInput":{"CommandLine":"rm -rf /tmp/x"}},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}'
      ;;
    *'"id":"perm-1"'*'"optionId":"allow"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      ;;
    *'"id":"perm-1"'*'"optionId":"deny"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      ;;
`), false)
	})
	t.Run("cancel", func(t *testing.T) {
		assertCancel(t, adapter, agyScript(`
    *'"method":"session/prompt"'*)
      prompt_id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-sess","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"working"}}}}'
      ;;
    *'"method":"session/cancel"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}\n' "$prompt_id"
      ;;
`))
	})
	t.Run("resume failure", func(t *testing.T) {
		assertResumeFailure(t, adapter, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id"
      ;;
    *'"method":"session/resume"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"session not found"}}\n' "$id"
      ;;
  esac
done
`)
	})
}

func agyScript(middle string) string {
	return `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id"
      ;;
    *'"method":"session/new"'*|*'"method":"session/resume"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-sess"}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
` + middle + `  esac
done
`
}
