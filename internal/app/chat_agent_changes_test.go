package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAgentChangeEditsFromToolInputs(t *testing.T) {
	claude := ChatItem{Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
		ToolInput: json.RawMessage(`{"file_path":"a.go","old_string":"x\n","new_string":"y\n","replace_all":true}`)}
	refs := chatToolFiles(claude.ToolName, claude.ToolInput)
	if len(refs) != 1 || len(refs[0].Ops) != 1 || refs[0].Ops[0].Kind != "replace" ||
		refs[0].Ops[0].OldText != "x\n" || refs[0].Ops[0].NewText != "y\n" || !refs[0].Ops[0].ReplaceAll {
		t.Fatalf("claude edit ops = %+v", refs)
	}
	pi := json.RawMessage(`{"path":"b.go","edits":[{"oldText":"1\n","newText":"2\n"},{"oldText":"3\n","newText":"4\n"}]}`)
	refs = chatToolFiles("edit", pi)
	if len(refs) != 1 || len(refs[0].Ops) != 2 || refs[0].Ops[1].NewText != "4\n" {
		t.Fatalf("pi edit ops = %+v", refs)
	}
	agy := json.RawMessage(`{"Path":"c.go","OldText":"a","NewText":"b"}`)
	refs = chatToolFiles("edit_file", agy)
	if len(refs) != 1 || refs[0].Path != "c.go" || len(refs[0].Ops) != 1 || refs[0].Ops[0].NewText != "b" {
		t.Fatalf("agy edit ops = %+v", refs)
	}
	w := json.RawMessage(`{"file_path":"d.go","content":"package d\n"}`)
	refs = chatToolFiles("write_file", w)
	if len(refs) != 1 || refs[0].Path != "d.go" || len(refs[0].Ops) != 1 || refs[0].Ops[0].Kind != "write" {
		t.Fatalf("write ops = %+v", refs)
	}
	if got := chatToolFiles("Read", json.RawMessage(`{"file_path":"a.go"}`)); len(got) != 1 || len(got[0].Ops) != 0 {
		t.Fatalf("read must carry no ops = %+v", got)
	}
	if got := chatToolFiles("Bash", json.RawMessage(`{"command":"sed -i s/x/y/ a.go"}`)); len(got) != 0 {
		t.Fatalf("bash must invent no files = %+v", got)
	}
}

func TestAgentChangeBeforeAfter(t *testing.T) {
	home := "package p\n\nfunc a() {\n\told()\n}\n"
	edited := "package p\n\nfunc a() {\n\tnew()\n\tmore()\n}\n"
	ops := []chatFileEdit{{Kind: "replace", OldText: "\told()\n", NewText: "\tnew()\n\tmore()\n"}}
	before, ok := agentChangeBeforeAfter(edited, ops)
	if !ok || before != home {
		t.Fatalf("replace inverse = %q ok=%v", before, ok)
	}

	ops = append(ops, chatFileEdit{Kind: "replace", OldText: "func a()", NewText: "func b()"})
	edited2 := strings.Replace(edited, "func a()", "func b()", 1)
	before, ok = agentChangeBeforeAfter(edited2, ops)
	if !ok || before != home {
		t.Fatalf("two-edit inverse = %q ok=%v", before, ok)
	}

	if before, ok = agentChangeBeforeAfter("package d\n", []chatFileEdit{{Kind: "write", NewText: "package d\n"}}); !ok || before != "" {
		t.Fatalf("create inverse = %q ok=%v", before, ok)
	}

	if _, ok = agentChangeBeforeAfter("x\n", []chatFileEdit{{Kind: "replace", OldText: "x\n", NewText: "y\n"}, {Kind: "write", NewText: "x\n"}}); ok {
		t.Fatal("write over existing file claimed an inverse")
	}

	if _, ok = agentChangeBeforeAfter("a\nc\n", []chatFileEdit{{Kind: "replace", OldText: "b\n", NewText: ""}}); ok {
		t.Fatal("pure deletion claimed an inverse")
	}

	patch := "*** Update File: a.go\n@@\n-\told()\n+\tnew()\n*** End Patch\n"
	patchOps := []chatFileEdit{{Kind: "patch", Patch: patch}}
	patched := strings.Replace(home, "\told()\n", "\tnew()\n", 1)
	before, ok = agentChangeBeforeAfter(patched, patchOps)
	if !ok || before != home {
		t.Fatalf("patch inverse = %q ok=%v", before, ok)
	}
	if a2, d2 := agentOpsCounts(ops); a2 != 3 || d2 != 2 {
		t.Fatalf("counts = +%d −%d, want +3 −2", a2, d2)
	}
}

