package hostcore

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/gitwatch"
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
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
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[0].Files) >= 1 }) {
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
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[0].Files) >= 2 }) {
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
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
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[0].Files) >= 1 }) {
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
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
	if !waitPosted(t, posted, 15*time.Second, func() bool {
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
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
	deadline := time.Now().Add(15 * time.Second)
	observed := false
	for time.Now().Before(deadline) {
		m := rt.ensureWorkspaceMonitor(dir)
		m.mu.Lock()
		got := string(m.known["shared.go"].data)
		m.mu.Unlock()
		if got == "one\nchanged\n" {
			observed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !observed {
		t.Fatal("monitor did not observe the shared-path change")
	}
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}

	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", `python3 -c "open('x','w').write('go')"`))
	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c1.items[0].Files) >= 1 }) {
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c1 := &runtimeSession{meta: core.Chat{ID: "c1"}, items: []core.ChatItem{{ID: "tool:c1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	c2 := &runtimeSession{meta: core.Chat{ID: "c2"}, items: []core.ChatItem{{ID: "tool:c2", DocID: "d2", Kind: core.ChatTool, ToolName: "Bash"}}, turn: &runtimeTurn{}}
	rt.chats = map[string]*runtimeSession{"c1": c1, "c2": c2}
	m := rt.ensureWorkspaceMonitor(dir)
	if m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c1, shellClaimEvent("c1", `python3 -c "open('x','w').write('go')"`))
	rt.noteWorkspaceToolStart(c2, shellClaimEvent("c2", "python3 - <<'EOF'\nopen('other.go','w').write('x')\nEOF"))

	if err := os.WriteFile(filepath.Join(dir, "generated.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.go"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 15*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		generated, other := m.known["generated.go"], m.known["other.go"]
		return !m.flushing && len(m.pending) == 0 &&
			generated.exists && string(generated.data) == "new\n" &&
			other.exists && string(other.data) == "new\n" &&
			len(c2.items[0].Files) >= 1
	}) {
		t.Fatalf("monitor did not settle: c1=%+v c2=%+v", c1.items[0].Files, c2.items[0].Files)
	}
	drainPosted(posted)
	if len(c1.items[0].Files) != 0 {
		t.Fatalf("concurrent fallback attributed unclaimed file: %+v", c1.items[0].Files)
	}
	if len(c2.items[0].Files) != 1 || c2.items[0].Files[0].Path != "other.go" {
		t.Fatalf("concurrent scoped claim = %+v", c2.items[0].Files)
	}
}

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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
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
		if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[index].Files) > 0 }) {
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
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Docs: docs, Post: func(fn func()) { posted <- fn }})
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
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[0].Files) == 1 }) {
		t.Fatal("bot-home python edit was not recorded")
	}
	got := c.items[0].Files[0]
	if got.Path != "internal/app/chat_desk.go" || got.BeforeSnapshot == "" || got.AfterSnapshot == "" || got.BeforeText != "" || got.AfterText != "" {
		t.Fatalf("bot-home ref = %+v", got)
	}
	if b, err := docs.Blob(got.BeforeSnapshot); err != nil || string(b) != "old\n" {
		t.Fatalf("before blob = %q err=%v", b, err)
	}
	if a, err := docs.Blob(got.AfterSnapshot); err != nil || string(a) != "new\n" {
		t.Fatalf("after blob = %q err=%v", a, err)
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
	if len(c.items[0].Files) != 1 || c.items[0].Files[0].Path != "internal/app/x.go" || c.items[0].Files[0].BeforeSnapshot == "" || c.items[0].Files[0].BeforeText != "" {
		t.Fatalf("attributed files after reload = %+v", c.items[0].Files)
	}
	if b, err := docs.Blob(c.items[0].Files[0].BeforeSnapshot); err != nil || string(b) != "old\n" {
		t.Fatalf("before blob after reload = %q err=%v", b, err)
	}
	rt.applyToolEnd(c, engine.Event{Kind: engine.ToolEnd, ToolID: "call_x", Data: json.RawMessage(`"ok"`), Status: engine.Completed})
	if !c.items[0].ToolDone || c.items[0].ToolSummary != "ok" {
		t.Fatalf("tool completion after reload = done:%v summary:%q", c.items[0].ToolDone, c.items[0].ToolSummary)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		persisted, err := docs.LoadChatItems("c1")
		if err != nil {
			t.Fatal(err)
		}
		if len(persisted) == 1 && len(persisted[0].Files) == 1 && persisted[0].ToolDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("persisted item = %+v", persisted)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type countingSetFieldsStore struct {
	*localstore.Service
	mu sync.Mutex
	n  int
}

func (c *countingSetFieldsStore) SetChatItemFields(chatID, itemID string, fields map[string]any) error {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return c.Service.SetChatItemFields(chatID, itemID, fields)
}

func (c *countingSetFieldsStore) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestWorkspaceMonitorCoalescesFilesFieldPersistence(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	counting := &countingSetFieldsStore{Service: svc}
	rt := NewChatRuntime(SessionConfig{Docs: counting, Post: func(fn func()) { fn() }})
	t.Cleanup(func() {
		rt.Stop()
		_ = svc.Close()
	})
	docID, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatTool, ToolName: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	c := &runtimeSession{
		meta:  core.Chat{ID: "c1"},
		items: []core.ChatItem{{ID: "tool:t1", DocID: docID, Kind: core.ChatTool, ToolName: "Bash"}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"c1": c}

	root := workspaceCanonicalPath(dir)
	claim := &workspaceToolClaim{
		root: root, chatID: "c1", itemID: docID, kind: "scoped",
		start: time.Now(), open: true, exact: map[string]bool{},
	}
	var changes []workspaceChange
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		abs := filepath.Join(root, "pkg", name)
		claim.exact[workspaceCanonicalPath(abs)] = true
		changes = append(changes, workspaceChange{
			abs:    abs,
			rel:    "pkg/" + name,
			before: workspaceFileVersion{ok: true, exists: true, data: []byte("old\n")},
			after:  workspaceFileVersion{ok: true, exists: true, data: []byte("new\n")},
		})
	}
	rt.workspaceClaims = []*workspaceToolClaim{claim}
	rt.applyMonitoredChanges(dir, changes)

	deadline := time.After(15 * time.Second)
	for {
		items, err := svc.LoadChatItems("c1")
		if err == nil && len(items) == 1 && len(items[0].Files) == len(changes) {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("persisted files = %+v, err=%v", items, err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if got := counting.count(); got != 1 {
		t.Fatalf("SetChatItemFields calls = %d, want 1 coalesced write", got)
	}
}

func TestWorkspaceMonitorRealBashVariants(t *testing.T) {

	for _, tool := range []string{"bash", "rg", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable: %v", tool, err)
		}
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal/app"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"internal/app/edit.go": "package app\n\nfunc edit() string {\n\treturn \"old\"\n}\n",
		"internal/app/read.go": "package app\n\nfunc read() string {\n\treturn \"old\"\n}\n",
		"internal/app/fmt.go":  "package app\n\nfunc fmtOne( ){println(\"x\")}\n",
		"internal/app/gone.go": "package app\n\nfunc gone() {}\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	posted := make(chan func(), 128)
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	ids := []string{"t1", "t2", "t3", "t4", "t5", "t6"}
	c := &runtimeSession{meta: core.Chat{ID: "chat-variants"}, turn: &runtimeTurn{}}
	for i, id := range ids {
		c.items = append(c.items, core.ChatItem{ID: "tool:" + id, DocID: "d" + id, Kind: core.ChatTool, ToolName: "Bash"})
		_ = i
	}
	rt.chats = map[string]*runtimeSession{"chat-variants": c}
	if m := rt.ensureWorkspaceMonitor(dir); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	run := func(index int, id, command string) {
		t.Helper()
		ev := engine.Event{ToolName: "Bash", ToolID: id, Data: mustJSON(t, map[string]any{"command": command})}
		rt.noteWorkspaceToolStart(c, ev)
		cmd := exec.Command("bash", "-c", command)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed: %v\n%s", id, err, out)
		}
		rt.noteWorkspaceToolEnd(c, ev)
		_ = index
	}

	run(0, "t1", "sed -n 1,20p internal/app/read.go && rg -n edit internal/app/edit.go")
	time.Sleep(300 * time.Millisecond)
	drainPosted(posted)
	if len(c.items[0].Files) != 0 {
		t.Fatalf("read-only sed/rg claimed files: %+v", c.items[0].Files)
	}

	run(1, "t2", "python3 - <<'EOF'\np='internal/app/edit.go'\ns=open(p).read()\ns=s.replace('\"old\"','\"new\"')\nopen(p,'w').write(s)\nEOF\nsed -n 1,20p internal/app/fmt.go && rg -n gone internal/app/gone.go")
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[1].Files) > 0 }) {
		t.Fatal("python open('w') edit was not recorded")
	}
	editRef := c.items[1].Files[0]
	if len(c.items[1].Files) != 1 || editRef.Path != "internal/app/edit.go" ||
		!strings.Contains(editRef.BeforeText, "return \"old\"") || !strings.Contains(editRef.AfterText, "return \"new\"") ||
		editRef.Confidence != "scoped" {
		t.Fatalf("hybrid python refs = %+v", c.items[1].Files)
	}

	run(2, "t3", "cat > internal/app/zz_activity_shot_test.go <<'EOF'\npackage app\n\nfunc zzActivity() {}\nEOF")
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[2].Files) > 0 }) {
		t.Fatal("new file via cat heredoc was not recorded")
	}
	createRef := c.items[2].Files[0]
	if createRef.Path != "internal/app/zz_activity_shot_test.go" || createRef.BeforeSnapshot != changeSnapshotMissing ||
		createRef.BeforeText != "" || !strings.Contains(createRef.AfterText, "func zzActivity") ||
		createRef.Deleted != 0 || createRef.Added == 0 || createRef.Confidence != "scoped" {
		t.Fatalf("new file ref = %+v", createRef)
	}

	if _, err := exec.LookPath("gofmt"); err == nil {
		run(3, "t4", "gofmt -w internal/app/fmt.go")
		if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[3].Files) > 0 }) {
			t.Fatal("gofmt -w change was not recorded")
		}
		fmtRef := c.items[3].Files[0]
		if fmtRef.Path != "internal/app/fmt.go" || fmtRef.BeforeText == fmtRef.AfterText ||
			fmtRef.Confidence != "scoped" || fmtRef.Added == 0 || fmtRef.Deleted == 0 {
			t.Fatalf("gofmt ref = %+v", fmtRef)
		}
	}

	run(4, "t5", "sed -i.bak 's/old/new/' internal/app/read.go && rm -f internal/app/read.go.bak")
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[4].Files) > 0 }) {
		t.Fatal("sed -i edit was not recorded")
	}
	sedRef := c.items[4].Files[0]
	if sedRef.Path != "internal/app/read.go" || !strings.Contains(sedRef.BeforeText, "\"old\"") ||
		!strings.Contains(sedRef.AfterText, "\"new\"") || sedRef.Confidence != "scoped" {
		t.Fatalf("sed -i ref = %+v", sedRef)
	}

	run(5, "t6", "rm -f internal/app/gone.go")
	if !waitPosted(t, posted, 15*time.Second, func() bool { return len(c.items[5].Files) > 0 }) {
		t.Fatal("rm deletion was not recorded")
	}
	rmRef := c.items[5].Files[0]
	if rmRef.Path != "internal/app/gone.go" || rmRef.AfterSnapshot != changeSnapshotMissing ||
		rmRef.AfterText != "" || rmRef.Added != 0 || rmRef.Deleted == 0 || rmRef.Confidence != "scoped" {
		t.Fatalf("rm ref = %+v", rmRef)
	}
}

