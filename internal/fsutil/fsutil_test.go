package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

type sampleRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func TestWriteJSONAtomicAndReadJSONLines(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "sub", "state.json")
	if err := WriteJSONAtomic(jsonPath, 0o600, sampleRecord{ID: "1", Name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("perm = %v, want 0600", got)
	}

	// TailIsolate: partial line is isolated on next append and skipped on read.
	isolatePath := filepath.Join(dir, "isolate.jsonl")
	if err := os.WriteFile(isolatePath, []byte(`{"id":"1","name":"one"}`+"\n"+`{"id":"2","name":"trunc`), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := ReadJSONLines[sampleRecord](isolatePath, TailIsolate)
	if err != nil || len(items) != 1 || items[0].ID != "1" {
		t.Fatalf("isolate read before repair = %+v, %v", items, err)
	}
	if err := AppendJSONLine(isolatePath, sampleRecord{ID: "3", Name: "three"}, TailIsolate); err != nil {
		t.Fatal(err)
	}
	items, err = ReadJSONLines[sampleRecord](isolatePath, TailIsolate)
	if err != nil || len(items) != 2 || items[0].ID != "1" || items[1].ID != "3" {
		t.Fatalf("isolate read after append = %+v, %v", items, err)
	}

	// TailTruncate: partial tail is truncated on RepairTail/AppendJSONLine; middle corrupt line errors.
	truncPath := filepath.Join(dir, "trunc.jsonl")
	if err := os.WriteFile(truncPath, []byte(`{"id":"1","name":"one"}`+"\n"+`{"id":"2","name":"trunc`), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err = ReadJSONLines[sampleRecord](truncPath, TailTruncate)
	if err != nil || len(items) != 1 || items[0].ID != "1" {
		t.Fatalf("truncate read partial tail = %+v, %v", items, err)
	}
	if err := AppendJSONLine(truncPath, sampleRecord{ID: "3", Name: "three"}, TailTruncate); err != nil {
		t.Fatal(err)
	}
	items, err = ReadJSONLines[sampleRecord](truncPath, TailTruncate)
	if err != nil || len(items) != 2 || items[1].ID != "3" {
		t.Fatalf("truncate read after append = %+v, %v", items, err)
	}
	if err := os.WriteFile(truncPath, []byte(`{"id":"1","name":"one"}`+"\n{bad}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJSONLines[sampleRecord](truncPath, TailTruncate); err == nil {
		t.Fatal("expected error for complete corrupt line under TailTruncate")
	}
}
