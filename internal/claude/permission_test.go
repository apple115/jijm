package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPermissionModeWireStartControlsAndFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permission.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
  *'"type":"close"'*) exit 0 ;;
  *) printf '{"type":"event","event":%s}\n' "$line" ;;
 esac
 case "$line" in
  *'"type":"set_permission_mode"'*) printf '%s\n' '{"type":"permission_mode","request_id":9,"mode":"acceptEdits"}' ;;
  *'"type":"permission_decision"'*) printf '%s\n' '{"type":"permission_request","request_id":3,"tool_name":"Bash","input":{"command":"npm test"},"prompt":"Claude wants to run npm test","decision_reason":"not pre-approved","blocked_path":"/tmp/out.log"}' ;;
 esac
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path, PermissionMode: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var start command
	if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &start); err != nil {
		t.Fatal(err)
	}
	if start.Type != "start" || start.PermissionMode != "plan" {
		t.Fatalf("start %+v", start)
	}

	if err := s.SetPermissionMode("acceptEdits", 9); err != nil {
		t.Fatal(err)
	}
	var control command
	if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &control); err != nil {
		t.Fatal(err)
	}
	if control.Type != "set_permission_mode" || control.Mode != "acceptEdits" || control.RequestID != 9 ||
		control.PermissionMode != "" {
		t.Fatalf("control %+v", control)
	}
	ack := waitMessage(t, s.Events())
	if ack.Type != "permission_mode" || ack.RequestID != 9 || ack.Mode != "acceptEdits" {
		t.Fatalf("ack %+v", ack)
	}

	for _, allow := range []bool{true, false} {
		if err := s.DecidePermission(3, allow); err != nil {
			t.Fatal(err)
		}
		var decision command
		if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &decision); err != nil {
			t.Fatal(err)
		}
		want := "deny"
		if allow {
			want = "allow"
		}
		if decision.Type != "permission_decision" || decision.RequestID != 3 || decision.Behavior != want {
			t.Fatalf("decision %+v", decision)
		}
		request := waitMessage(t, s.Events())
		if request.Type != "permission_request" || request.RequestID != 3 ||
			request.ToolName != "Bash" || request.Prompt != "Claude wants to run npm test" ||
			request.DecisionReason != "not pre-approved" || request.BlockedPath != "/tmp/out.log" {
			t.Fatalf("request %+v", request)
		}
		var input struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(request.Input, &input); err != nil || input.Command != "npm test" {
			t.Fatalf("input %s: %v", request.Input, err)
		}
	}
}