func TestWorkspaceCommandTokensScope(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    []string
	}{
		{"read only sed", "cd /repo && sed -n 1,220p internal/app/chat_unread.go", nil},
		{"read only grep rg git diff", "rg -n foo internal/app/a.go && grep bar internal/app/b.go | head -5 && git diff -- internal/app/c.go", nil},
		{"backup suffix is not the source file", "rm -f internal/app/read.go.bak", nil},
		{"python write then sed read", "python3 - <<'EOF'\np='internal/app/written.go'\ns=open(p).read()\nopen(p,'w').write(s)\nEOF\nsed -n 1,20p internal/app/readonly.go", []string{"internal/app/written.go"}},
		{"cat heredoc only target", "cat > internal/app/new.go <<'EOF'\npackage app\n// mentions internal/app/other.go in text\nEOF", []string{"internal/app/new.go"}},
		{"cat append only target", "cat >> internal/app/log.txt <<'EOF'\nsome text internal/app/other.go\nEOF", []string{"internal/app/log.txt"}},
		{"gofmt multiple files", "gofmt -w internal/app/a.go internal/app/b.go && go test ./internal/app", []string{"internal/app/a.go", "internal/app/b.go"}},
		{"rm and touch", "rm -f internal/app/gone.go && touch internal/app/new.go", []string{"internal/app/new.go", "internal/app/gone.go"}},
		{"sed in place", "sed -i.bak 's/a/b/' internal/app/a.go && rm -f internal/app/a.go.bak", []string{"internal/app/a.go"}},
		{"module files", "python3 - <<'EOF'\np='go.mod'\nopen(p,'w').write('module x')\nEOF", []string{"go.mod"}},
		{"python reassigns p across files", "python3 - <<'PY'\nfrom pathlib import Path\np=Path('internal/app/a.go')\ns=p.read_text()\nPath(p).write_text(s)\np=Path('internal/app/b.go')\ns=p.read_text()\np.write_text(s)\nPY", []string{"internal/app/a.go", "internal/app/b.go"}},
		{"python io.open write", "python3 - <<'PY'\nimport io\np='internal/app/a.html'\ns=io.open(p,encoding='utf-8').read()\nio.open(p,'w',encoding='utf-8').write(s)\nPY", []string{"internal/app/a.html"}},
		{"python read only open and image open", "python3 - <<'PY'\nfrom PIL import Image\nim=Image.open('/tmp/dock.png').convert('RGB')\ns=open('internal/app/a.go', encoding='utf-8').read()\nprint(im.size, len(s))\nPY", nil},
		{"python loop path writes", "python3 - <<'PY'\nfrom pathlib import Path\nfor name in ['ios/A.swift','ios/B.swift']:\n    p=Path(name); s=p.read_text()\n    p.write_text(s)\nPY", []string{"ios/A.swift", "ios/B.swift"}},
		{"python string literal fixture is not a write", "python3 - <<'PY'\ns = '''\np='internal/app/fake.go'\nopen(p,'w').write('x')\n'''\nopen('internal/app/real.go','w').write(s)\nPY", []string{"internal/app/real.go"}},
		{"git checkout paths", "git checkout -- internal/app/a.go internal/app/b.go", []string{"internal/app/a.go", "internal/app/b.go"}},
		{"bsd sed empty backup suffix", "sed -i '' 's/old/new/' internal/app/a.go", []string{"internal/app/a.go"}},
		{"rm directory", "rm -rf internal/app/tmpout", []string{"internal/app/tmpout/"}},
		{"tee append", "echo hi | tee -a internal/app/log.txt", []string{"internal/app/log.txt"}},
		{"python with open handle", "python3 - <<'PY'\nwith open('internal/app/a.go', 'w') as f:\n    f.write('x')\nPY", []string{"internal/app/a.go"}},
		{"python write handle outside workspace", "python3 - <<'PY'\nwith open('/tmp/x', 'w') as f:\n    f.write('x')\nPY", nil},
		{"python Path.open write", "python3 - <<'PY'\nfrom pathlib import Path\np=Path('internal/app/a.go')\np.open('w').write('x')\nPY", []string{"internal/app/a.go"}},
		{"outside cd redirect is not a claim", "cd /Users/other && printf x >> internal/app/a.go && echo y > b.txt", nil},
		{"cd inside repo resolves relative targets", "cd internal/app && printf x >> a.go && python3 - <<'PY'\np='b.go'\nopen(p,'w').write('x')\nPY", []string{"internal/app/a.go", "internal/app/b.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope := workspaceShellWriteScope(tc.command, "/repo")
			seen := map[string]bool{}
			var uniq []string
			for _, g := range scope.targets {
				if !seen[g] {
					seen[g] = true
					uniq = append(uniq, g)
				}
			}
			if len(uniq) != len(tc.want) {
				t.Fatalf("tokens = %v, want %v", uniq, tc.want)
			}
			for _, w := range tc.want {
				if !seen[w] {
					t.Fatalf("tokens = %v, missing %q", uniq, w)
				}
			}
		})
	}
}

