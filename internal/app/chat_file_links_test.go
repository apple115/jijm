package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"jijm/internal/hc"

	"github.com/egoist/mygo/ui"
)

func TestChatFileDestinationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		dest, path, anchor string
		line               int
		dir                bool
	}{
		{"src/main.go:12", "src/main.go", "", 12, false},
		{"main.go:12:4", "main.go", "", 12, false},
		{"a.go:12-20", "a.go", "", 12, false},
		{"a.go:12:5-20:9", "a.go", "", 12, false},
		{"</tmp/a b.go:23>", "/tmp/a b.go", "", 23, false},
		{"src/a%20b.go#L9", "src/a b.go", "", 9, false},
		{"./src/main.go#L2-L7", "src/main.go", "", 2, false},
		{"a.go#L12C5", "a.go", "", 12, false},
		{"a.go#L12C5-L20C10", "a.go", "", 12, false},
		{"README", "README", "", 0, false},
		{"/tmp/a%23b.go", "/tmp/a#b.go", "", 0, false},
		{"../other/main.go", "../other/main.go", "", 0, false},
		{"src/", "src", "", 0, true},
		{"/tmp/docs/", "/tmp/docs", "", 0, true},
		{"./src/#L9", "src", "", 0, true},
		{"file:///tmp/a.go", "/tmp/a.go", "", 0, false},
		{"file://localhost/tmp/a.go#L12", "/tmp/a.go", "", 12, false},
		{"file:///tmp/my%20file.md#section-1", "/tmp/my file.md", "#section-1", 0, false},
		{"a.go#word", "a.go", "#word", 0, false},
		{"~/a.go", "~/a.go", "", 0, false},
		{"~/docs/spec.md#overview", "~/docs/spec.md", "#overview", 0, false},
	} {
		ref, ok := chatFileDestination(tc.dest)
		if !ok || ref.Path != tc.path || ref.Line != tc.line || ref.Anchor != tc.anchor || ref.Dir != tc.dir {
			t.Fatalf("%q = %+v %v, want path=%q anchor=%q line=%d dir=%v", tc.dest, ref, ok, tc.path, tc.anchor, tc.line, tc.dir)
		}
	}
	for _, bad := range []string{"#heading", "https://host/a.go", "file://other-host/a.go", "//host/a.go", "javascript:alert", "mailto:x@y", "main.go?raw=1", "a.go#", "a%00.go", "~", "~user/a.go", "./", "../", "a/../", "a/.."} {
		if ref, ok := chatFileDestination(bad); ok {
			t.Fatalf("accepted %q: %+v", bad, ref)
		}
	}
	refs := chatTextFiles("prose main.go and +99/-5. `identifier` `go test ./a.go` `a.go:3` `docs/` [link](<src/a b.go#L4>) [same](a.go) ![picture](shot.png)\n\n```go\n[no](other.go)\n```\n")
	if len(refs) != 3 || refs[0].Path != "a.go" || refs[0].Line != 3 || refs[1].Path != "docs" || !refs[1].Dir || refs[2].Path != "src/a b.go" {
		t.Fatalf("refs %+v", refs)
	}
}

