package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestContextUsageAfterCompletedTurn(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
IFS= read -r prompt || exit 1
printf '%s\n' '{"type":"result","subtype":"success","uuid":"turn-one","num_turns":1}'
IFS= read -r request || exit 1
case "$request" in
  *get_context_usage*jijm-context-turn-one*|*jijm-context-turn-one*get_context_usage*) ;;
  *) exit 2 ;;
esac
printf '%s\n' '{"type":"control_response","response":{"request_id":"jijm-context-turn-one","subtype":"success","response":{"totalTokens":20000,"maxTokens":100000,"apiUsage":{"input_tokens":1000,"cache_read_input_tokens":19000}}}}'
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_CLAUDE", bin)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	model, err := Start(ctx, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	if err := model.Turn(ctx, "Test"); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatal("context snapshot timed out")
		case event, ok := <-model.Events():
			if !ok {
				t.Fatal("CLI closed before reporting context usage")
			}
			if event.Type != "context_snapshot" {
				continue
			}
			id, usage := DecodeContextUsage(event.Event)
			if id != "jijm-context-turn-one" || usage == nil || usage.MaxTokens != 100000 || usage.APIUsage == nil || usage.APIUsage.CacheRead != 19000 {
				t.Fatalf("unexpected snapshot %q %+v", id, usage)
			}
			return
		}
	}
}
