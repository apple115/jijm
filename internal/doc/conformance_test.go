package doc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type conformanceVector struct {
	Name     string          `json:"name"`
	Doc      string          `json:"doc"`
	Initial  json.RawMessage `json:"initial"`
	Ops      []Op            `json:"ops"`
	Expected json.RawMessage `json:"expected"`
}

func TestConformanceVectors(t *testing.T) {
	files, err := filepath.Glob("testdata/conformance/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 6 {
		t.Fatalf("found %d conformance vectors, want at least 6", len(files))
	}
	for _, file := range files {
		file := file
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var vector conformanceVector
			if err := json.Unmarshal(data, &vector); err != nil {
				t.Fatalf("decode vector: %v", err)
			}
			if vector.Name == "" || len(vector.Initial) == 0 || len(vector.Expected) == 0 {
				t.Fatalf("vector is missing name, initial or expected")
			}
			switch vector.Doc {
			case "workspace":
				w := NewWorkspace("", 0)
				if err := json.Unmarshal(vector.Initial, w); err != nil {
					t.Fatalf("decode initial workspace: %v", err)
				}
				for i, op := range vector.Ops {
					if err := w.Apply(op); err != nil {
						t.Fatalf("apply op %d (%s): %v", i, op.Type, err)
					}
				}
				assertSnapshotJSON(t, w.Snapshot(), vector.Expected)
			case "chat":
				var head struct {
					ChatID string `json:"chat_id"`
				}
				if err := json.Unmarshal(vector.Initial, &head); err != nil {
					t.Fatalf("decode initial chat header: %v", err)
				}
				if head.ChatID == "" {
					t.Fatal("initial chat has no chat_id")
				}
				c := NewChatDoc(head.ChatID)
				if err := json.Unmarshal(vector.Initial, c); err != nil {
					t.Fatalf("decode initial chat: %v", err)
				}
				for i, op := range vector.Ops {
					if err := c.Apply(op); err != nil {
						t.Fatalf("apply op %d (%s): %v", i, op.Type, err)
					}
				}
				assertSnapshotJSON(t, c.Snapshot(), vector.Expected)
			default:
				t.Fatalf("unknown vector doc %q", vector.Doc)
			}
		})
	}
}

func assertSnapshotJSON(t *testing.T, got any, wantJSON json.RawMessage) {
	t.Helper()
	gotData, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var gotAny, wantAny any
	if err := json.Unmarshal(gotData, &gotAny); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if err := json.Unmarshal(wantJSON, &wantAny); err != nil {
		t.Fatalf("decode expected: %v", err)
	}
	if !reflect.DeepEqual(gotAny, wantAny) {
		t.Fatalf("snapshot mismatch\n got: %s\nwant: %s", prettyJSON(gotData), prettyJSON(wantJSON))
	}
}

func prettyJSON(data []byte) string {
	var out bytes.Buffer
	if err := json.Indent(&out, data, "", "  "); err != nil {
		return string(data)
	}
	return out.String()
}