func TestChatFileLocalHomeAndMarkdownAnchor(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	notePath := filepath.Join(home, "docs", "spec.md")
	if err := os.MkdirAll(filepath.Dir(notePath), 0o755); err != nil {
		t.Fatal(err)
	}
	const md = "# Spec\n\n## Overview\n\nbody\n"
	if err := os.WriteFile(notePath, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.homeDir = home
	a.projects = []Project{{ID: "p", Path: proj}}
	a.active().meta.ProjectID = "p"
	a.appendAssistant("as:home", "[spec](~/docs/spec.md#overview)")
	a.files.rpc = &fakeFilesRPC{execRes: okExec(filesMarkdownReply(md, "rev-1"))}
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.sidebarCollapsed = true // the sidebar subtitle repeats "spec"
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()

	link, ok := tt.Find("spec")
	if !ok {
		t.Fatal("Markdown file link missing")
	}
	tt.ClickAt(ui.Point{X: link.X + 10, Y: link.Y + link.H/2})
	if a.files.req.file != notePath || a.files.req.anchor != "#overview" || a.files.req.linkRef != "" {
		t.Fatalf("req = %+v, want file %q anchor #overview", a.files.req, notePath)
	}
	nextPost(t, posted)
	tt.Frame()
	if a.files.workspace.markdownAnchor != "#overview" || a.files.workspace.markdownAnchorVersion == 0 || a.files.workspace.markdownSource {
		t.Fatalf("workspace = anchor %q ver %d source %v", a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion, a.files.workspace.markdownSource)
	}

	// Same-document fast path updates anchor directly without reloading.
	verBefore := a.files.workspace.markdownAnchorVersion
	origin := a.chatFileOriginFor(a.active())
	a.openChatFile(origin, chatFileRef{Path: "~/docs/spec.md", Anchor: "#details"}, nil)
	if a.files.workspace.markdownAnchor != "#details" || a.files.workspace.markdownAnchorVersion != verBefore+1 || a.files.workspace.markdownSource {
		t.Fatalf("same-doc anchor = %q ver %d (was %d) source %v", a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion, verBefore, a.files.workspace.markdownSource)
	}
}

func TestChatFileDotDirectoriesNeverBecomeChips(t *testing.T) {
	for _, dest := range []string{"./", "../", "a/../"} {
		if ref, ok := chatFileDestination(dest); ok {
			t.Fatalf("%q accepted: %+v", dest, ref)
		}
		if refs := chatTextFiles("[查看](" + dest + ")"); len(refs) != 0 {
			t.Fatalf("%q chipped: %+v", dest, refs)
		}
	}
	a, tt, _ := chatFileFixture(t, "[查看](../)")
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	if a.git.open || a.files.req.file != "" || a.files.req.dir != "" || len(tt.OpenedURLs()) != 0 {
		t.Fatalf("dot link opened something: req=%+v urls=%v", a.files.req, tt.OpenedURLs())
	}
}

func chatFileFixture(t *testing.T, text string) (*App, *ui.Tester, chan func()) {
	t.Helper()
	a := New("")
	a.projects = []Project{{ID: "p", Path: "/srv/project", Machine: "chat-box"}}
	a.active().meta.ProjectID = "p"
	a.appendAssistant("as:files", text)
	a.runs = []Run{{ID: "unrelated", Host: "other-box", Cwd: "/other", ChatID: "other"}}
	a.selectedRun = "unrelated"
	a.files.rpc = &fakeFilesRPC{execRes: okExec(`{"text":"one\n世界\nthree\n","revision":"rev","size":20}`)}
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	// The sidebar's recent-reply subtitle can repeat the message text these
	// link tests locate with tt.Find, so keep this fixture on the chat pane.
	a.sidebarCollapsed = true
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()
	return a, tt, posted
}

func TestChatFileCapturesInactiveMessageOrigin(t *testing.T) {
	a := New("")
	origin := newChatState("origin", "p")
	a.chats = append(a.chats, origin)
	a.projects = []Project{{ID: "p", Path: "/old", Machine: "remote"}}
	a.appendAssistantFor(origin, "as:old", "[code](file.go)")
	a.projects[0].Path, a.projects[0].Machine = "/new", "other"
	a.loadActiveMirror(origin)
	a.openChatFile(origin.items[0].FileOrigin, chatFileRef{Path: "file.go"}, nil)
	if a.files.req.target.On != "remote" || a.files.req.file != "/old/file.go" {
		t.Fatalf("origin changed %+v", a.files.req)
	}
}

func TestChatFileUnknownAndProjectlessRemoteOrigin(t *testing.T) {
	a := New("")
	a.cwd = "/local"
	a.active().meta.ProjectID = "missing"
	if o := a.chatFileOriginFor(a.active()); o.Err == "" {
		t.Fatal("missing project became local")
	}
	a.active().meta.ProjectID = ""
	a.runs = []Run{{ID: "remote", ChatID: a.activeChatID, Host: "remote", Cwd: "/remote"}, {ID: "selected", Host: "other", Cwd: "/other"}}
	a.selectedRun = "selected"
	o := a.chatFileOriginFor(a.active())
	if o.Target.On != "remote" || o.Target.Root != "/remote" {
		t.Fatalf("origin %+v", o)
	}
	a.runs = append(a.runs, Run{ChatID: a.activeChatID, Host: "different", Cwd: "/different"})
	if a.chatFileOriginFor(a.active()).Err == "" {
		t.Fatal("ambiguous origin accepted")
	}
}

func TestChatFileLateRepliesAndBoundedQueue(t *testing.T) {
	a, _, posted := chatFileFixture(t, "done")
	o := a.chatFileOriginFor(a.active())
	a.openChatFile(o, chatFileRef{Path: "first.go"}, nil)
	for i := 0; i < 20; i++ {
		a.openChatFile(o, chatFileRef{Path: fmt.Sprintf("file%d.go", i)}, nil)
	}
	if !a.files.busy || a.files.pending == nil || a.files.pending.file != "/srv/project/file19.go" {
		t.Fatal("queue did not coalesce")
	}
	nextPost(t, posted)
	nextPost(t, posted)
	if a.files.workspace.document.path != "/srv/project/file19.go" {
		t.Fatal("stale read replaced last click")
	}
	a.openChatFile(o, chatFileRef{Path: "late.go"}, nil)
	original := a.active()
	other := newChatState("other", "")
	a.chats = append(a.chats, other)
	a.loadActiveMirror(other)
	a.loadActiveMirror(original)
	nextPost(t, posted)
	if a.files.workspace.document.path != "" {
		t.Fatal("round trip chat switch accepted stale read")
	}
}

func TestChatToolStructuredCountsAndDedup(t *testing.T) {
	// The tool's own structured patch is the count; the workspace-wide
	// gitDiff and any prose in the result must not invent stats.
	item := ChatItem{
		ID: "tool:e1", ToolName: "Edit", ToolOK: true, ToolDone: true,
		Files: chatToolFiles("Edit", json.RawMessage(`{"file_path":"main.go","old_string":"ignored","new_string":"ignored"}`)),
	}
	updateChatToolFiles(&item, nil, json.RawMessage(`{"filePath":"/repo/main.go","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":2,"lines":["-old","+new","+two"]}],"gitDiff":{"additions":999,"deletions":999}}`))
	if len(item.Files) != 1 || !item.Files[0].Counted || item.Files[0].Added != 2 || item.Files[0].Deleted != 1 {
		t.Fatalf("counts %+v", item.Files)
	}
	refs := mergeChatFileRefs(append([]chatFileRef(nil), item.Files...), chatTextFiles("[file](main.go) `main.go:2`"), "/repo")
	if len(refs) != 1 || refs[0].Added != 2 {
		t.Fatalf("dedup %+v", refs)
	}
	for _, raw := range []string{
		`{"filePath":"main.go","structuredPatch":[]}`,
		`{"filePath":"main.go","structuredPatch":[{"oldStart":1,"oldLines":4,"newStart":1,"newLines":2,"lines":["-old","+new"]}]}`,
		`{"filePath":"main.go","staged":true,"structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":1,"lines":["-old","+new"]}]}`,
	} {
		it := ChatItem{ToolName: "Write", ToolOK: true, ToolDone: true, Files: chatToolFiles("Write", json.RawMessage(`{"file_path":"main.go","content":"a\nb\nc\n"}`))}
		updateChatToolFiles(&it, nil, json.RawMessage(raw))
		if len(it.Files) != 1 || it.Files[0].Counted {
			t.Fatalf("invented stats %s: %+v", raw, it.Files)
		}
	}
	patch := "*** Begin Patch\n*** Update File: src/a.go\n@@\n-old\n+new\n+more\n*** Delete File: old.go\n*** End Patch\n"
	input, _ := json.Marshal(map[string]string{"patch": patch})
	refs = chatToolFiles("apply_patch", input)
	if len(refs) != 2 || refs[0].Added != 2 || refs[0].Deleted != 1 || refs[1].Counted {
		t.Fatalf("patch %+v", refs)
	}
	failed := completedChatFiles(ChatItem{Files: refs, ToolDone: true, ToolOK: false})
	if failed[0].Counted || failed[0].Patch != "" {
		t.Fatal("failed tool claimed changes")
	}
	if len(chatToolFiles("Bash", json.RawMessage(`{"command":"echo main.go +30 -2"}`))) != 0 {
		t.Fatal("shell prose parsed")
	}
}

type chatFileThreadRPC struct {
	ui   uint64
	onUI atomic.Bool
	spec hc.ExecSpec
}

func (f *chatFileThreadRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected file read")
}
func (f *chatFileThreadRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.spec = spec
	if currentGoroutineID() == f.ui {
		f.onUI.Store(true)
	}
	return okExec(`{"text":"remote content","size":14,"revision":"remote"}`), nil
}

func TestChatFileRemoteNamesakeAndIOThread(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "same.go")
	if err := os.WriteFile(path, []byte("LOCAL"), 0600); err != nil {
		t.Fatal(err)
	}
	a, _, posted := chatFileFixture(t, "done")
	a.projects[0].Path = root
	fake := &chatFileThreadRPC{ui: currentGoroutineID()}
	a.files.rpc = fake
	a.openChatFile(a.chatFileOriginFor(a.active()), chatFileRef{Path: path}, nil)
	nextPost(t, posted)
	if fake.onUI.Load() || fake.spec.On != "chat-box" || a.files.data.text != "remote content" {
		t.Fatal("remote route used local disk or UI thread")
	}
	bytes, _ := os.ReadFile(path)
	if string(bytes) != "LOCAL" {
		t.Fatal("link modified source")
	}
}

