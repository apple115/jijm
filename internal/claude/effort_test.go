package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartCarriesInheritedEffortFromSettings(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{
		"CLAUDE_CODE_EFFORT_LEVEL":"xhigh",
		"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425"
	}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(t.TempDir(), "inherited.sh")
	script := `#!/bin/sh
IFS= read -r line
printf '{"type":"event","event":%s}\n' "$line"
while IFS= read -r other; do
 case "$other" in
  *'"type":"close"'*) exit 0 ;;
 esac
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var start command
	if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &start); err != nil {
		t.Fatal(err)
	}
	if start.Type != "start" || start.Effort != "" || start.InheritedEffort != "xhigh" {
		t.Fatalf("start %+v", start)
	}
}

func TestEffortWireStartControlAndReadback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "effort.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
  *'"type":"close"'*) exit 0 ;;
  *) printf '{"type":"event","event":%s}\n' "$line" ;;
 esac
 case "$line" in
  *'"type":"set_effort"'*) printf '%s\n' '{"type":"effort","request_id":7,"selected":"max","known":true,"effective":"low"}' ;;
 esac
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path, Resume: "saved", Effort: "xhigh"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var start command
	if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &start); err != nil {
		t.Fatal(err)
	}
	if start.Effort != "xhigh" || start.Resume != "saved" {
		t.Fatalf("start %+v", start)
	}
	for _, value := range []string{"max", ""} {
		if err := s.SetEffort(value, 7); err != nil {
			t.Fatal(err)
		}
		var cmd command
		if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &cmd); err != nil {
			t.Fatal(err)
		}
		if cmd.Type != "set_effort" || cmd.Effort != value || cmd.RequestID != 7 {
			t.Fatalf("control %+v", cmd)
		}
		m := waitMessage(t, s.Events())
		if m.Type != "effort" || !m.Known || m.Effective == nil || *m.Effective != "low" || m.Selected == nil || *m.Selected != "max" || m.RequestID != 7 {
			t.Fatalf("readback %+v", m)
		}
	}
}