func TestWorkspaceWriteScopeUnknown(t *testing.T) {
	cases := []struct {
		name        string
		command     string
		wantUnknown bool
	}{
		{"read only python is known", "python3 - <<'PY'\nfrom PIL import Image\nim=Image.open('/tmp/a.png')\ns=open('internal/app/a.go', encoding='utf-8').read()\nprint(im.size, len(s))\nPY", false},
		{"read only commands are known", "sed -n 1,20p internal/app/a.go && rg foo internal/app", false},
		{"git apply is unknown", "git apply --cached /tmp/payload.patch", true},
		{"git checkout branch is unknown", "git checkout main", true},
		{"dynamic python write is unknown", "python3 -c \"open(target, 'w').write('x')\"", true},
		{"git checkout paths is known", "git checkout -- internal/app/a.go", false},
		{"staged restore does not touch worktree", "git restore --staged internal/app/a.go", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope := workspaceShellWriteScope(tc.command, "/repo")
			if scope.unknown != tc.wantUnknown {
				t.Fatalf("unknown = %v, want %v (targets=%v)", scope.unknown, tc.wantUnknown, scope.targets)
			}
		})
	}
}

func TestWorkspaceMonitorLinePatch(t *testing.T) {
	patch, added, deleted := workspaceLinePatch("a.go", "one\ntwo\n", "one\nthree\nadded\n")
	if added != 2 || deleted != 1 || !strings.Contains(patch, "@@ -1,2 +1,3 @@") ||
		!strings.Contains(patch, "-two") || !strings.Contains(patch, "+three") || !strings.Contains(patch, "+added") {
		t.Fatalf("patch = %s (+%d -%d)", patch, added, deleted)
	}
}

