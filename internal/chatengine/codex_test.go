package chatengine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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
    *'"method":"thread/resume"'*'"approvalPolicy":"on-request"'*'"approvalsReviewer":"auto_review"'*'"model":"fixture-model"'*'"threadId":"old"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"old"},"model":"fixture-model"}}';;
    *'"method":"model/list"'*) printf '%s\n' '{"id":3,"result":{"data":[{"model":"fixture-model","displayName":"Fixture","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"medium"},{"reasoningEffort":"xhigh"}]},{"model":"hidden-model","hidden":true}]}}';;
    *'"method":"turn/start"'*'"effort":"xhigh"'*'"text":"hello"'*'"type":"image","url":"data:image/png;base64,AQID"'*'"model":"fixture-model"'*'"threadId":"old"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"old","turn":{"id":"server-turn"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"old","turnId":"server-turn","itemId":"reply","delta":"Hi"}}'
      printf '%s\n' '{"method":"item/completed","params":{"threadId":"old","turnId":"server-turn","item":{"id":"reply","type":"agentMessage","text":"Hi there"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"old","turn":{"id":"server-turn","status":"completed"}}}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{
		Resume: "old", Cwd: t.TempDir(), PermissionMode: "auto", Model: "fixture-model", Effort: "xhigh",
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
				if event.Model != "fixture-model" {
					t.Fatalf("effective model = %q", event.Model)
				}
			case SessionReady:
				if event.SessionID != "old" {
					t.Fatalf("resumed session = %q", event.SessionID)
				}
			case ModelList:
				if len(event.Models) != 1 || !event.Models[0].IsDefault ||
					!slices.Equal(event.Models[0].ReasoningEfforts, []string{"medium", "xhigh"}) {
					t.Fatalf("model catalog = %+v", event.Models)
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
				t.Fatal("no terminal result")
			}
			switch event.Kind {
			case TextDelta:
				delta = event
			case TextFinal:
				final = event
			case TurnEnd:
				if event.SessionID != "old" || event.Status != Completed || event.TurnID != "local-turn" || delta.Text != "Hi" || delta.ReplyID != final.ReplyID || final.Text != "Hi there" {
					t.Fatalf("delta=%+v final=%+v terminal=%+v", delta, final, event)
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

func TestCodexSendsImageWithoutText(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"images"}}}';;
    *'"method":"model/list"'*) ;;
    *'"method":"turn/start"'*'"input":[{"type":"image","url":"data:image/png;base64,AQID"}]'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"images","turn":{"id":"image-turn"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"images","turn":{"id":"image-turn","status":"completed"}}}'
      ;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(ctx, TurnInput{
		ID: "image-only", Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}},
	}); err != nil {
		t.Fatal(err)
	}
	for event := range session.Events() {
		if event.Kind == TurnEnd {
			if event.Status != Completed || event.TurnID != "image-only" {
				t.Fatalf("image turn = %+v", event)
			}
			return
		}
	}
	t.Fatal("image turn did not complete")
}

func TestCodexAutoReviewKeepsManualApprovalBridge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*'"approvalPolicy":"on-request"'*'"approvalsReviewer":"auto_review"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"t1"}}}';;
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
	if err := session.Send(ctx, TurnInput{ID: "turn-1", Text: "run echo"}); err != nil {
		t.Fatal(err)
	}
	var final Event
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			switch event.Kind {
			case TextFinal:
				final = event
			case TurnEnd:
				if final.Text != "hi" || event.Status != Completed {
					t.Fatalf("final=%+v end=%+v", final, event)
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

func TestCodexStopBeforeNativeTurnDoesNotDeadlock(t *testing.T) {
	startedFile := filepath.Join(t.TempDir(), "turn_started")
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"id":%s,"result":{"userAgent":"fixture"}}\n' "$id";;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*) printf '{"id":%s,"result":{"thread":{"id":"t-stop"}}}\n' "$id";;
    *'"method":"model/list"'*) printf '{"id":%s,"result":{"data":[]}}\n' "$id";;
    *'"method":"turn/start"'*)
      : > "`+startedFile+`"
      sleep 0.15
      printf '{"id":%s,"result":{"turn":{"id":"native-1"}}}\n' "$id"
      ;;
    *'"method":"turn/interrupt"'*)
      printf '{"id":%s,"result":{}}\n' "$id"
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"t-stop","turn":{"id":"native-1","status":"interrupted"}}}'
      ;;
  esac
