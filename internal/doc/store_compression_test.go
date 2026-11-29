package doc

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"
)

const testSnapshotMagic = "JIJMZ1\n"

func largeChatDoc(t *testing.T) *ChatDoc {
	t.Helper()
	c := NewChatDoc("c1")
	add := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "tool", "author": "a", "created_ms": int64(1000),
	})
	if err := c.Apply(add); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("tool output line with repeated content\n", 5000)
	txt := mustOp(t, "chat-c1", "a", 2, HLC{MS: 101}, "item.text", map[string]any{
		"id": "i1", "device": "a", "seq": uint64(1), "hlc": HLC{MS: 101}, "text": text,
	})
	if err := c.Apply(txt); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSaveChatCompressesLargeSnapshot(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := largeChatDoc(t)
	plain, err := json.MarshalIndent(c.Snapshot(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.chatSnapshotPath("c1"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte(testSnapshotMagic)) {
		t.Fatalf("large snapshot is not compressed, prefix %q", data[:min(8, len(data))])
	}
	if len(data) >= len(plain)/2 {
		t.Fatalf("compressed snapshot is %d bytes, plain is %d", len(data), len(plain))
	}
	loaded, err := s.LoadChat("c1")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := loaded.Items["i1"].MaterializedText(), c.Items["i1"].MaterializedText(); got != want {
		t.Fatalf("loaded text differs: got %d bytes, want %d", len(got), len(want))
	}
}

func TestSaveWorkspaceCompressesLargeSnapshot(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace("ws", 1000)
	name := strings.Repeat("project name ", 5000)
	op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "host_id": "h1", "name": name, "path": "/p", "created_at": int64(1000),
	})
	if err := w.Apply(op); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveWorkspace(w); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.workspaceSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte(testSnapshotMagic)) {
		t.Fatalf("large workspace snapshot is not compressed, prefix %q", data[:min(8, len(data))])
	}
	loaded, err := s.LoadWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Projects["p1"].Name; got != name {
		t.Fatalf("loaded name differs: got %d bytes, want %d", len(got), len(name))
	}
}

func TestSaveChatKeepsSmallSnapshotPlain(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := NewChatDoc("c1")
	add := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
	})
	if err := c.Apply(add); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.chatSnapshotPath("c1"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("{")) {
		t.Fatalf("small snapshot should stay plain JSON, prefix %q", data[:min(8, len(data))])
	}
}

func TestLoadChatReadsPlainSnapshot(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := NewChatDoc("c1")
	add := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
	})
	if err := c.Apply(add); err != nil {
		t.Fatal(err)
	}
	plain, err := json.MarshalIndent(c.Snapshot(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.chatSnapshotPath("c1"), plain, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadChat("c1")
	if err != nil {
		t.Fatalf("load plain snapshot: %v", err)
	}
	if _, ok := loaded.Items["i1"]; !ok {
		t.Fatal("plain snapshot lost item i1")
	}
}

func TestLoadChatRecoversCorruptCompressedSnapshot(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := largeChatDoc(t)
	if err := s.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	path := s.chatSnapshotPath("c1")
	if err := os.WriteFile(path, append([]byte(testSnapshotMagic), []byte("not a zstd frame")...), 0600); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous) })

	loaded, err := s.LoadChat("c1")
	if err != nil {
		t.Fatalf("recover from backup: %v", err)
	}
	if got, want := loaded.Items["i1"].MaterializedText(), c.Items["i1"].MaterializedText(); got != want {
		t.Fatalf("recovered text differs: got %d bytes, want %d", len(got), len(want))
	}
	if !strings.Contains(logged.String(), "backup") {
		t.Fatalf("recovery was not logged: %q", logged.String())
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatalf("corrupt primary was not preserved: %v", err)
	}
}
