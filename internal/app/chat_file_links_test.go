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

	"github.com/egoist/mygo/ui"
	"jijm/internal/hc"
	"jijm/internal/host"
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
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()

	link, ok := tt.Find("spec")
	if !ok {
		t.Fatal("Markdown file link missing")
	}
	tt.ClickAt(link.X+10, link.Y+link.H/2)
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
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	return a, tt, posted
}

func TestChatFileMarkdownClickLineAndRemoteIsolation(t *testing.T) {
	for _, dest := range []string{"<src/a b.go:2>", "src/a%20b.go#L2", "</srv/project/src/a b.go#L2>"} {
		t.Run(dest, func(t *testing.T) {
			a, tt, posted := chatFileFixture(t, "[查看]("+dest+")")
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			if !a.git.open || a.inspector.tab != inspectorFiles || a.files.req.file != "/srv/project/src/a b.go" || a.files.req.target.On != "chat-box" {
				t.Fatalf("request %+v", a.files.req)
			}
			if a.files.workspace.jumpLine != 2 {
				t.Fatalf("jump %d", a.files.workspace.jumpLine)
			}
			nextPost(t, posted)
			tt.Frame()
			// The single-page Files panel shows an editable file in the
			// editor at every width, not a narrow read-only preview.
			if a.files.workspace.jumpLine != 0 || !tt.HasText("files editor") {
				t.Fatal("line jump did not reach the editor")
			}
			fake := a.files.rpc.(*fakeFilesRPC)
			if len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "chat-box" || fake.reads != 0 {
				t.Fatalf("wrong machine %+v", fake)
			}
			if a.imagePreview.open || len(tt.OpenedURLs()) != 0 {
				t.Fatal("file misrouted")
			}
			a.syncFilesPanel()
			if a.files.req.target.On != "chat-box" || a.files.req.file == "" {
				t.Fatal("worker stole target")
			}
		})
	}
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

func TestChatFileDirtySaveDiscardCancelAndDiff(t *testing.T) {
	for _, action := range []string{"save", "discard", "cancel", "switch"} {
		t.Run(action, func(t *testing.T) {
			a, tt, _ := chatFileFixture(t, "[查看](next.go:2)")
			a.files.rpc = nil
			old := filesDocument{target: filesTarget{Key: "old", On: "old-box", Root: "/old"}, path: "/old/draft.go", original: "before", text: "draft", revision: "rev"}
			a.files.workspace.document = old
			a.files.req = filesRequest{target: old.target, file: old.path}
			a.files.data = filesData{file: old.path, text: old.original, revision: "rev"}
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			w := &a.files.workspace
			if w.next == nil || w.next.line != 2 || w.document != old {
				t.Fatal("draft lost")
			}
			a.syncFilesPanel()
			if w.next == nil || w.next.link == nil || w.next.line != 2 {
				t.Fatal("sync replaced pending link")
			}
			switch action {
			case "save":
				a.applyFilesSave(old, host.FilesSaveResult{}, errors.New("conflict"))
				if !w.dirty() || w.next == nil {
					t.Fatal("failed save lost draft")
				}
				a.applyFilesSave(old, host.FilesSaveResult{Revision: "saved"}, nil)
			case "discard":
				a.discardFilesDocument()
			case "cancel":
				tt.Frame()
				if err := tt.Click("cancel file navigation"); err != nil {
					t.Fatal(err)
				}
				if w.next != nil || w.document != old {
					t.Fatal("cancel lost draft")
				}
				return
			case "switch":
				other := newChatState("other", "")
				a.chats = append(a.chats, other)
				a.loadActiveMirror(other)
				if w.next != nil || w.document != old {
					t.Fatal("chat switch retained pending action or lost draft")
				}
				return
			}
			if a.files.req.file != "/srv/project/next.go" || a.files.req.target.On != "chat-box" || w.jumpLine != 2 {
				t.Fatalf("resume %+v jump %d", a.files.req, w.jumpLine)
			}
		})
	}
	a, _, _ := chatFileFixture(t, "done")
	a.files.workspace.document = filesDocument{path: "/old", text: "dirty", original: "clean"}
	a.openChatFile(a.chatFileOriginFor(a.active()), chatFileRef{Path: "next.go"}, &chatFileDiffRequest{patch: "--- next.go\n+++ next.go\n@@ -1 +1 @@\n-a\n+b\n", added: 1, deleted: 1})
	if a.files.workspace.next == nil || a.files.workspace.next.diff == nil || !a.files.workspace.dirty() {
		t.Fatal("diff bypassed draft guard")
	}
	a.discardFilesDocument()
	if a.files.data.diff == nil || a.files.workspace.document.path != "" {
		t.Fatal("diff navigation failed")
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
	a := New("")
	a.cwd = "/repo"
	a.applySDK(json.RawMessage(`{"type":"assistant","uuid":"u","message":{"content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"main.go","old_string":"ignored","new_string":"ignored"}}]}}`))
	a.applySDK(json.RawMessage(`{"type":"user","tool_use_result":{"filePath":"/repo/main.go","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":2,"lines":["-old","+new","+two"]}],"gitDiff":{"additions":999,"deletions":999}},"message":{"content":[{"type":"tool_result","tool_use_id":"e1","content":"changed +9000 -9000"}]}}`))
	item := a.chat[0]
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

func TestChatFileWorkspaceDiffClickAndStaleReply(t *testing.T) {
	for _, stale := range []bool{false, true} {
		a, tt, posted := chatFileFixture(t, "[查看](main.go)")
		fake := &chatWorkspaceRPC{}
		a.files.rpc = fake
		if err := tt.RightClick("chat file main.go"); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("查看工作区差异"); err != nil {
			t.Fatal(err)
		}
		if a.files.req.diff == nil || !a.files.req.diff.workspace || !a.files.loading {
			t.Fatal("workspace diff did not start")
		}
		if stale {
			other := newChatState("other", "")
			a.chats = append(a.chats, other)
			a.loadActiveMirror(other)
		}
		nextPost(t, posted)
		if stale {
			if a.files.data.diff != nil {
				t.Fatal("stale workspace diff applied")
			}
			continue
		}
		tt.Frame()
		if a.files.data.diff == nil || !a.files.data.diff.counted || a.files.data.diff.added != 6 || a.files.data.diff.deleted != 2 {
			t.Fatalf("workspace counts %+v", a.files.data.diff)
		}
		if len(fake.specs) != 6 {
			t.Fatalf("unbounded or missing reads: %d", len(fake.specs))
		}
		for _, spec := range fake.specs {
			if spec.On != "chat-box" || spec.Line != "" {
				t.Fatalf("wrong provider %+v", spec)
			}
		}
		if !tt.HasText("+6") || !tt.HasText("-2") {
			t.Fatalf("counts absent %q", tt.Texts())
		}
	}
}

func chatFileMarkdownRefs(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "[f%d](file%d.go) ", i, i)
	}
	return b.String()
}

func TestAssistantFileRowsWindow(t *testing.T) {
	refs := make([]chatFileRef, 8)
	for i := range refs {
		refs[i] = chatFileRef{Path: fmt.Sprintf("file%d.go", i+1)}
	}
	shown, hidden := chatFileRowWindow(refs, false)
	if len(shown) != 6 || hidden != 2 || shown[0].Path != "file1.go" || shown[5].Path != "file6.go" {
		t.Fatalf("folded window = %d shown, %d hidden: %+v", len(shown), hidden, shown)
	}
	shown, hidden = chatFileRowWindow(refs, true)
	if len(shown) != 8 || hidden != 2 {
		t.Fatalf("open window = %d shown, %d hidden", len(shown), hidden)
	}
	shown, hidden = chatFileRowWindow(refs[:6], false)
	if len(shown) != 6 || hidden != 0 {
		t.Fatalf("six-file window = %d shown, %d hidden", len(shown), hidden)
	}
}

func TestAssistantFileRowsFoldAndExpand(t *testing.T) {
	_, tt, _ := chatFileFixture(t, chatFileMarkdownRefs(8))
	for i := 1; i <= 6; i++ {
		if !tt.HasText(fmt.Sprintf("file%d.go", i)) {
			t.Fatalf("row %d missing before expanding: %q", i, tt.Texts())
		}
	}
	for i := 7; i <= 8; i++ {
		if tt.HasText(fmt.Sprintf("file%d.go", i)) {
			t.Fatalf("row %d shown before expanding: %q", i, tt.Texts())
		}
	}
	if !tt.HasText("更多 2 个") {
		t.Fatalf("folded toggle missing: %q", tt.Texts())
	}
	if err := tt.Click("chat files more as:files"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for i := 1; i <= 8; i++ {
		if !tt.HasText(fmt.Sprintf("file%d.go", i)) {
			t.Fatalf("row %d hidden after expanding: %q", i, tt.Texts())
		}
	}
	if !tt.HasText("收起") {
		t.Fatalf("open toggle missing: %q", tt.Texts())
	}
	if err := tt.Click("chat files more as:files"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for i := 7; i <= 8; i++ {
		if tt.HasText(fmt.Sprintf("file%d.go", i)) {
			t.Fatalf("row %d still shown after collapsing: %q", i, tt.Texts())
		}
	}
	if !tt.HasText("更多 2 个") || tt.HasText("收起") {
		t.Fatalf("collapse did not restore the folded toggle: %q", tt.Texts())
	}
}

func TestAssistantFileRowsSixFilesNoToggle(t *testing.T) {
	_, tt, _ := chatFileFixture(t, chatFileMarkdownRefs(6))
	for i := 1; i <= 6; i++ {
		if !tt.HasText(fmt.Sprintf("file%d.go", i)) {
			t.Fatalf("row %d missing: %q", i, tt.Texts())
		}
	}
	if _, ok := tt.Find("chat files more as:files"); ok {
		t.Fatalf("toggle drawn for six files: %q", tt.Texts())
	}
	if tt.HasText("更多") || tt.HasText("收起") {
		t.Fatalf("toggle text drawn for six files: %q", tt.Texts())
	}
}

func TestChatFileActionsNativeToolDiff(t *testing.T) {
	a, tt, _ := chatFileFixture(t, "[查看](main.go:2)")
	ref, ok := chatStructuredPatch("main.go", []chatStructuredHunk{{1, 1, 1, 2, []string{"-old", "+new", "+extra"}}})
	if !ok {
		t.Fatal("fixture")
	}
	chat := a.active()
	chat.items = []ChatItem{{ID: "tool:edit", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true, FileOrigin: a.chatFileOriginFor(chat), Files: []chatFileRef{ref}}, chat.items[0]}
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.RightClick("chat file main.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("查看本次改动差异"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.data.diff == nil || !tt.HasText("+2") || !tt.HasText("-1") || !tt.HasText("chat diff scope") {
		t.Fatalf("native diff absent %q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), " "), "当前工作区差异") {
		t.Fatal("scope prose leaked into visible UI")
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