type chatWorkspaceRPC struct{ specs []hc.ExecSpec }

func (f *chatWorkspaceRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected file read")
}
func (f *chatWorkspaceRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.specs = append(f.specs, spec)
	args := strings.Join(spec.Argv, " ")
	switch {
	case strings.Contains(args, "rev-parse"):
		return okExec("/srv/project\n"), nil
	case strings.Contains(args, "ls-files"):
		return okExec("main.go\x00"), nil
	case strings.Contains(args, "--numstat"):
		return okExec("3\t1\tmain.go\x00"), nil
	default:
		return okExec("diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1,3 @@\n-old\n+one\n+two\n+three\n"), nil
	}
}

// chatChangeFixture puts a turn's tool items before the assistant row the
// fixture created, the way the transcript holds them, and returns the origin
// they share.
func chatChangeFixture(t *testing.T, tools []ChatItem) (*App, *ui.Tester, chatFileOrigin, chan func()) {
	t.Helper()
	a, tt, posted := chatFileFixture(t, "done")
	chat := a.active()
	origin := a.chatFileOriginFor(chat)
	for i := range tools {
		tools[i].Kind = ChatTool
		tools[i].FileOrigin = origin
	}
	chat.items = append(tools, chat.items[0])
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	return a, tt, origin, posted
}