func TestWorkspaceShellAndDotfileFixes(t *testing.T) {

	codexCmd := "/bin/zsh -lc \"cat >> internal/mobilehost/bot_tools_test.go <<'EOF'\nfunc TestX() {}\nEOF\ngo test ./internal/mobilehost\""
	sc := workspaceShellWriteScope(codexCmd, "/repo")
	if len(sc.targets) != 1 || sc.targets[0] != "internal/mobilehost/bot_tools_test.go" {
		t.Fatalf("codex zsh -lc targets = %v unk=%v", sc.targets, sc.unknown)
	}

	tmpNode := "PATH=/opt/homebrew/bin:$PATH node <<'EOF'\nconst fs=require('fs');\nfor (const id of ['a']) {\n  fs.writeFileSync('/tmp/'+id+'.html', 'x');\n}\nEOF\n"
	sc = workspaceShellWriteScope(tmpNode, "/repo")
	if len(sc.targets) != 0 || sc.unknown {
		t.Fatalf("tmp node scope = %+v, want empty known", sc)
	}

	sc = workspaceShellWriteScope("git apply --cached --check /tmp/slice.patch", "/repo")
	if len(sc.targets) != 0 || sc.unknown {
		t.Fatalf("git apply --check scope = %+v, want empty known", sc)
	}

	sc = workspaceShellWriteScope("sed -i .bak 's/a/b/' internal/app/a.go", "/repo")
	if len(sc.targets) != 1 || sc.targets[0] != "internal/app/a.go" {
		t.Fatalf("sed -i .bak targets = %v", sc.targets)
	}

	sc = workspaceShellWriteScope("gofmt -w cmd/ internal/", "/repo")
	if len(sc.targets) != 2 || sc.targets[0] != "cmd/" || sc.targets[1] != "internal/" {
		t.Fatalf("gofmt dirs targets = %v", sc.targets)
	}

	for _, allowed := range []string{".gitignore", ".github/workflows/ci.yml", ".env", "builder/gen.go"} {
		if _, ok := workspaceMonitorRel("/repo", "/repo/"+allowed); !ok {
			t.Fatalf("expected %q to be monitored", allowed)
		}
	}
	for _, skipped := range []string{".git/config", ".ryugi/state.json", ".DS_Store", "node_modules/a.js"} {
		if _, ok := workspaceMonitorRel("/repo", "/repo/"+skipped); ok {
			t.Fatalf("expected %q to be skipped", skipped)
		}
	}

	rt := NewChatRuntime(SessionConfig{Cwd: "/repo"})
	now := time.Now()
	prev := &workspaceToolClaim{root: "/repo", chatID: "c1", itemID: "t1", open: false, start: now.Add(-time.Second), end: now.Add(-100 * time.Millisecond)}
	cur := &workspaceToolClaim{root: "/repo", chatID: "c1", itemID: "t2", open: true, fallback: true, start: now}
	otherChat := &workspaceToolClaim{root: "/repo", chatID: "c2", itemID: "t3", open: false, start: now.Add(-time.Second), end: now.Add(-100 * time.Millisecond)}
	rt.workspaceClaims = []*workspaceToolClaim{prev, cur}
	if rt.otherClaimsActive(cur, "/repo", now) {
		t.Fatal("same-chat closed claim blocked inferred fallback")
	}
	rt.workspaceClaims = append(rt.workspaceClaims, otherChat)
	if !rt.otherClaimsActive(cur, "/repo", now) {
		t.Fatal("other-chat recent claim should block inferred fallback")
	}

	fc := json.RawMessage(`{"type":"fileChange","changes":[{"path":"/repo/a.go","kind":{"type":"update"},"diff":"@@ -1 +1 @@\n-a\n+b\n"}]}`)
	claim := workspaceClaimForTool("Edit", fc, "/repo")
	if claim == nil || !claim.exact[workspaceCanonicalPath("/repo/a.go")] {
		t.Fatalf("codex fileChange claim = %+v", claim)
	}
}