func agentChangesFixture(t *testing.T) (*App, *ui.Tester, *chatState, string, chan func()) {
	t.Helper()
	settingsFile(t)
	root := t.TempDir()
	mainPath := filepath.Join(root, "main.go")
	original := "package p\n\nfunc a() {\n\tone()\n}\n"
	if err := os.WriteFile(mainPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true
	chat := newChatState("work", "p1")
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "改一下"},
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"main.go","old_string":"\tone()\n","new_string":"\ttwo()\n"}`)},
		{ID: "t2", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"main.go","old_string":"func a()","new_string":"func b()"}`)},
		{ID: "t3", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: false,
			ToolInput: json.RawMessage(`{"file_path":"main.go","old_string":"two()","new_string":"three()"}`)},
		{ID: "t4", Kind: ChatTool, ToolName: "Bash", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"command":"sed -i s/two/three/ main.go"}`)},
	}
	chat.touchItems()
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	a.files.rpc = filesTempRPC{root: root}
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	return a, tt, chat, original, posted
}

func TestAgentChangesPanelAggregation(t *testing.T) {
	a, _, _, _, _ := agentChangesFixture(t)
	files := a.agentChangeFiles()
	if len(files) != 1 {
		t.Fatalf("files = %+v, want the one touched file", files)
	}
	f := files[0]
	if f.Path != "main.go" || len(f.Ops) != 2 {
		t.Fatalf("file = %+v ops = %+v, want main.go with its two successful edits", f, f.Ops)
	}
	sum := a.agentChangeSummary()
	if sum.files != 1 || sum.added != 2 || sum.deleted != 2 {
		t.Fatalf("summary = %+v, want 1 file +2 −2", sum)
	}
}

func TestAgentChangeSummaryTracksSnapshotChanges(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: t.TempDir()}}
	a.projectsLoaded = true
	chat := newChatState("work", "p1")
	chat.items = []ChatItem{{
		ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDone: true, ToolOK: true,
		Files: []chatFileRef{{
			Path: "main.go", Tool: true, Counted: true, Patch: "--- a/main.go\n+++ b/main.go\n",
			BeforeSnapshot: "b1", AfterSnapshot: "a1",
			BeforeText: "one\n", AfterText: "two\nthree\n",
		}},
	}}
	a.chats = []*chatState{chat}
	a.loadActiveMirror(chat)

	sum := a.agentChangeSummary()
	if sum.files != 1 || sum.added != 2 || sum.deleted != 1 {
		t.Fatalf("summary = %+v, want 1 file +2 −1", sum)
	}
	if again := a.agentChangeSummary(); again != sum {
		t.Fatalf("repeat summary = %+v, want %+v", again, sum)
	}

	chat.items[0].Files[0] = chatFileRef{
		Path: "main.go", Tool: true, Counted: true, Patch: "--- a/main.go\n+++ b/main.go\n",
		BeforeSnapshot: "b2", AfterSnapshot: "a2",
		BeforeText: "one\ntwo\nthree\n", AfterText: "one\ntwo\nthree\nfour\n",
	}
	sum = a.agentChangeSummary()
	if sum.files != 1 || sum.added != 1 || sum.deleted != 0 {
		t.Fatalf("summary after snapshot change = %+v, want 1 file +1 −0", sum)
	}
}

func TestAgentChangesPanelOpenAndExpand(t *testing.T) {
	a, tt, _, original, posted := agentChangesFixture(t)
	edited := strings.Replace(strings.Replace(original, "\tone()\n", "\ttwo()\n", 1), "func a()", "func b()", 1)
	if err := os.WriteFile(filepath.Join(a.projects[0].Path, "main.go"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openAgentChanges()
	if !a.git.open || a.inspector.tab != inspectorAgentChanges || !a.agentChangesOpen() || !a.chatToolsVisible() {
		t.Fatalf("open state: git.open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	tt.Frame()
	if _, ok := tt.Find("agent changes panel"); !ok {
		t.Fatalf("panel missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("agent changes toggle"); !ok {
		t.Fatalf("toggle missing: %q", tt.Texts())
	}

	st := &a.agentChanges
	st.ensure()
	st.expanded[a.agentChangeFiles()[0].key()] = true
	a.loadAgentChangeFiles()
	tt.Frame()

	for i := 0; i < 80; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(25 * time.Millisecond):
		}
		tt.Frame()
		if c := st.files[a.agentChangeFiles()[0].key()]; c.loaded {
			break
		}
	}
	tt.Frame()
	if _, ok := tt.Find("agent change diff main.go"); !ok {
		t.Fatalf("diff missing: %q", tt.Texts())
	}

	a.toggleAgentChanges()
	if a.git.open || a.agentChangesOpen() {
		t.Fatalf("close left card open: git.open=%v", a.git.open)
	}
	a.openChatTools(inspectorGit)
	if !a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("git tab disturbed: tab=%v", a.inspector.tab)
	}
}

func TestAgentChangesShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the agent changes screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "agent-changes")
	a, tt, _, original, posted := agentChangesFixture(t)
	edited := strings.Replace(strings.Replace(original, "\tone()\n", "\ttwo()\n", 1), "func a()", "func b()", 1)
	if err := os.WriteFile(filepath.Join(a.projects[0].Path, "main.go"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openAgentChanges()
	tt.SetScale(shotScale)
	tt.Frame()
	st := &a.agentChanges
	st.ensure()
	st.expanded[a.agentChangeFiles()[0].key()] = true
	a.loadAgentChangeFiles()
	for i := 0; i < 80; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(25 * time.Millisecond):
		}
		tt.Frame()
		if c := st.files[a.agentChangeFiles()[0].key()]; c.loaded {
			break
		}
	}
	tt.Frame()
	saveShot(t, filepath.Join(dir, "agent-changes.png"), tt)
}

func TestAssistantChangeListFromToolInput(t *testing.T) {
	a, tt, origin, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:edit", ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"one\n","new_string":"two\nthree\n"}`)},
		{ID: "tool:write", ToolName: "Write", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/new.go","content":"package n\n"}`)},
		{ID: "tool:failed", ToolName: "Edit", ToolDone: true, ToolOK: false,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"two\n","new_string":"four\n"}`)},
	})
	item := a.active().items[len(a.active().items)-1]
	refs := a.assistantChangeFiles(item, origin)
	if len(refs) != 2 {
		t.Fatalf("refs = %+v, want the turn's two changed files", refs)
	}
	if refs[0].Path != "internal/app/view.go" || !refs[0].Counted || refs[0].Added != 2 || refs[0].Deleted != 1 {
		t.Fatalf("edit row = %+v, want view.go +2 −1 from its ops", refs[0])
	}
	if refs[1].Path != "new.go" || refs[1].Added != 1 || refs[1].Deleted != 0 {
		t.Fatalf("write row = %+v, want new.go +1 from its content", refs[1])
	}
	if _, ok := tt.Find("chat file internal/app/view.go"); !ok {
		t.Fatalf("reply rows missing: %q", tt.Texts())
	}
	if !tt.HasText("+2") || !tt.HasText("−1") {
		t.Fatalf("row counts missing: %q", tt.Texts())
	}
}

func TestAssistantChangeRowOpensAgentPanel(t *testing.T) {
	a, tt, origin, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:edit", ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"one\n","new_string":"two\n"}`)},
	})
	if err := tt.Click("chat file internal/app/view.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.agentChangesOpen() {
		t.Fatalf("row click did not open the journal: tab=%v open=%v", a.inspector.tab, a.git.open)
	}
	key := agentChangeKeyFor(origin, "internal/app/view.go")
	a.agentChanges.ensure()
	if !a.agentChanges.expanded[key] {
		t.Fatalf("clicked file not expanded: %v", a.agentChanges.expanded)
	}
	if _, ok := tt.Find("agent changes panel"); !ok {
		t.Fatalf("journal panel missing: %q", tt.Texts())
	}
}

func TestAssistantChangeShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the assistant change screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "agent-changes")
	a, tt, _, posted := chatChangeFixture(t, []ChatItem{
		{ID: "tool:edit", ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"one\n","new_string":"two\nthree\n"}`)},
		{ID: "tool:write", ToolName: "Write", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/new.go","content":"package n\n"}`)},
	})
	tt.SetScale(shotScale)
	tt.Frame()
	saveShot(t, filepath.Join(dir, "reply-changes.png"), tt)
	if err := tt.Click("chat file internal/app/view.go"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(25 * time.Millisecond):
		}
		tt.Frame()
	}
	saveShot(t, filepath.Join(dir, "reply-changes-open.png"), tt)
	_ = a
}

func TestAgentChangeShellPatchFallback(t *testing.T) {
	a, _, chat, original, _ := agentChangesFixture(t)
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "改一下"},
		{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"command":"python3 - <<'EOF'\nopen('main.go','w').write('two')\nEOF"}`),
			Files: []chatFileRef{{
				Path: "main.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch: "--- a/main.go\n+++ b/main.go\n@@ -3,1 +3,1 @@\n-\tone()\n+\ttwo()\n",
			}}},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	files := a.agentChangeFiles()
	if len(files) != 1 || len(files[0].Ops) != 1 || files[0].Ops[0].Kind != "patch" {
		t.Fatalf("shell journal files = %+v", files)
	}
	current := strings.Replace(original, "\tone()\n", "\ttwo()\n", 1)
	before, ok := agentChangeBeforeAfter(current, files[0].Ops)
	if !ok || before != original {
		t.Fatalf("shell patch inverse = %q ok=%v", before, ok)
	}
	if added, deleted := agentOpsCounts(files[0].Ops); added != 1 || deleted != 1 {
		t.Fatalf("shell patch counts = +%d -%d", added, deleted)
	}
}

func TestAgentChangeObservedPatchOutranksMissingToolDone(t *testing.T) {
	a, _, chat, original, _ := agentChangesFixture(t)
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "改一下"},
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: false, ToolOK: false,
			ToolInput: json.RawMessage(`{"path":"main.go","oldText":"different","newText":"other"}`),
			Files: []chatFileRef{{
				Path: "main.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch: "--- a/main.go\n+++ b/main.go\n@@ -3,1 +3,1 @@\n-\tone()\n+\ttwo()\n",
			}}},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	files := a.agentChangeFiles()
	if len(files) != 1 || len(files[0].Ops) != 1 || files[0].Ops[0].Kind != "patch" {
		t.Fatalf("observed journal files = %+v", files)
	}
	current := strings.Replace(original, "\tone()\n", "\ttwo()\n", 1)
	before, ok := agentChangeBeforeAfter(current, files[0].Ops)
	if !ok || before != original {
		t.Fatalf("observed patch inverse = %q ok=%v", before, ok)
	}
}

func TestAgentChangeSnapshotRendersStoredHistory(t *testing.T) {
	a, _, chat, _, _ := agentChangesFixture(t)
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "改一下"},
		{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "main.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch:          "@@ -1,1 +1,1 @@\n-old\n+new\n",
				BeforeSnapshot: "before-id", AfterSnapshot: "after-id",
				BeforeText: "old snapshot\n", AfterText: "new snapshot\n",
				Confidence: "scoped",
			}}},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	files := a.agentChangeFiles()
	if len(files) != 1 || !files[0].HasSnapshot || files[0].AfterText != "new snapshot\n" || files[0].Confidence != "scoped" {
		t.Fatalf("snapshot journal files = %+v", files)
	}
	a.loadAgentChangeFile(files[0])
	content := a.agentChanges.files[files[0].key()]
	if !content.loaded || !content.snapshot || content.before != "old snapshot\n" || content.text != "new snapshot\n" {
		t.Fatalf("snapshot content = %+v", content)
	}
}

func TestAgentChangeMissingCompletionStillShowsEdit(t *testing.T) {
	a, _, chat, _, _ := agentChangesFixture(t)
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "改一下"},
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: false, ToolOK: false,
			ToolInput: json.RawMessage(`{"path":"main.go","edits":[{"oldText":"\tone()\n","newText":"\ttwo()\n"}]}`)},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	files := a.agentChangeFiles()
	if len(files) != 1 || files[0].Path != "main.go" || len(files[0].Ops) != 1 {
		t.Fatalf("old chat edit should remain visible: %+v", files)
	}
}

func TestAgentChangeCrossEngineAndPatchEdgeCases(t *testing.T) {

	codex := json.RawMessage(`{"type":"fileChange","changes":[
		{"path":"new.md","kind":{"type":"add"},"diff":"# Hi\nline2\n"},
		{"path":"mod.go","kind":{"type":"update"},"diff":"@@ -1,2 +1,2 @@\n-old\n+new\n ctx\n"},
		{"path":"del.go","kind":"delete","diff":"@@ -1,1 +0,0 @@\n-bye\n"}
	]}`)
	refs := chatToolFiles("Edit", codex)
	if len(refs) != 3 || refs[0].Path != "new.md" || refs[0].Added != 2 || refs[1].Added != 1 || refs[1].Deleted != 1 || !refs[2].Ops[0].DeleteFile {
		t.Fatalf("codex refs = %+v", refs)
	}

	multi := json.RawMessage(`{"file_path":"a.go","edits":[{"old_string":"a\n","new_string":"b\n"},{"old_string":"c\n","new_string":"d\n","replace_all":true}]}`)
	refs = chatToolFiles("MultiEdit", multi)
	if len(refs) != 1 || len(refs[0].Ops) != 2 || refs[0].Ops[0].OldText != "a\n" || !refs[0].Ops[1].ReplaceAll {
		t.Fatalf("claude MultiEdit = %+v", refs)
	}

	agySingle := json.RawMessage(`{"Path":"x.go","Target":"old","Replacement":"new"}`)
	if r := chatToolFiles("edit_file", agySingle); len(r) != 1 || len(r[0].Ops) != 1 || r[0].Ops[0].NewText != "new" {
		t.Fatalf("agy single = %+v", r)
	}
	agyMulti := json.RawMessage(`{"Path":"x.go","Edits":[{"Target":"a","Replacement":"b"}]}`)
	if r := chatToolFiles("edit_file", agyMulti); len(r) != 1 || len(r[0].Ops) != 1 || r[0].Ops[0].OldText != "a" {
		t.Fatalf("agy multi = %+v", r)
	}

	patch := "*** Begin Patch\n*** Add File: add.go\n+package p\n+var x = 1\n*** Update File: upd.go\n@@ func foo()\n-old\n+new\n*** Delete File: rm.go\n*** End Patch\n"
	pIn, _ := json.Marshal(map[string]string{"patch": patch})
	pRefs := chatToolFiles("apply_patch", pIn)
	if len(pRefs) != 3 {
		t.Fatalf("apply_patch refs = %+v", pRefs)
	}
	if a, d := agentOpsCounts(pRefs[0].Ops); a != 2 || d != 0 {
		t.Fatalf("Add File counts = +%d -%d", a, d)
	}
	if a, d := agentOpsCounts(pRefs[1].Ops); a != 1 || d != 1 {
		t.Fatalf("Update File context-hunk counts = +%d -%d", a, d)
	}
	if len(pRefs[2].Ops) != 1 || !pRefs[2].Ops[0].DeleteFile {
		t.Fatalf("Delete File op = %+v", pRefs[2])
	}

	if _, ok := agentChangeBeforeAfter("return err\nfoo()\nreturn err\n", []chatFileEdit{{Kind: "replace", OldText: "return nil", NewText: "return err"}}); ok {
		t.Fatal("ambiguous replace claimed an exact inverse")
	}

	delPatch := "@@\n-deleted()\n"
	if _, ok := agentChangeBeforeAfter("keep()\n", []chatFileEdit{{Kind: "patch", Patch: delPatch}}); ok {
		t.Fatal("pure deletion patch hunk claimed an exact inverse")
	}

	if _, ok := agentChangeBeforeAfter("package p\n", []chatFileEdit{{Kind: "write", NewText: "package p\n", Overwrite: true}}); ok {
		t.Fatal("overwrite write claimed creation inverse")
	}
}

func TestAgentChangeCacheInvalidatesOnSecondEdit(t *testing.T) {
	a, _, chat, _, posted := agentChangesFixture(t)
	mainPath := filepath.Join(a.projects[0].Path, "main.go")
	v1 := "package p\n\nfunc a() {\n\ttwo()\n}\n"
	if err := os.WriteFile(mainPath, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "edit"},
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"main.go","old_string":"\tone()\n","new_string":"\ttwo()\n"}`)},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	f1 := a.agentChangeFiles()[0]
	a.loadAgentChangeFile(f1)
	for i := 0; i < 40; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(15 * time.Millisecond):
		}
		if c := a.agentChanges.files[f1.key()]; c.loaded {
			break
		}
	}
	if got := a.agentChanges.files[f1.key()]; !got.loaded || got.text != v1 {
		t.Fatalf("first load = %+v", got)
	}

	v2 := "package p\n\nfunc a() {\n\tthree()\n}\n"
	if err := os.WriteFile(mainPath, []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	chat.items = append(chat.items, ChatItem{
		ID: "t2", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
		ToolInput: json.RawMessage(`{"file_path":"main.go","old_string":"\ttwo()\n","new_string":"\tthree()\n"}`),
	})
	chat.touchItems()
	a.loadActiveMirror(chat)
	f2 := a.agentChangeFiles()[0]
	a.loadAgentChangeFile(f2)
	for i := 0; i < 40; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(15 * time.Millisecond):
		}
		if c := a.agentChanges.files[f2.key()]; c.loaded && c.text == v2 {
			break
		}
	}
	if got := a.agentChanges.files[f2.key()]; !got.loaded || got.text != v2 {
		t.Fatalf("cache did not reload after second edit: %+v", got)
	}
}