// TestAssistantChangeFilesKeepOnlyProjectChanges is the reported row: reads,
// files outside the project, directories and failed calls never reach the
// list; changed files are named relative to the project, sorted by path.
func TestAssistantChangeFilesKeepOnlyProjectChanges(t *testing.T) {
	tools := []ChatItem{
		{ID: "tool:read", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{Path: "/srv/project/internal/app/read.go"}}},
		{ID: "tool:view", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{Path: "/srv/project/internal/app/view.go", Tool: true, Counted: true, Added: 12, Deleted: 3, Patch: "p"}}},
		{ID: "tool:style", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{Path: "internal/app/ui_style.go", Tool: true, Counted: true, Added: 2, Patch: "p"}}},
		{ID: "tool:app", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{Path: "/Applications/jijm.app", Tool: true}}},
		{ID: "tool:dir", ToolDone: true, ToolOK: true,
			Files: []chatFileRef{{Path: "/srv/project/internal", Tool: true, Dir: true}}},
		{ID: "tool:failed", ToolDone: true, ToolOK: false,
			Files: []chatFileRef{{Path: "/srv/project/internal/app/failed.go", Tool: true, Counted: true, Added: 9, Deleted: 9, Patch: "p"}}},
	}
	a, _, origin, _ := chatChangeFixture(t, tools)
	item := a.active().items[len(a.active().items)-1]
	refs := a.assistantChangeFiles(item, origin)
	if len(refs) != 2 || refs[0].Path != "internal/app/ui_style.go" || refs[1].Path != "internal/app/view.go" {
		t.Fatalf("change refs = %+v", refs)
	}
	if !refs[1].Counted || refs[1].Added != 12 || refs[1].Deleted != 3 {
		t.Fatalf("relative view.go lost its counts: %+v", refs[1])
	}
}

