package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestComputerFramesDecode checks the wire shape the sidecar uses for one
// built-in computer tool call and its answer.
func TestComputerFramesDecode(t *testing.T) {
	var request Message
	const requestFrame = `{"type":"computer_request","request_id":7,"op":"click","args":{"x":10,"y":20}}`
	if err := json.Unmarshal([]byte(requestFrame), &request); err != nil {
		t.Fatal(err)
	}
	if request.Type != "computer_request" || request.RequestID != 7 || request.Op != "click" {
		t.Fatalf("request frame %+v", request)
	}
	var args struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	if err := json.Unmarshal(request.Args, &args); err != nil || args.X != 10 || args.Y != 20 {
		t.Fatalf("request args %s, err %v", request.Args, err)
	}

	var success Message
	const successFrame = `{"type":"computer_result","request_id":7,"ok":true,"payload":{"text":"done"}}`
	if err := json.Unmarshal([]byte(successFrame), &success); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(success.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if success.Type != "computer_result" || success.RequestID != 7 || !success.OK ||
		payload.Text != "done" || success.Error != "" {
		t.Fatalf("success frame %+v", success)
	}

	var failure Message
	const failureFrame = `{"type":"computer_result","request_id":8,"ok":false,"error":"no mirrored window"}`
	if err := json.Unmarshal([]byte(failureFrame), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.OK || failure.RequestID != 8 || failure.Error != "no mirrored window" {
		t.Fatalf("failure frame %+v", failure)
	}
}

// TestComputerResultEncodesThroughTheSession checks that an answer reaches
// the sidecar with its request id, ok flag, payload and error text. A false
// answer must still carry "ok":false rather than omitting it.
func TestComputerResultEncodesThroughTheSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "computer-sidecar.sh")
	script := `#!/bin/sh
printf '%s\n' '{"type":"ready"}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"computer_result"'*) printf '{"type":"event","event":%s}\n' "$line" ;;
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	waitMessage(t, session.Events()) // ready

	if err := session.ComputerResult(7, false, nil, "no mirrored window"); err != nil {
		t.Fatal(err)
	}
	echo := waitMessage(t, session.Events())
	var failed command
	if err := json.Unmarshal(echo.Event, &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Type != "computer_result" || failed.RequestID != 7 ||
		failed.OK == nil || *failed.OK || failed.Error != "no mirrored window" || failed.Payload != nil {
		t.Fatalf("failed result frame %+v", failed)
	}

	if err := session.ComputerResult(8, true, json.RawMessage(`{"text":"done"}`), ""); err != nil {
		t.Fatal(err)
	}
	echo = waitMessage(t, session.Events())
	var succeeded command
	if err := json.Unmarshal(echo.Event, &succeeded); err != nil {
		t.Fatal(err)
	}
	if succeeded.Type != "computer_result" || succeeded.RequestID != 8 ||
		succeeded.OK == nil || !*succeeded.OK || succeeded.Error != "" ||
		string(succeeded.Payload) != `{"text":"done"}` {
		t.Fatalf("successful result frame %+v", succeeded)
	}
}