func TestWorkspacePythonMultilineLists(t *testing.T) {
	forListCmd := "python3 - <<'PY'\nfrom pathlib import Path\nfor file in [\n    'a.proto', # keep comment\n    'b.proto',\n]:\n    p = Path(file)\n    p.write_text(p.read_text().replace('x', 'y'))\nPY"
	sc := workspaceShellWriteScope(forListCmd, "/repo")
	if len(sc.targets) != 2 || sc.targets[0] != "a.proto" || sc.targets[1] != "b.proto" || sc.unknown {
		t.Fatalf("multiline for-list targets = %v unk=%v", sc.targets, sc.unknown)
	}

	assignListCmd := "python3 - <<'PY'\nfrom pathlib import Path\npaths = [\n    'a.go',\n    'b.go',\n]\nfor p in paths:\n    Path(p).write_text('ok')\nPY"
	sc = workspaceShellWriteScope(assignListCmd, "/repo")
	if len(sc.targets) != 2 || sc.targets[0] != "a.go" || sc.targets[1] != "b.go" || sc.unknown {
		t.Fatalf("multiline list assign targets = %v unk=%v", sc.targets, sc.unknown)
	}
}

func TestWorkspaceMonitorRejectsHomeAndDataDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home dir")
	}
	root := t.TempDir()
	docsDir := filepath.Join(root, "docs")
	docs, err := localstore.OpenService(docsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()

	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Docs: docs})
	defer rt.Stop()

	if m := rt.ensureWorkspaceMonitor(home); m != nil {
		t.Fatalf("expected monitor to reject home dir %q", home)
	}
	if m := rt.ensureWorkspaceMonitor(root); m != nil {
		t.Fatalf("expected monitor to reject ancestor of docs dir %q", root)
	}
	if m := rt.ensureWorkspaceMonitor(docsDir); m != nil {
		t.Fatalf("expected monitor to reject docs dir %q", docsDir)
	}
	if m := rt.ensureWorkspaceMonitor(filepath.Join(docsDir, "sub")); m != nil {
		t.Fatalf("expected monitor to reject subdir of docs dir")
	}
}

