package chatengine

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCodexResumesThreadAndCompletesTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
[ "$*" = 'app-server --stdio' ] || exit 10
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/resume"'*'"threadId":"old"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"old"}}}';;
    *'"method":"model/list"'*) ;;
    *'"method":"turn/start"'*'"text":"hello"'*'"threadId":"old"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"old","turn":{"id":"server-turn"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"old","turnId":"server-turn","itemId":"reply","delta":"Hi"}}'
      printf '%s\n' '{"method":"item/completed","params":{"threadId":"old","turnId":"server-turn","item":{"id":"reply","type":"agentMessage","text":"Hi there"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"old","turn":{"id":"server-turn","status":"completed"}}}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "old", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(ctx, TurnInput{ID: "local-turn", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	var ready, delta, final Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("no terminal result")
			}
			switch event.Kind {
			case SessionReady:
				ready = event
			case TextDelta:
				delta = event
			case TextFinal:
				final = event
			case TurnEnd:
				if ready.SessionID != "old" || event.SessionID != "old" || event.Status != Completed || event.TurnID != "local-turn" || delta.Text != "Hi" || delta.ReplyID != final.ReplyID || final.Text != "Hi there" {
					t.Fatalf("ready=%+v delta=%+v final=%+v terminal=%+v", ready, delta, final, event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestCodexRejectsTurnsAfterProcessExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{}}';;
    *'"method":"thread/start"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"new"}}}';;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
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

func TestCodexPermissionBridgeApproveAndBypass(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*'"approvalPolicy":"on-request"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"t1"}}}';;
    *'"method":"model/list"'*) ;;
    *'"method":"turn/start"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"st1"}}}'
      printf '%s\n' '{"id":99,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"st1","itemId":"cmd1","command":"echo hi","reason":"run echo"}}'
      ;;
    *'"id":99'*'"decision":"accept"'*)
      printf '%s\n' '{"method":"item/completed","params":{"threadId":"t1","turnId":"st1","item":{"id":"reply1","type":"agentMessage","text":"hi"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"st1","status":"completed"}}}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir(), PermissionMode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	responder, ok := session.(PermissionResponder)
	if !ok {
		t.Fatal("codex session does not implement PermissionResponder")
	}
	if err := session.Send(ctx, TurnInput{ID: "turn-1", Text: "run echo"}); err != nil {
		t.Fatal(err)
	}
	var sawPerm bool
	var final Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case PermissionRequest:
				if event.ToolName != "Bash" || event.Text != "run echo" || event.RequestID <= 0 {
					t.Fatalf("unexpected permission event: %+v", event)
				}
				sawPerm = true
				if err := responder.DecidePermission(event.RequestID, true); err != nil {
					t.Fatal(err)
				}
			case TextFinal:
				final = event
			case TurnEnd:
				if !sawPerm || final.Text != "hi" || event.Status != Completed {
					t.Fatalf("sawPerm=%v final=%+v end=%+v", sawPerm, final, event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestCodexBypassPermissionsSetsApprovalPolicyNever(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*'"approvalPolicy":"never"'*'"sandbox":"danger-full-access"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"t-bypass"}}}';;
    *'"method":"model/list"'*) ;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir(), PermissionMode: "bypassPermissions"})
	if err != nil {
		t.Fatal(err)
	}
	_ = session.Close()
}
