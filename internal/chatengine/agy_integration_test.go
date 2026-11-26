package chatengine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgyIntegrationRealCLI is the drift check for the installed agy CLI: the
// fixture tests encode its current ACP handshake and frame shapes, and this
// one proves the real binary still accepts them, including interactive
// permission approval via session/request_permission.
func TestAgyIntegrationRealCLI(t *testing.T) {
	if os.Getenv("JIJM_AGY_INTEGRATION") != "1" {
		t.Skip("set JIJM_AGY_INTEGRATION=1 to run against the installed agy")
	}
	bin, err := Find(Agy)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// Leave PermissionMode empty ("default") so run_command triggers a real
	// session/request_permission round-trip, which agySession auto-approves.
	session, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	if err := session.Send(ctx, TurnInput{ID: "real-1", Text: "Use run_command to run: echo jijm-agy-ok. Reply with its output."}); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var gotModels bool
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatalf("events closed: text=%q", text.String())
			}
			switch event.Kind {
			case ModelList:
				gotModels = len(event.Models) > 0
			case TextDelta:
				text.WriteString(event.Text)
			case TurnEnd:
				if event.TurnID != "real-1" || event.Status != Completed {
					t.Fatalf("terminal=%+v text=%q", event, text.String())
				}
				if !gotModels {
					t.Fatal("expected non-empty ModelList from agy acp")
				}
				if !strings.Contains(text.String(), "jijm-agy-ok") {
					t.Fatalf("reply text = %q", text.String())
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