func TestWorkspaceMonitorFlushCapsKnownAndSkipsIdleSnapshots(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.go")
	if err := os.WriteFile(file, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 8)
	rt := NewChatRuntime(SessionConfig{WatchPaths: gitwatch.WatchPaths, Cwd: dir, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()

	m := rt.ensureWorkspaceMonitor(dir)
	if m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	if err := os.WriteFile(file, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.pending["a.go"] = true
	m.mu.Unlock()
	m.flush()

	select {
	case <-posted:
		t.Fatal("expected no posted callback with zero active claims")
	default:
	}

	if rt.snapshotStoreValue != nil {
		rt.snapshotStoreValue.mu.Lock()
		memLen := len(rt.snapshotStoreValue.mem)
		rt.snapshotStoreValue.mu.Unlock()
		if memLen != 0 {
			t.Fatalf("expected 0 in-memory snapshots when idle, got %d", memLen)
		}
	}

	// Verify setKnownLocked enforces workspaceMonitorMaxBytes.
	m.mu.Lock()
	m.known = make(map[string]workspaceFileVersion)
	m.knownBytes = 0
	m.complete = true
	big := workspaceFileVersion{ok: true, exists: true, data: make([]byte, workspaceMonitorMaxBytes/2+1)}
	if !m.setKnownLocked("f1", big) {
		m.mu.Unlock()
		t.Fatal("expected first half-cap file to fit")
	}
	if m.setKnownLocked("f2", big) {
		m.mu.Unlock()
		t.Fatal("expected second half-cap file to be rejected by byte cap")
	}
	if m.complete || m.knownBytes > workspaceMonitorMaxBytes {
		complete, kb := m.complete, m.knownBytes
		m.mu.Unlock()
		t.Fatalf("expected complete=false and knownBytes <= %d, got complete=%v knownBytes=%d", workspaceMonitorMaxBytes, complete, kb)
	}
	m.mu.Unlock()
}

func newTransientTruncateFixture(t *testing.T) (*ChatRuntime, *localstore.Service, *runtimeSession, *workspaceMonitor, string, chan func()) {
	t.Helper()
	docs, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docs.Close() })
	dir := t.TempDir()
	file := filepath.Join(dir, "a.go")
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: dir, Docs: docs, Post: func(fn func()) { posted <- fn }})
	t.Cleanup(rt.Stop)
	c := &runtimeSession{
		meta:  core.Chat{ID: "c1"},
		items: []core.ChatItem{{ID: "tool:t1", DocID: "d1", Kind: core.ChatTool, ToolName: "Bash"}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"c1": c}
	root := workspaceCanonicalPath(dir)
	rt.workspaceClaims = []*workspaceToolClaim{{
		root: root, chatID: "c1", itemID: "d1", kind: "exact",
		start: time.Now(), open: true,
		exact: map[string]bool{workspaceCanonicalPath(file): true},
	}}
	m := &workspaceMonitor{
		rt:            rt,
		root:          root,
		known:         map[string]workspaceFileVersion{"a.go": {ok: true, exists: true, data: []byte("old\n")}},
		knownBytes:    len("old\n"),
		seeded:        true,
		complete:      true,
		pending:       map[string]bool{"a.go": true},
		deferredEmpty: map[string]bool{},
	}
	t.Cleanup(m.close)
	return rt, docs, c, m, file, posted
}

