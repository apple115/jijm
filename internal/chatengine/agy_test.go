package chatengine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestAgyACPResumesStreamsAndBridgesPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
if [ "$*" != 'acp --stdio' ]; then exit 11; fi
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"authMethods":[{"id":"oauth-personal"}]}}'
      ;;
    *'"method":"authenticate"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{}}'
      ;;
    *'"method":"session/resume"'*'"sessionId":"old-id"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"sessionId":"old-id","configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Gemini 4 Neon"},{"value":"gemini-3.8-flash","name":"Gemini 3.8 Flash"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"xhigh","name":"Extra"}]}]}}'
      ;;
    *'"method":"session/set_config_option"'*'"configId":"model"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":4,"result":{"configOptions":[{"id":"model","currentValue":"gemini-3.8-flash","options":[{"value":"gemini-4-neon","name":"Gemini 4 Neon"},{"value":"gemini-3.8-flash","name":"Gemini 3.8 Flash"}]}]}}'
      ;;
    *'"method":"session/set_config_option"'*'"configId":"thought_level"'*'"value":"xhigh"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":5,"result":{}}'
      ;;
    *'"method":"session/set_config_option"'*'"configId":"mode"'*'"value":"auto"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":6,"result":{}}'
      ;;
    *'"method":"session/prompt"'*'"mimeType":"image/png"'*'"type":"image"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old-id","update":{"sessionUpdate":"tool_call","toolCallId":"call-1","name":"run_command","rawInput":{"CommandLine":"echo ok"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","id":"perm-rpc-1","method":"session/request_permission","params":{"sessionId":"old-id","toolCall":{"toolCallId":"call-1","name":"run_command","title":"echo ok","rawInput":{"CommandLine":"echo ok"}},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}'
      ;;
    *'"id":"perm-rpc-1"'*'"optionId":"allow"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old-id","update":{"sessionUpdate":"tool_call_update","toolCallId":"call-1","status":"completed","rawOutput":{"output":"ok"},"content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"old-id","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"one answer"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","id":7,"result":{"stopReason":"end_turn"}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{
		Resume:         "old-id",
		Model:          "gemini-3.8-flash",
		Effort:         "max",
		PermissionMode: "auto",
		Cwd:            t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	if err := session.Send(ctx, TurnInput{
		ID:     "turn1",
		Text:   "hello",
		Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}},
	}); err != nil {
		t.Fatal(err)
	}

	var ready, models, currentModel, delta, toolStart, toolEnd Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case SessionReady:
				ready = event
			case ModelList:
				models = event
			case ModelCurrent:
				currentModel = event
			case ToolStart:
				toolStart = event
			case ToolEnd:
				toolEnd = event
			case TextDelta:
				delta = event
			case TurnEnd:
				if ready.SessionID != "old-id" || len(models.Models) != 2 || currentModel.Model != "gemini-3.8-flash" {
					t.Fatalf("init events: ready=%+v models=%+v current=%+v", ready, models, currentModel)
				}
				if toolStart.ToolID != "call-1" || toolEnd.ToolID != "call-1" || toolEnd.Status != Completed {
					t.Fatalf("tools: start=%+v end=%+v", toolStart, toolEnd)
				}
				if delta.Text != "one answer" || event.TurnID != "turn1" || event.Status != Completed {
					t.Fatalf("turn: delta=%+v end=%+v", delta, event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestAgyACPBypassPermissionsPassesFlag(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
if [ "$*" != 'acp --stdio --dangerously-skip-permissions' ]; then exit 11; fi
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"new-id"}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{
		PermissionMode: "bypassPermissions",
		Cwd:            t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
}

func fixtureCLI(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/sh")
	}
	path := filepath.Join(t.TempDir(), "cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

type gatedWriter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(p), nil
}

func (w *gatedWriter) Close() error { return nil }

func TestAgyClaimsTurnBeforeWriting(t *testing.T) {
	writer := &gatedWriter{entered: make(chan struct{}), release: make(chan struct{})}
	session := &agySession{
		process: &process{
			ctx:    context.Background(),
			stdin:  writer,
			events: make(chan Event, 4),
		},
		waiting:   make(map[string]func(agyRPC)),
		toolDone:  make(map[string]bool),
		sessionID: "sess-1",
	}
	done := make(chan error, 1)
	go func() { done <- session.Send(context.Background(), TurnInput{ID: "turn-1", Text: "hello"}) }()
	<-writer.entered
	session.mu.Lock()
	claimed := session.turnID
	session.mu.Unlock()
	if claimed != "turn-1" {
		t.Fatalf("turn id while writing = %q, want turn-1", claimed)
	}
	if err := session.Send(context.Background(), TurnInput{ID: "turn-2"}); err != ErrBusy {
		t.Fatalf("second send = %v, want ErrBusy", err)
	}
	close(writer.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAgyThoughtChunkEmitsSingleHeartbeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-1"}}'
      ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking 1"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking 2"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	var heartbeats int
	var text string
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextFlush:
				if event.ReplyID == "" {
					heartbeats++
				}
			case TextDelta:
				text += event.Text
			case TurnEnd:
				if heartbeats != 1 {
					t.Fatalf("heartbeats = %d, want 1", heartbeats)
				}
				if text != "done" || event.Status != Completed {
					t.Fatalf("text=%q end=%+v", text, event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestAgyUnexpectedCancelReportsFailureAndStopReportsCanceled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-1"}}'
      ;;
    *'"method":"session/prompt"'*'"text":"unexpected"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled"}}'
      ;;
    *'"method":"session/cancel"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":4,"result":{"stopReason":"cancelled"}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	waitTurnEnd := func() Event {
		for {
			select {
			case event, ok := <-session.Events():
				if !ok {
					t.Fatal("events closed before TurnEnd")
				}
				if event.Kind == TurnEnd {
					return event
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}

	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "unexpected"}); err != nil {
		t.Fatal(err)
	}
	end1 := waitTurnEnd()
	if end1.Status != Failed || end1.Error == "" {
		t.Fatalf("unexpected cancel end = %+v, want Failed with error", end1)
	}

	if err := session.Send(ctx, TurnInput{ID: "t2", Text: "user-stop"}); err != nil {
		t.Fatal(err)
	}
	if err := session.Stop(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	end2 := waitTurnEnd()
	if end2.Status != Canceled || end2.Error != "" {
		t.Fatalf("user stop end = %+v, want Canceled without error", end2)
	}
}

func TestAgySuppressesTransientStreamRetryNotices(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-retry"}}'
      ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-retry","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"⚠ API error (attempt 1): request failed: Post \"https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse\": EOF\n"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-retry","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"⚠ The stream was interrupted. Please continue the task you were working on.\n"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-retry","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"clean answer"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}

	var gotText string
	var gotFlush bool
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextFlush:
				gotFlush = true
			case TextDelta:
				gotText += event.Text
			case TurnEnd:
				if !gotFlush {
					t.Fatal("expected heartbeat TextFlush for transient notice")
				}
				if gotText != "clean answer" {
					t.Fatalf("gotText = %q, want %q", gotText, "clean answer")
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestAgyAvailableCommandsUpdateAndRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-cmd"}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-cmd","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"goal","description":"Run goal"},{"name":"/plan","description":"Plan task","input":{"hint":"<topic>"}},{"name":"   ","description":"skip"}]}}}'
      ;;
  esac
done
`)
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	refresher, ok := session.(interface{ RefreshCommands() error })
	if !ok {
		t.Fatal("Agy session does not implement RefreshCommands")
	}
	if err := refresher.RefreshCommands(); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before CommandList")
			}
			if event.Kind != CommandList {
				continue
			}
			if len(event.Commands) != 2 ||
				event.Commands[0].Name != "goal" || event.Commands[0].Description != "Run goal" ||
				event.Commands[1].Name != "plan" || event.Commands[1].Description != "Plan task" ||
				event.Commands[1].ArgumentHint != "<topic>" {
				t.Fatalf("commands = %+v", event.Commands)
			}
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
