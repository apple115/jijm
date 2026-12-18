package hostcore

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/localstore"
)

func waitPosted(t *testing.T, posted <-chan func(), timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if cond() {
			return true
		}
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			return cond()
		}
	}
}

func drainPosted(posted <-chan func()) {
	for {
		select {
		case fn := <-posted:
			fn()
		default:
			return
		}
	}
}

func shellClaimEvent(id, command string) engine.Event {
	data, _ := json.Marshal(map[string]string{"command": command})
	return engine.Event{ToolID: id, ToolName: "Bash", Data: data}
}

func TestWorkspaceMonitorRecordsLiveFileEdits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 32)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c := &runtimeSession{
		meta:  core.Chat{ID: "c1"},
		items: []core.ChatItem{{ID: "tool:t1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash", ToolDone: true, ToolOK: true}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"c1": c}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c, shellClaimEvent("t1", "python3 - <<'EOF'\np='a.go'\nopen(p,'w').write('x')\nEOF"))

	if err := os.WriteFile(path, []byte("one\nthree\nadded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) >= 1 }) {
		t.Fatal("monitor did not record the first edit in time")
	}
	first := c.items[0].Files[0]
	if !first.Tool || !first.Counted || first.Added != 2 || first.Deleted != 1 || !strings.Contains(first.Patch, "-two") || !strings.Contains(first.Patch, "+three") {
		t.Fatalf("first monitored ref = %+v", first)
	}
	if first.Confidence != "scoped" || first.BeforeSnapshot == "" || first.AfterSnapshot == "" ||
		first.BeforeText != "one\ntwo\n" || first.AfterText != "one\nthree\nadded\n" {
		t.Fatalf("first snapshot/confidence = %+v", first)
	}
	if data, ok := rt.snapshots().get(first.BeforeSnapshot); !ok || string(data) != "one\ntwo\n" {
		t.Fatalf("before snapshot bytes = %q ok=%v", data, ok)
	}

	if err := os.WriteFile(path, []byte("one\nfour\nadded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) >= 2 }) {
		t.Fatal("monitor did not record the second edit in time")
	}
	second := c.items[0].Files[1]
	if strings.Contains(second.Patch, "-two") || !strings.Contains(second.Patch, "-three") || !strings.Contains(second.Patch, "+four") {
		t.Fatalf("second patch did not diff against the previous live version: %s", second.Patch)
	}
}

func TestWorkspaceMonitorRecordsStructuredEditAsObservation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c := &runtimeSession{
		meta:  core.Chat{ID: "c1"},
		items: []core.ChatItem{{ID: "tool:e1", DocID: "d1", Kind: core.ChatTool, ToolName: "Edit"}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"c1": c}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c, engine.Event{ToolID: "e1", ToolName: "Edit", Data: json.RawMessage(`{"path":"a.go","oldText":"two","newText":"three"}`)})
	if err := os.WriteFile(path, []byte("one\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) >= 1 }) {
		t.Fatal("monitor did not record the structured edit observation")
	}
	if got := c.items[0].Files[0]; !strings.Contains(got.Patch, "-two") || !strings.Contains(got.Patch, "+three") || got.Added != 1 || got.Deleted != 1 || got.Confidence != "exact" {
		t.Fatalf("structured edit observation = %+v", got)
	}
}

func TestWorkspaceMonitorIsolatesConcurrentAgentsFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "manual.go"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("one\ntwo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	posted := make(chan func(), 32)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	c2 := &runtimeSession{meta: core.Chat{ID: "c2"}, items: []core.ChatItem{{ID: "tool:c2", DocID: "d2", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1, "c2": c2}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", "python3 - <<'EOF'\nopen('a.go','w').write('x')\nEOF"))
	rt.noteWorkspaceToolStart(c2, shellClaimEvent("c2", "python3 - <<'EOF'\nopen('b.go','w').write('x')\nEOF"))

	for name, text := range map[string]string{
		"a.go": "one\nAGENT_ONE\n", "b.go": "one\nAGENT_TWO\n", "manual.go": "one\nMANUAL\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool {
		return len(c1.items[0].Files) >= 1 && len(c2.items[0].Files) >= 1
	}) {
		t.Fatal("monitor did not deliver both agents' changes")
	}
	drainPosted(posted)
	if len(c1.items[0].Files) != 1 || c1.items[0].Files[0].Path != "a.go" || !strings.Contains(c1.items[0].Files[0].Patch, "+AGENT_ONE") {
		t.Fatalf("agent one got foreign files: %+v", c1.items[0].Files)
	}
	if len(c2.items[0].Files) != 1 || c2.items[0].Files[0].Path != "b.go" || !strings.Contains(c2.items[0].Files[0].Patch, "+AGENT_TWO") {
		t.Fatalf("agent two got foreign files: %+v", c2.items[0].Files)
	}
}