func stopMonitorTimer(m *workspaceMonitor) {
	m.mu.Lock()
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.mu.Unlock()
}

func TestWorkspaceMonitorDefersTransientEmptyTruncate(t *testing.T) {
	_, docs, c, m, file, posted := newTransientTruncateFixture(t)
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.flush()
	stopMonitorTimer(m)

	if len(posted) != 0 {
		t.Fatalf("transient empty truncate emitted %d callbacks, want 0", len(posted))
	}
	m.mu.Lock()
	pending := m.pending["a.go"]
	known := string(m.known["a.go"].data)
	m.mu.Unlock()
	if !pending || known != "old\n" {
		t.Fatalf("after transient truncate: pending=%v known=%q, want true and %q", pending, known, "old\n")
	}

	if err := os.WriteFile(file, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.flush()
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) == 1 }) {
		t.Fatal("settled write after transient truncate was not recorded")
	}
	got := c.items[0].Files[0]
	if before, err := docs.Blob(got.BeforeSnapshot); err != nil || string(before) != "old\n" {
		t.Fatalf("before blob = %q err=%v, want old", before, err)
	}
	if after, err := docs.Blob(got.AfterSnapshot); err != nil || string(after) != "new\n" {
		t.Fatalf("after blob = %q err=%v, want new", after, err)
	}
}

func TestWorkspaceMonitorRecordsGenuineTruncationAfterSettle(t *testing.T) {
	_, docs, c, m, file, posted := newTransientTruncateFixture(t)
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.flush()
	stopMonitorTimer(m)

	if len(posted) != 0 {
		t.Fatalf("first empty read emitted %d callbacks, want 0", len(posted))
	}
	m.flush()
	if !waitPosted(t, posted, 5*time.Second, func() bool { return len(c.items[0].Files) == 1 }) {
		t.Fatal("genuine truncation was not recorded after settle")
	}
	got := c.items[0].Files[0]
	if before, err := docs.Blob(got.BeforeSnapshot); err != nil || string(before) != "old\n" {
		t.Fatalf("before blob = %q err=%v, want old", before, err)
	}
	if after, err := docs.Blob(got.AfterSnapshot); err != nil || string(after) != "" {
		t.Fatalf("after blob = %q err=%v, want empty", after, err)
	}
}