done
`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	sendErr := make(chan error, 1)
	go func() {
		sendErr <- session.Send(ctx, TurnInput{ID: "turn-1", Text: "hi"})
	}()

	for {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for turn/start: %v", ctx.Err())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	if err := session.Stop(ctx, "turn-1"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := <-sendErr; err != nil {
		t.Fatalf("Send: %v", err)
	}

	for {
		select {
		case ev, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			if ev.Kind == TurnEnd {
				if ev.Status != Canceled {
					t.Fatalf("TurnEnd status = %v, want Canceled", ev.Status)
				}
				return
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for canceled TurnEnd: %v", ctx.Err())
		}
	}
}

func TestCodexRequestUserInputEmitsAskUserQuestionAndAnswersByID(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	s := &codexSession{
		process:        &process{ctx: context.Background(), stdin: pw, events: make(chan Event, 8)},
		waiting:        make(map[string]func(codexRPC)),
		permissionMode: "auto",
	}

	s.respond(codexRPC{
		ID:     json.RawMessage(`9`),
		Method: "item/tool/requestUserInput",
		Params: json.RawMessage(`{"threadId":"t1","turnId":"turn1","itemId":"item1","isBlocking":true,"questions":[{"id":"q-mode","header":"模式","question":"选哪种？","options":[{"label":"A","description":"desc A"}]}]}`),
	})

	ev := <-s.events
	if ev.Kind != PermissionRequest || ev.ToolName != "AskUserQuestion" || ev.RequestID == 0 {
		t.Fatalf("event = %+v", ev)
	}

	written := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(pr).ReadString('\n')
		written <- line
	}()

	if err := s.AnswerQuestion(ev.RequestID, map[string]string{"选哪种？": "A"}); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	line := <-written
	var rpc codexRPC
	if err := json.Unmarshal([]byte(line), &rpc); err != nil {
		t.Fatalf("unmarshal response: %v (%s)", err, line)
	}
	var res struct {
		Answers map[string]struct {
			Answers []string `json:"answers"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(rpc.Result, &res); err != nil {
		t.Fatalf("unmarshal result: %v (%s)", err, rpc.Result)
	}
	if got := res.Answers["q-mode"].Answers; len(got) != 1 || got[0] != "A" {
		t.Fatalf("answers = %+v", res.Answers)
	}
}

func TestCodexRefreshCommandsFromSkillsListAndInvokesSkill(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"thread/start"'*) printf '%s\n' '{"id":2,"result":{"thread":{"id":"t-cmd"}}}';;
    *'"method":"model/list"'*) printf '%s\n' '{"id":3,"result":{"data":[]}}';;
    *'"method":"skills/list"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{"data":[{"cwd":"/tmp","skills":[{"name":"lead","description":"Full lead desc","shortDescription":"Lead agents","path":"/skills/lead/SKILL.md","enabled":true},{"name":"disabled","description":"Off","path":"/skills/off/SKILL.md","enabled":false},{"name":"/review","description":"Fallback review","interface":{"shortDescription":"Review diff"},"path":"/skills/review/SKILL.md","enabled":true}]}]}}\n' "$req_id"
      ;;
    *'"method":"turn/start"'*'"name":"lead","path":"/skills/lead/SKILL.md","type":"skill"'*'"text":"check status"'*)
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"t-cmd","turn":{"id":"st-cmd"}}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"t-cmd","turn":{"id":"st-cmd","status":"completed"}}}'
      ;;
    *'"method":"turn/start"'*) exit 13;;
    *) exit 12;;
  esac
done
`)
	session, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	refresher, ok := session.(interface{ RefreshCommands() error })
	if !ok {
		t.Fatal("Codex session does not implement RefreshCommands")
	}
	if err := refresher.RefreshCommands(); err != nil {
		t.Fatal(err)
	}
	var gotCmds bool
	for !gotCmds {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before CommandList")
			}
			if event.Kind != CommandList {
				continue
			}
			if len(event.Commands) != 2 ||
				event.Commands[0].Name != "lead" || event.Commands[0].Description != "Lead agents" ||
				event.Commands[1].Name != "review" || event.Commands[1].Description != "Review diff" {
				t.Fatalf("commands = %+v", event.Commands)
			}
			gotCmds = true
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	if err := session.Send(ctx, TurnInput{ID: "t1", Text: "/lead check status"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("events closed before TurnEnd")
			}
			if event.Kind == TurnEnd {
				if event.Status != Completed {
					t.Fatalf("turn end = %+v", event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