func TestWorkspaceMonitorSkipsAmbiguousSharedPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.go")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	c2 := &runtimeSession{meta: core.Chat{ID: "c2"}, items: []core.ChatItem{{ID: "tool:c2", DocID: "d2", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1, "c2": c2}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	command := "python3 - <<'EOF'\nopen('shared.go','w').write('x')\nEOF"
	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", command))
	rt.noteWorkspaceToolStart(c2, shellClaimEvent("c2", command))
	if err := os.WriteFile(path, []byte("one\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	drainPosted(posted)
	if len(c1.items[0].Files) != 0 || len(c2.items[0].Files) != 0 {
		t.Fatalf("shared path attributed to one agent: c1=%+v c2=%+v", c1.items[0].Files, c2.items[0].Files)
	}
}

func TestWorkspaceMonitorInferredOnlyWhenSoleWriter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	// No filename literal in the command: it can only be inferred, and only
	// while no other writer claim is live in this workspace.
	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", `python3 -c "open('x','w').write('go')"`))
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c1.items[0].Files) >= 1 }) {
		t.Fatal("sole-writer fallback did not record generated.go")
	}
	if got := c1.items[0].Files[0]; got.Confidence != "inferred" || got.Path != "generated.go" {
		t.Fatalf("inferred ref = %+v", got)
	}
}

func TestWorkspaceMonitorInferredSkipsWithConcurrentWriter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.go"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	c2 := &runtimeSession{meta: core.Chat{ID: "c2"}, items: []core.ChatItem{{ID: "tool:c2", DocID: "d2", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1, "c2": c2}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", `python3 -c "open('x','w').write('go')"`))
	rt.noteWorkspaceToolStart(c2, shellClaimEvent("c2", "python3 - <<'EOF'\nopen('other.go','w').write('x')\nEOF"))
	// generated.go is unclaimed; with c2 also writing, it must not be
	// assigned to c1.
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	drainPosted(posted)
	if len(c1.items[0].Files) != 0 {
		t.Fatalf("concurrent fallback attributed unclaimed file: %+v", c1.items[0].Files)
	}
	if len(c2.items[0].Files) != 1 || c2.items[0].Files[0].Path != "other.go" {
		t.Fatalf("concurrent scoped claim = %+v", c2.items[0].Files)
	}
}