func TestAssistantChangeFilesScanWholeLongToolBatch(t *testing.T) {
	tools := []ChatItem{{
		ID: "tool:early", ToolName: "Bash", ToolDone: true, ToolOK: true,
		Files: []chatFileRef{{Path: "internal/hostcore/early.go", Tool: true, Counted: true, Added: 2, Patch: "p"}},
	}}
	for i := 0; i < 80; i++ {
		tools = append(tools, ChatItem{ID: fmt.Sprintf("tool:read-%d", i), ToolName: "Bash", ToolDone: true, ToolOK: true})
	}
	a, _, origin, _ := chatChangeFixture(t, tools)
	item := a.active().items[len(a.active().items)-1]
	refs := a.assistantChangeFiles(item, origin)
	if len(refs) != 1 || refs[0].Path != "internal/hostcore/early.go" || refs[0].Added != 2 {
		t.Fatalf("early edit in long tool batch was missed: %+v", refs)
	}
}

func TestAssistantChangeFilesAggregateWholeTurnAcrossAssistantSegments(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p", Path: "/srv/project"}}
	chat := a.active()
	chat.meta.ProjectID = "p"
	origin := a.chatFileOriginFor(chat)
	const turn = "user-turn-doc"
	chat.items = []ChatItem{
		{ID: "u1", DocID: turn, Kind: ChatUser},
		{ID: "t1", DocID: "t1", ReplyTo: turn, Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true, FileOrigin: origin,
			Files: []chatFileRef{{Path: "internal/a.go", Tool: true, Counted: true, Added: 2, Patch: "p"}}},
		{ID: "as1", DocID: "as1", ReplyTo: turn, Kind: ChatAssistant},
		{ID: "t2", DocID: "t2", ReplyTo: turn, Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true, FileOrigin: origin,
			Files: []chatFileRef{{Path: "internal/b.go", Tool: true, Counted: true, Added: 3, Patch: "p"}}},
		{ID: "as2", DocID: "as2", ReplyTo: turn, Kind: ChatAssistant},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	refs := a.assistantChangeFiles(chat.items[4], origin)
	if len(refs) != 2 || refs[0].Path != "internal/a.go" || refs[1].Path != "internal/b.go" {
		t.Fatalf("turn changes = %+v, want edits from both assistant segments", refs)
	}
}

// TestAssistantChangeListFoldsLongTurns draws the list: a long turn is one
// summary line with the turn's totals, and opening it names every file
// relative to the project, never by absolute location.
func TestAssistantChangeListFoldsLongTurns(t *testing.T) {
	var files []chatFileRef
	for i := 1; i <= 7; i++ {
		files = append(files, chatFileRef{
			Path: fmt.Sprintf("/srv/project/f%d.go", i), Tool: true,
			Counted: true, Added: i, Deleted: 1, Patch: "p",
		})
	}
	a, tt, _, _ := chatChangeFixture(t, []ChatItem{{ID: "tool:batch", ToolDone: true, ToolOK: true, Files: files}})
	if !tt.HasText("改动 7 个文件") || !tt.HasText("+28") || !tt.HasText("−7") {
		t.Fatalf("summary missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat file f1.go"); ok {
		t.Fatalf("closed list drew its rows: %q", tt.Texts())
	}
	const header = "chat changes as:files"
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fileMore["as:files"] {
		t.Fatalf("click did not open: %v", a.fileMore)
	}
	if _, ok := tt.Find("chat file f1.go"); !ok {
		t.Fatalf("open list lost its rows: %q", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "/srv/project") {
			t.Fatalf("absolute path drawn: %q", text)
		}
	}
}

// TestAssistantChangeListSixFilesStayOpen keeps a short turn readable: six
// changed files draw their rows without an extra click.
func TestAssistantChangeListSixFilesStayOpen(t *testing.T) {
	var files []chatFileRef
	for i := 1; i <= 6; i++ {
		files = append(files, chatFileRef{Path: fmt.Sprintf("file%d.go", i), Tool: true, Counted: true, Added: 1, Patch: "p"})
	}
	_, tt, _, _ := chatChangeFixture(t, []ChatItem{{ID: "tool:batch", ToolDone: true, ToolOK: true, Files: files}})
	for i := 1; i <= 6; i++ {
		if _, ok := tt.Find(fmt.Sprintf("chat file file%d.go", i)); !ok {
			t.Fatalf("row %d missing: %q", i, tt.Texts())
		}
	}
}

// TestAssistantChangeListSingleFileRow is the common one-file turn: the row
// is the file, with its counts, and no summary header above it.
func TestAssistantChangeListSingleFileRow(t *testing.T) {
	_, tt, _, _ := chatChangeFixture(t, []ChatItem{{ID: "tool:edit", ToolDone: true, ToolOK: true,
		Files: []chatFileRef{{Path: "/srv/project/internal/app/view.go", Tool: true, Counted: true, Added: 12, Deleted: 3, Patch: "p"}}}})
	if _, ok := tt.Find("chat file internal/app/view.go"); !ok {
		t.Fatalf("single row missing: %q", tt.Texts())
	}
	if !tt.HasText("internal/app/view.go") || !tt.HasText("+12") || !tt.HasText("−3") {
		t.Fatalf("single row lost its path or counts: %q", tt.Texts())
	}
	if tt.HasText("改动 1 个文件") {
		t.Fatalf("single row kept a summary header: %q", tt.Texts())
	}
}

// TestChatInlineCodeDropsIdentifierTokens pins the reported false chips:
// identifiers, dotted calls, a chat/session name and a version all have a
// file extension by filepath.Ext, but none of them names a file.
func TestChatInlineCodeDropsIdentifierTokens(t *testing.T) {
	for _, tok := range []string{"Project.ID", "ChatMeta.ID", "Host.ID", "project.ID", "project.upsert", "chat.session", "0.1.1-preview.4", "72a6b1a..2b68fb4"} {
		if refs := chatTextFiles("`" + tok + "`"); len(refs) != 0 {
			t.Fatalf("%q chipped: %+v", tok, refs)
		}
	}
	line := "`Project.ID` `ChatMeta.ID` `Host.ID` `project.ID` `project.upsert` `chat.session` `0.1.1-preview.4` `72a6b1a..2b68fb4`"
	if refs := chatTextFiles(line); len(refs) != 0 {
		t.Fatalf("identifier line chipped: %+v", refs)
	}
	// Links keep their existing rule: an explicit destination is a reference
	// the person wrote, so a dotted name behind [text](dest) still counts.
	if refs := chatTextFiles("[查看](src/greeting.go#L3)"); len(refs) != 1 || refs[0].Path != "src/greeting.go" || refs[0].Line != 3 {
		t.Fatalf("link ref lost: %+v", refs)
	}
}

// TestChatInlineCodeKeepsRealPaths pins the paths that must still become
// chips: slashed paths, a slashed directory, an absolute app binary, a known
// filename without an extension and a known module file.
func TestChatInlineCodeKeepsRealPaths(t *testing.T) {
	text := "`internal/doc/workspace.go` `workspace.go:174` `localdocs.go` `ios/` " +
		"`/Applications/jijm.app/Contents/MacOS/jijm` `Makefile` `go.mod`"
	refs := chatTextFiles(text)
	want := []struct {
		path string
		line int
		dir  bool
	}{
		{"internal/doc/workspace.go", 0, false},
		{"workspace.go", 174, false},
		{"localdocs.go", 0, false},
		{"ios", 0, true},
		{"/Applications/jijm.app/Contents/MacOS/jijm", 0, false},
		{"Makefile", 0, false},
		{"go.mod", 0, false},
	}
	if len(refs) != len(want) {
		t.Fatalf("refs %+v", refs)
	}
	for i, w := range want {
		if refs[i].Path != w.path || refs[i].Line != w.line || refs[i].Dir != w.dir {
			t.Fatalf("ref %d = %+v, want %+v", i, refs[i], w)
		}
	}
}