func TestTurnChangeRefsPrefersObservedAndNetSnapshotCounts(t *testing.T) {
	a, _, origin, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:1", ToolName: "Write", ToolDone: false, ToolOK: false,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/a.go","content":"a\nb\nc\n"}`),
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 3, Deleted: 0,
				Patch:          "@@ -1,2 +1,3 @@\n a\n b\n+c\n",
				BeforeSnapshot: "b1", AfterSnapshot: "a1",
				BeforeText: "a\nb\n", AfterText: "a\nb\nc\n",
			}}},
		{ID: "tool:2", ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/a.go","old_string":"c\n","new_string":""}`),
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 0, Deleted: 1,
				Patch:          "@@ -1,3 +1,2 @@\n a\n b\n-c\n",
				BeforeSnapshot: "a1", AfterSnapshot: "a2",
				BeforeText: "a\nb\nc\n", AfterText: "a\nb\n",
			}}},
	})
	reply := a.active().items[len(a.active().items)-1]
	refs := a.assistantChangeFiles(reply, origin)
	if len(refs) != 1 || refs[0].Path != "a.go" || !refs[0].Counted || refs[0].Added != 0 || refs[0].Deleted != 0 {
		t.Fatalf("expected net 0/0 from snapshots, got %+v", refs)
	}

	chat := a.active()
	chat.items = []ChatItem{
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 1, Deleted: 0,
				Patch:          "@@ -1,1 +1,2 @@\n a\n+b\n",
				BeforeSnapshot: "b1", AfterSnapshot: "a1",
				BeforeText: "a\n", AfterText: "a\nb\n",
			}}},
		{ID: "t2", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"a.go","old_string":"b\n","new_string":"c\n"}`)},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	files := a.agentChangeFiles()
	if len(files) != 1 || files[0].HasSnapshot {
		t.Fatalf("mixed snapshot + non-snapshot must clear HasSnapshot: %+v", files)
	}
}

func TestChatChangeDiffShowsNetSnapshotChange(t *testing.T) {
	// Two edits to one file in a turn: a,b -> a,b,c -> a,b,d. The row
	// counts are the net +1/-0; 查看本次改动差异 must show that net diff,
	// not every intermediate operation (+c, then -c/+d).
	tools := []ChatItem{
		{ID: "tool:1", ToolName: "Edit", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 1, Deleted: 0,
				Patch:          "--- a.go\n+++ a.go\n@@ -1,2 +1,3 @@\n a\n b\n+c\n",
				BeforeSnapshot: "b1", AfterSnapshot: "a1",
				BeforeText: "a\nb\n", AfterText: "a\nb\nc\n",
			}}},
		{ID: "tool:2", ToolName: "Edit", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch:          "--- a.go\n+++ a.go\n@@ -1,3 +1,3 @@\n a\n b\n-c\n+d\n",
				BeforeSnapshot: "a1", AfterSnapshot: "a2",
				BeforeText: "a\nb\nc\n", AfterText: "a\nb\nd\n",
			}}},
	}
	a, tt, origin, _ := chatChangeFixture(t, tools)
	reply := a.active().items[len(a.active().items)-1]
	refs := a.assistantChangeFiles(reply, origin)
	if len(refs) != 1 || refs[0].Added != 1 || refs[0].Deleted != 0 {
		t.Fatalf("row refs = %+v, want one net +1/-0 row", refs)
	}
	if strings.Contains(refs[0].Patch, "+c") || !strings.Contains(refs[0].Patch, "+d") {
		t.Fatalf("patch = %q, want the net diff only", refs[0].Patch)
	}
	if err := tt.RightClick("chat file a.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("查看本次改动差异"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.data.diff == nil {
		t.Fatalf("no diff data, err=%q req=%+v", a.files.data.err, a.files.req)
	}
	if a.files.data.diff.added != 1 || a.files.data.diff.deleted != 0 {
		t.Fatalf("diff header +%d -%d, want +1 -0", a.files.data.diff.added, a.files.data.diff.deleted)
	}
	if text := a.files.data.diff.patch.Work.Text; strings.Contains(text, "+c") || strings.Contains(text, "-c") || !strings.Contains(text, "+d") {
		t.Fatalf("shown patch = %q, want only the net +d", text)
	}
}

func TestAgentChangeDiffStateReusedAcrossFrames(t *testing.T) {
	// The inline diff's DiffState must survive frames while the texts
	// stay the same, so the editor keeps its computed diff and expanded
	// separators instead of remounting from scratch every render.
	a, tt, _, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:1", ToolName: "Edit", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch:          "--- a.go\n+++ a.go\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n",
				BeforeSnapshot: "b1", AfterSnapshot: "a1",
				BeforeText: "a\nb\n", AfterText: "a\nc\n",
			}}},
	})
	a.openAgentChanges()
	tt.Frame()
	files := a.agentChangeFiles()
	if len(files) != 1 {
		t.Fatalf("files = %+v", files)
	}
	key := files[0].key()
	st := &a.agentChanges
	st.ensure()
	st.expanded[key] = true
	a.loadAgentChangeFile(files[0])
	tt.Frame()
	first := st.diffs[key]
	if first.state == nil {
		t.Fatal("expanded diff built no DiffState")
	}
	tt.Frame()
	tt.Frame()
	again := st.diffs[key]
	if again.state != first.state || again.sig != first.sig {
		t.Fatalf("diff state rebuilt across frames: %p -> %p", first.state, again.state)
	}
	// New texts must build a new state rather than show the old diff.
	chat := a.active()
	for i := range chat.items {
		for j := range chat.items[i].Files {
			if chat.items[i].Files[j].Path == "a.go" {
				chat.items[i].Files[j].AfterText = "a\nd\n"
				chat.items[i].Files[j].AfterSnapshot = "a2"
			}
		}
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	newFile := a.agentChangeFiles()[0]
	if newFile.key() != key {
		t.Fatalf("file key changed: %q -> %q", key, newFile.key())
	}
	st.expanded[key] = true
	a.loadAgentChangeFile(newFile)
	tt.Frame()
	if rebuilt := st.diffs[key]; rebuilt.state == first.state {
		t.Fatal("diff state kept after its texts changed")
	}
}

func TestChatFileDiffSectionsReusedAcrossFrames(t *testing.T) {
	a, tt, _, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:1", ToolName: "Edit", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{
				Path: "a.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
				Patch: "--- a.go\n+++ a.go\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n",
			}}},
	})
	if err := tt.RightClick("chat file a.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("查看本次改动差异"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.files.cachedChatDiff) == 0 || a.files.cachedChatDiff[0].state == nil {
		t.Fatalf("chat diff sections = %+v", a.files.cachedChatDiff)
	}
	first := a.files.cachedChatDiff[0].state
	sig := a.files.cachedChatDiffSig
	tt.Frame()
	tt.Frame()
	if len(a.files.cachedChatDiff) == 0 || a.files.cachedChatDiff[0].state != first || a.files.cachedChatDiffSig != sig {
		t.Fatalf("chat diff sections rebuilt across frames: sig %q -> %q", sig, a.files.cachedChatDiffSig)
	}
}

func TestMobileInlineChangeFileShowsOnlyThisRefsOps(t *testing.T) {
	a, _, origin, _ := chatChangeFixture(t, []ChatItem{
		{ID: "tool:write", ToolName: "Write", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","content":"one\ntwo\n"}`)},
		{ID: "tool:edit", ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"two\n","new_string":"three\n"}`)},
	},
	)
	ref := chatFileRef{Path: "internal/app/view.go", Tool: true,
		Ops: []chatFileEdit{{Kind: "replace", OldText: "two\n", NewText: "three\n"}}}
	f, _ := a.mobileInlineChangeFile(origin, ref)
	if len(f.Ops) != 1 || f.Ops[0].Kind != "replace" || f.Ops[0].NewText != "three\n" {
		t.Fatalf("mobile inline change ops = %+v, want only this ref's replace", f.Ops)
	}
}