// TestWorkspaceMonitorRealBashPythonEdits runs the exact kind of Bash calls
// the real agent uses (cat heredoc, python3 pathlib write_text, gofmt, append)
// through a shell and checks the journal follows each tool call with the right
// before/after snapshot.
func TestWorkspaceMonitorRealBashPythonEdits(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 64)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c := &runtimeSession{
		meta: core.Chat{ID: "chat-real"},
		items: []core.ChatItem{
			{ID: "tool:t1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"},
			{ID: "tool:t2", DocID: "d2", Kind: core.ChatTool, ToolName: "Bash"},
			{ID: "tool:t3", DocID: "d3", Kind: core.ChatTool, ToolName: "Bash"},
		},
		turn: &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"chat-real": c}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	runTool := func(index int, id, command string) core.ChatFileRef {
		t.Helper()
		ev := engine.Event{ToolName: "Bash", ToolID: id, Data: mustJSON(t, map[string]any{"command": command})}
		rt.noteWorkspaceToolStart(c, ev)
		cmd := exec.Command("bash", "-c", command)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed: %v\n%s", id, err, out)
		}
		rt.noteWorkspaceToolEnd(c, ev)
		if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[index].Files) > 0 }) {
			t.Fatalf("%s was not recorded", id)
		}
		return c.items[index].Files[0]
	}

	createCmd := `cat > internal/app/chat_workspace_observe.go <<'EOF'
package app

type observedWorkspaceState struct {
	chatID, sig string
}

func observedWorkspaceSignature() string {
	walk := func(x any) {}
	_ = walk
	return "sig"
}
EOF`
	first := runTool(0, "t1", createCmd)
	if first.Path != "internal/app/chat_workspace_observe.go" || first.BeforeSnapshot != changeSnapshotMissing ||
		first.Confidence != "scoped" || first.Added == 0 || first.Deleted != 0 ||
		!strings.Contains(first.AfterText, "observedWorkspaceSignature") || first.BeforeText != "" {
		t.Fatalf("create ref = %+v", first)
	}

	pythonCmd := `python3 - <<'PY'
from pathlib import Path
p=Path('internal/app/chat_workspace_observe.go')
s=p.read_text()
s=s.replace('''	walk := func(x any) {}''','''	var walk func(any)
	walk = func(x any) {}''')
p.write_text(s)
PY`
	second := runTool(1, "t2", pythonCmd)
	if second.Path != first.Path || second.BeforeSnapshot == changeSnapshotMissing || second.BeforeSnapshot != first.AfterSnapshot ||
		!strings.Contains(second.BeforeText, "\twalk := func(x any) {}") ||
		!strings.Contains(second.AfterText, "\tvar walk func(any)\n\twalk = func(x any) {}") ||
		second.Added != 2 || second.Deleted != 1 {
		t.Fatalf("python edit ref = %+v", second)
	}

	appendCmd := `cat >> internal/app/chat_workspace_observe.go <<'EOF'

// done
EOF`
	third := runTool(2, "t3", appendCmd)
	if third.Path != first.Path || third.BeforeSnapshot != second.AfterSnapshot ||
		!strings.Contains(third.AfterText, "// done") || third.Added != 2 || third.Deleted != 0 {
		t.Fatalf("append ref = %+v", third)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWorkspaceMonitorUsesRuntimeCwdForBotHomeProject(t *testing.T) {
	docs, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	if err := docs.UpsertProject(core.Project{ID: "bot-home", Name: "jijm迭代", BotHome: true}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "internal", "app", "chat_desk.go")
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Docs: docs, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c := &runtimeSession{
		meta:  core.Chat{ID: "chat-home", ProjectID: "bot-home"},
		items: []core.ChatItem{{ID: "tool:t1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"chat-home": c}
	if cwd, ok := rt.localTurnCwd(c.meta); !ok || cwd != filepath.Clean(dir) {
		t.Fatalf("localTurnCwd = %q ok=%v, want runtime cwd %q", cwd, ok, dir)
	}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	cmd := `python3 - <<'PY'
from pathlib import Path
p = Path('internal/app/chat_desk.go')
p.write_text('new\n')
PY`
	ev := engine.Event{ToolName: "Bash", ToolID: "t1", Data: mustJSON(t, map[string]any{"command": cmd})}
	rt.noteWorkspaceToolStart(c, ev)
	run := exec.Command("bash", "-c", cmd)
	run.Dir = dir
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("python edit failed: %v\n%s", err, out)
	}
	rt.noteWorkspaceToolEnd(c, ev)
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) == 1 }) {
		t.Fatal("bot-home python edit was not recorded")
	}
	if got := c.items[0].Files[0]; got.Path != "internal/app/chat_desk.go" || got.BeforeText != "old\n" || got.AfterText != "new\n" {
		t.Fatalf("bot-home ref = %+v", got)
	}
}

