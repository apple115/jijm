package chatengine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPiLiveTurn(t *testing.T) {
	if os.Getenv("JIJM_PI_LIVE") == "" {
		t.Skip("set JIJM_PI_LIVE=1 to run against the installed pi")
	}
	if _, err := Find(Pi); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	session, err := (PiEngine{}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for {
		select {
		case event := <-session.Events():
			if event.Kind == ModelList {
				goto ready
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
ready:
	if err := session.Send(ctx, TurnInput{ID: "live", Text: "Reply with exactly: pi-live-ok. Do not use tools."}); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextDelta:
				text.WriteString(event.Text)
			case TurnEnd:
				if event.Status != Completed {
					t.Fatalf("live turn = %+v (text %q)", event, text.String())
				}
				if !strings.Contains(text.String(), "pi-live-ok") {
					t.Fatalf("live reply = %q", text.String())
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiLiveToolTurn(t *testing.T) {
	if os.Getenv("JIJM_PI_LIVE") == "" {
		t.Skip("set JIJM_PI_LIVE=1 to run against the installed pi")
	}
	if _, err := Find(Pi); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	session, err := (PiEngine{}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for {
		select {
		case event := <-session.Events():
			if event.Kind == ModelList {
				goto ready
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
ready:
	if err := session.Send(ctx, TurnInput{ID: "live-tool", Text: "Use the bash tool to run exactly: printf pi-tool-ok. Then reply with exactly: tool-done."}); err != nil {
		t.Fatal(err)
	}
	var started, ended bool
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case ToolStart:
				if event.ToolName == "Bash" {
					started = true
				}
			case ToolEnd:
				if started && strings.Contains(string(event.Data), "pi-tool-ok") {
					ended = true
				}
			case TurnEnd:
				if event.Status != Completed || !started || !ended {
					t.Fatalf("live tool turn = %+v started=%v ended=%v", event, started, ended)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiResumesSessionStreamsTextAndModels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
[ "$*" = '--mode rpc --session-id old --model magpie/fixture-model --thinking high --append-system-prompt instructions' ] || exit 10
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"old","thinkingLevel":"high","model":{"id":"fixture-model","provider":"magpie","name":"Fixture","reasoning":true,"thinkingLevelMap":{"off":null,"medium":null,"max":"max"}}}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"fixture-model","provider":"magpie","name":"Fixture","reasoning":true,"thinkingLevelMap":{"off":null,"medium":null,"max":"max"}},{"id":"plain","provider":"magpie","name":"Plain"}]}}'
      ;;
    *'"data":"AQID"'*'"message":"hello"'*'"type":"prompt"'*)
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Hi"}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"Hi there"}}'
      printf '%s\n' '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hi there"}],"stopReason":"stop"}}'
      printf '%s\n' '{"type":"agent_end","messages":[],"willRetry":false}'
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{
		Resume: "old", Cwd: t.TempDir(), Model: "magpie/fixture-model", Effort: "high", Instructions: "instructions",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, kind := range []Kind{ModelCurrent, SessionReady, ModelList} {
		select {
		case event := <-session.Events():
			if event.Kind != kind {
				t.Fatalf("expected event kind %v, got %+v", kind, event)
			}
			switch kind {
			case ModelCurrent:
				if event.Model != "magpie/fixture-model" {
					t.Fatalf("effective model = %q", event.Model)
				}
			case SessionReady:
				if event.SessionID != "old" {
					t.Fatalf("resumed session = %q", event.SessionID)
				}
			case ModelList:
				if len(event.Models) != 2 {
					t.Fatalf("model catalog = %+v", event.Models)
				}
				first := event.Models[0]
				if first.ID != "magpie/fixture-model" || !first.IsDefault || !slices.Equal(first.ReasoningEfforts, []string{"minimal", "low", "high", "max"}) {
					t.Fatalf("fixture model = %+v", first)
				}
				if second := event.Models[1]; second.ID != "magpie/plain" || len(second.ReasoningEfforts) != 0 {
					t.Fatalf("plain model = %+v", second)
				}
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := session.Send(ctx, TurnInput{
		ID: "local-turn", Text: "hello", Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}},
	}); err != nil {
		t.Fatal(err)
	}
	var delta, final Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextDelta:
				delta = event
			case TextFinal:
				final = event
			case TurnEnd:
				if event.SessionID != "old" || event.Status != Completed || event.TurnID != "local-turn" ||
					delta.Text != "Hi" || delta.ReplyID != final.ReplyID || final.Text != "Hi there" {
					t.Fatalf("delta=%+v final=%+v terminal=%+v", delta, final, event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiRefreshCommandsFromGetCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_state","success":true,"data":{"sessionId":"cmd"}}\n' "$req_id"
      ;;
    *'"type":"get_available_models"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}\n' "$req_id"
      ;;
    *'"type":"get_commands"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"lead","description":"Lead agents","source":"skill"},{"name":"/mcp","description":"Manage MCP servers","source":"extension"},{"name":"   ","source":"prompt"}]}}\n' "$req_id"
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	refresher, ok := session.(interface{ RefreshCommands() error })
	if !ok {
		t.Fatal("Pi session does not refresh commands")
	}
	if err := refresher.RefreshCommands(); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event := <-session.Events():
			if event.Kind != CommandList {
				continue
			}
			if len(event.Commands) != 2 || event.Commands[0].Name != "lead" ||
				event.Commands[0].Description != "Lead agents" ||
				event.Commands[1].Name != "mcp" || event.Commands[1].Description != "Manage MCP servers" {
				t.Fatalf("commands = %+v", event.Commands)
			}
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiFlushesTextAroundToolsAndMapsNames(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"s1"}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'
      ;;
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Let me check"}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"Let me check"}}'
      printf '%s\n' '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Let me check"},{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"echo ok"}}],"stopReason":"toolUse"}}'
      printf '%s\n' '{"type":"tool_execution_start","toolCallId":"call-1","toolName":"bash","args":{"command":"echo ok"}}'
      printf '%s\n' '{"type":"tool_execution_end","toolCallId":"call-1","toolName":"bash","result":{"content":[{"type":"text","text":"ok\n"}]},"isError":false}'
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"done"}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"done"}}'
      printf '%s\n' '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}'
      printf '%s\n' '{"type":"agent_settled","aborted":false}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "run echo"}); err != nil {
		t.Fatal(err)
	}
	var finals []string
	var toolStart, toolEnd Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextFinal:
				finals = append(finals, event.Text)
			case ToolStart:
				toolStart = event
			case ToolEnd:
				toolEnd = event
			case TurnEnd:
				if event.Status != Completed || len(finals) != 2 || finals[0] != "Let me check" || finals[1] != "done" {
					t.Fatalf("finals=%q end=%+v", finals, event)
				}
				if toolStart.ToolID != "call-1" || toolStart.ToolName != "Bash" || !strings.Contains(string(toolStart.Data), "echo ok") {
					t.Fatalf("tool start = %+v", toolStart)
				}
				var output string
				if json.Unmarshal(toolEnd.Data, &output) != nil || output != "ok\n" || toolEnd.Status != Completed {
					t.Fatalf("tool end = %+v data=%s", toolEnd, toolEnd.Data)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiStopAbortsAndReportsCanceled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"s1"}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'
      ;;
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}'
      printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"working"}}'
      ;;
    *'"type":"abort"'*)
      printf '%s\n' '{"id":"3","type":"response","command":"abort","success":true}'
      printf '%s\n' '{"type":"agent_settled","aborted":true}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "long task"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event := <-session.Events():
			if event.Kind == TextDelta {
				if err := session.Stop(ctx, "t1"); err != nil {
					t.Fatal(err)
				}
				goto stopped
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
stopped:
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before canceled TurnEnd")
			}
			if event.Kind == TurnEnd {
				if event.Status != Canceled || event.TurnID != "t1" {
					t.Fatalf("stop result = %+v", event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiCancelsExtensionDialogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"type":"extension_ui_request","id":"ui-1","method":"confirm","title":"Trust this project?","message":"Load .pi resources?"}'
      ;;
    *'"cancelled":true'*'"id":"ui-1"'*'"type":"extension_ui_response"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"s1"}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, kind := range []Kind{SessionReady, ModelList} {
		select {
		case event := <-session.Events():
			if event.Kind != kind {
				t.Fatalf("expected %v, got %+v", kind, event)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiRejectsTurnsAfterProcessExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"s1"}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'
      ;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	for range session.Events() {
	}
	if err := session.Send(ctx, TurnInput{ID: "after-exit", Text: "hello"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("send after exit = %v, want %v", err, ErrClosed)
	}
}

func TestPiPromptFailureEndsTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*)
      printf '%s\n' '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"s1"}}'
      ;;
    *'"type":"get_available_models"'*)
      printf '%s\n' '{"id":"2","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'
      ;;
    *'"type":"prompt"'*)
      printf '%s\n' '{"id":"3","type":"response","command":"prompt","success":false,"error":"model offline"}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for {
		select {
		case event := <-session.Events():
			if event.Kind == ModelList {
				goto ready
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
ready:
	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before failed TurnEnd")
			}
			if event.Kind == TurnEnd {
				if event.Status != Failed || !strings.Contains(event.Error, "model offline") {
					t.Fatalf("failed turn = %+v", event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiExtensionSelectEmitsAskUserQuestionAndAnswers(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	s := &piSession{
		process:        &process{ctx: context.Background(), stdin: pw, events: make(chan Event, 8)},
		waiting:        make(map[string]func(piRPC)),
		permissionMode: "auto",
	}

	s.answerExtensionUI([]byte(`{"type":"extension_ui_request","id":"ui-1","method":"select","title":"选哪个？","options":["A","B"]}`))

	ev := <-s.events
	if ev.Kind != PermissionRequest || ev.ToolName != "AskUserQuestion" || ev.RequestID == 0 {
		t.Fatalf("event = %+v", ev)
	}

	written := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(pr).ReadString('\n')
		written <- line
	}()

	if err := s.AnswerQuestion(ev.RequestID, map[string]string{"选哪个？": "B"}); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	line := <-written
	var resp struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("unmarshal response: %v (%s)", err, line)
	}
	if resp.Type != "extension_ui_response" || resp.ID != "ui-1" || resp.Value != "B" {
		t.Fatalf("response = %+v", resp)
	}
}