func TestWorkspaceMonitorAttributesAfterChatReload(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal/app"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "internal/app/x.go")
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	docs, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	if err := docs.UpsertProject(core.Project{ID: "p1", Name: "p", Path: dir}); err != nil {
		t.Fatal(err)
	}
	rt := NewChatRuntime(SessionConfig{Cwd: os.Getenv("HOME"), Docs: docs, Post: func(fn func()) { fn() }})
	c := &runtimeSession{meta: core.Chat{ID: "c1", ProjectID: "p1"}, turn: &runtimeTurn{}, docIDs: map[string]string{}, toolDocIDs: map[string]string{}}
	rt.chats["c1"] = c
	cmd := "python3 - <<'PY'\nfrom pathlib import Path\nPath('internal/app/x.go').write_text('new\\n')\nPY"
	eventData, err := json.Marshal(map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	start := engine.Event{Kind: engine.ToolStart, ToolID: "call_x", ToolName: "Bash", Data: eventData}
	rt.applyToolStart(c, start)
	if len(rt.workspaceClaims) != 1 {
		t.Fatalf("claims = %d", len(rt.workspaceClaims))
	}
	if claim := rt.workspaceClaims[0]; claim.itemID == "tool:call_x" || claim.itemID == "" {
		t.Fatalf("claim should use stable doc id, got %q", claim.itemID)
	}
	// A document refresh during the call replaces runtime item IDs with
	// doc:<id>. Completion and change attribution must still find the row.
	loaded, err := docs.LoadChatItems("c1")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("reload items = %d err=%v", len(loaded), err)
	}
	c.items = loaded
	old := workspaceFileVersion{ok: true, exists: true, data: []byte("old\n")}
	nw := workspaceFileVersion{ok: true, exists: true, data: []byte("new\n")}
	abs := filepath.Join(workspaceCanonicalPath(dir), "internal/app/x.go")
	change := workspaceChange{abs: abs, rel: "internal/app/x.go", before: old, after: nw}
	change.beforeRef = rt.snapshotRef(old)
	change.afterRef = rt.snapshotRef(nw)
	rt.applyMonitoredChanges(dir, []workspaceChange{change})
	if len(c.items[0].Files) != 1 || c.items[0].Files[0].Path != "internal/app/x.go" || c.items[0].Files[0].BeforeText != "old\n" {
		t.Fatalf("attributed files after reload = %+v", c.items[0].Files)
	}
	rt.applyToolEnd(c, engine.Event{Kind: engine.ToolEnd, ToolID: "call_x", Data: json.RawMessage(`"ok"`), Status: engine.Completed})
	if !c.items[0].ToolDone || c.items[0].ToolSummary != "ok" {
		t.Fatalf("tool completion after reload = done:%v summary:%q", c.items[0].ToolDone, c.items[0].ToolSummary)
	}
	persisted, err := docs.LoadChatItems("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 1 || len(persisted[0].Files) != 1 || !persisted[0].ToolDone {
		t.Fatalf("persisted item = %+v", persisted)
	}
}

func TestWorkspaceMonitorLinePatch(t *testing.T) {
	patch, added, deleted := workspaceLinePatch("a.go", "one\ntwo\n", "one\nthree\nadded\n")
	if added != 2 || deleted != 1 || !strings.Contains(patch, "@@ -1,2 +1,3 @@") ||
		!strings.Contains(patch, "-two") || !strings.Contains(patch, "+three") || !strings.Contains(patch, "+added") {
		t.Fatalf("patch = %s (+%d -%d)", patch, added, deleted)
	}
}
