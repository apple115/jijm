package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/hc"
)

// This fake executes only the Files helper, only against a test temp directory.
// It never connects to hc or a remote host.
type filesTempRPC struct{ root string }

func (f filesTempRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected file.read")
}
func (f filesTempRPC) Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	if spec.On != "" {
		return hc.ExecResult{}, errors.New("remote execution forbidden in temp fake")
	}
	var op filesOperation
	if err := json.Unmarshal(spec.Input, &op); err != nil {
		return hc.ExecResult{}, err
	}
	if op.Root != f.root || (op.Path != "" && !filesInside(f.root, op.Path)) {
		return hc.ExecResult{}, errors.New("outside test directory")
	}
	cmd := exec.CommandContext(ctx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Stdin = strings.NewReader(string(spec.Input))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return hc.ExecResult{}, errors.New(string(out) + err.Error())
	}
	return okExec(string(out)), nil
}

func filesTempFixture(t *testing.T) (filesTempRPC, filesTarget, string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Fatal("Files helper tests require python3")
	}
	root := t.TempDir()
	path := filepath.Join(root, "note ' $().txt")
	if err := os.WriteFile(path, []byte("hello\r\n世界\n"), 0640); err != nil {
		t.Fatal(err)
	}
	return filesTempRPC{root}, filesTarget{key: "test", root: root}, path
}

func TestFilesHelperReadSaveAndConflict(t *testing.T) {
	client, target, path := filesTempFixture(t)
	ctx := context.Background()
	original, err := runFilesOperation(ctx, client, target, filesOperation{Op: "read", Path: path})
	if err != nil || original.Text != "hello\r\n世界\n" || original.Revision == "" {
		t.Fatalf("read: %+v %v", original, err)
	}
	updated := "edited\r\n世界\n"
	saved, err := runFilesOperation(ctx, client, target, filesOperation{Op: "save", Path: path, Text: updated, Revision: original.Revision})
	if err != nil || saved.Revision == "" {
		t.Fatalf("save: %+v %v", saved, err)
	}
	bytes, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	if string(bytes) != updated || info.Mode().Perm() != 0640 {
		t.Fatalf("saved %q mode %v", bytes, info.Mode())
	}
	if err := os.WriteFile(path, []byte("external change"), 0640); err != nil {
		t.Fatal(err)
	}
	_, err = runFilesOperation(ctx, client, target, filesOperation{Op: "save", Path: path, Text: "overwrite", Revision: saved.Revision})
	if err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("conflict missing: %v", err)
	}
	bytes, _ = os.ReadFile(path)
	if string(bytes) != "external change" {
		t.Fatalf("external edit overwritten: %q", bytes)
	}
}

func TestFilesHelperBoundariesAndSearch(t *testing.T) {
	client, target, path := filesTempFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, text    string
		binary, large bool
	}{
		{"binary", "abc\x00def", true, false}, {"invalid", "abc\xff", true, false},
		{"large", strings.Repeat("x", filesEditLimit+1), false, true},
		{"empty", "", false, false},
	} {
		p := filepath.Join(target.root, tc.name)
		if err := os.WriteFile(p, []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "read", Path: p})
		if err != nil || r.Binary != tc.binary || r.Truncated != tc.large {
			t.Fatalf("%s: %+v %v", tc.name, r, err)
		}
		if (tc.binary || tc.large) && r.Revision != "" {
			t.Fatal("unsafe document editable")
		}
	}
	if err := os.Symlink(path, filepath.Join(target.root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := runFilesOperation(ctx, client, target, filesOperation{Op: "read", Path: filepath.Join(target.root, "link")}); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Link(path, filepath.Join(target.root, "hard")); err != nil {
		t.Fatal(err)
	}
	r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "read", Path: path})
	if err != nil || r.Revision != "" {
		t.Fatalf("hard link editable: %+v %v", r, err)
	}
	if err := os.Mkdir(filepath.Join(target.root, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target.root, "node_modules", "hidden"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "NOTE"})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Path != path {
		t.Fatalf("name search: %+v %v", r, err)
	}
	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "世界", Content: true})
	if err != nil || len(r.Hits) != 2 || r.Hits[0].Line != 2 || r.Skipped < 3 {
		t.Fatalf("content search: %+v %v", r, err)
	}
	for _, hit := range r.Hits {
		if strings.Contains(hit.Path, "node_modules") {
			t.Fatal("ignored directory searched")
		}
	}
}

func TestFilesRemoteNeverReadsLocalSamePath(t *testing.T) {
	_, _, path := filesTempFixture(t)
	fake := &fakeFilesRPC{execRes: okExec(`{"text":"REMOTE","revision":"remote-rev","size":6}`)}
	data := fetchFiles(context.Background(), fake, filesRequest{target: filesTarget{on: "remote", root: filepath.Dir(path)}, file: path})
	if data.text != "REMOTE" || len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "remote" || fake.reads != 0 {
		t.Fatalf("remote route: %+v %+v", data, fake)
	}
}

func filesWorkspaceFixture() *App {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.inspector.width = 640
	target := filesTarget{key: "project:fixture", on: "dev-box", root: "/srv/workspace"}
	a.files.req = filesRequest{target: target, file: "/srv/workspace/main.go"}
	a.files.navigation = filesData{dir: target.root, entries: []pathEntry{{Name: "internal", Dir: true}, {Name: "main.go"}, {Name: "README.md"}, {Name: "go.mod"}}}
	a.files.data = filesData{file: a.files.req.file, text: "package main\n\nfunc main() {\n\tprintln(\"hello workspace\")\n}\n", revision: "rev-1"}
	a.files.workspace.document = filesDocument{target: target, path: a.files.req.file, original: a.files.data.text, text: a.files.data.text, revision: "rev-1"}
	return a
}

func TestFilesDirtyNavigationAndAsyncSaveIsolation(t *testing.T) {
	a := filesWorkspaceFixture()
	w := &a.files.workspace
	w.document.text = "unsaved"
	doc := w.document
	target := filesTarget{key: "other", on: "different-box", root: "/different"}
	a.beginFilesRequest(target, target.root, "")
	if w.next == nil || w.document != doc || a.files.req.target != doc.target {
		t.Fatal("switch lost dirty draft")
	}
	w.saving = true
	a.applyFilesSave(doc, filesReply{}, errors.New("external conflict"))
	if !w.dirty() || w.saveErr == "" || w.next == nil {
		t.Fatal("failed save lost draft or navigation")
	}
	w.saving = true
	a.applyFilesSave(doc, filesReply{Revision: "rev-2"}, nil)
	if a.files.req.target != target || w.dirty() {
		t.Fatal("successful save did not continue navigation")
	}
	w.document = filesDocument{target: target, path: "/different/new", text: "new", original: "new", revision: "new-rev"}
	w.saving = true
	a.applyFilesSave(doc, filesReply{Revision: "late-reply"}, nil)
	if w.document.revision != "new-rev" || !w.saving {
		t.Fatal("stale save applied to another document")
	}
}

func TestFilesSaveCapturesOriginalMachineAndPath(t *testing.T) {
	a := filesWorkspaceFixture()
	w := &a.files.workspace
	w.document.text = "edited"
	fake := &fakeFilesRPC{execRes: okExec(`{"revision":"saved"}`)}
	a.files.rpc = fake
	posted := make(chan func(), 1)
	a.post = func(fn func()) { posted <- fn }
	a.saveFilesDocument()
	a.beginFilesRequest(filesTarget{key: "new", on: "other", root: "/other"}, "/other", "")
	select {
	case fn := <-posted:
		if len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "dev-box" {
			t.Fatalf("save target %+v", fake.execSpecs)
		}
		var op filesOperation
		if err := json.Unmarshal(fake.execSpecs[0].Input, &op); err != nil {
			t.Fatal(err)
		}
		if op.Path != "/srv/workspace/main.go" || op.Text != "edited" || op.Revision != "rev-1" {
			t.Fatalf("save request %+v", op)
		}
		// Prevent a new listing goroutine; the fake only answers the save.
		a.files.rpc = nil
		fn()
		if a.files.req.target.on != "other" {
			t.Fatal("navigation not resumed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("save did not complete")
	}
}

func TestFilesSearchDropsOldTargetAndOldQuery(t *testing.T) {
	a := filesWorkspaceFixture()
	w := &a.files.workspace
	w.searchSeq, w.searching = 4, true
	old := a.files.req.target
	a.applyFilesSearch(3, old, filesReply{Hits: []filesHit{{Name: "stale"}}}, nil)
	if len(w.hits) != 0 || !w.searching {
		t.Fatal("old query applied")
	}
	a.applyFilesSearch(4, filesTarget{on: "wrong"}, filesReply{Hits: []filesHit{{Name: "stale"}}}, nil)
	if len(w.hits) != 0 || !w.searching {
		t.Fatal("old target applied")
	}
	a.applyFilesSearch(4, old, filesReply{Hits: []filesHit{{Path: a.files.req.file, Name: "main.go", Line: 4}}}, nil)
	a.openFilesHit(0)
	if w.searching || w.jumpLine != 4 || w.jumpPath != a.files.req.file {
		t.Fatal("result navigation failed")
	}
	start, end := filesLineSelection("你\n世界\n", 2)
	if start != 2 || end != 4 {
		t.Fatalf("unicode line selection %d %d", start, end)
	}
}

func TestFilesWorkspaceWideNarrowAndEditing(t *testing.T) {
	a := filesWorkspaceFixture()
	tt := ui.NewTester(a.View, 1280, 800)
	if !tt.HasText("files editor") || !tt.HasText("files navigation") || !tt.HasText("files saved") {
		t.Fatalf("wide missing: %q", tt.Texts())
	}
	nav, _ := tt.Find("files navigation")
	doc, _ := tt.Find("files document")
	if doc.X < nav.X+nav.W-1 || doc.W < 200 {
		t.Fatalf("bad split nav=%+v doc=%+v", nav, doc)
	}
	if err := tt.Click("files editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type("// draft\n")
	tt.Frame()
	if !a.files.workspace.dirty() || !tt.HasText("files unsaved") {
		t.Fatal("editing did not mark unsaved")
	}
	draft := a.files.workspace.document.text
	a.inspector.width = 320
	tt.Frame()
	if tt.HasText("files editor") || !tt.HasText("files preview") || !tt.HasText("files unsaved") {
		t.Fatalf("narrow is not read-only draft: %q", tt.Texts())
	}
	if err := tt.Click("files preview"); err != nil {
		t.Fatal(err)
	}
	tt.Type("must not edit")
	if a.files.workspace.document.text != draft {
		t.Fatal("narrow preview edited draft")
	}
	a.inspector.width = 480
	tt.Frame()
	if !tt.HasText("files editor") || a.files.workspace.document.text != draft {
		t.Fatal("480px did not restore editor/draft")
	}
}

func TestFilesSaveEmptyAndSearchResultLimit(t *testing.T) {
	client, target, path := filesTempFixture(t)
	ctx := context.Background()
	r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "read", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runFilesOperation(ctx, client, target, filesOperation{Op: "save", Path: path, Text: "", Revision: r.Revision}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 0 {
		t.Fatalf("empty save: %q %v", data, err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("match\n", 250)), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "MATCH", Content: true})
	if err != nil || len(r.Hits) != 200 || !r.Limited {
		t.Fatalf("search limit: count=%d limited=%v err=%v", len(r.Hits), r.Limited, err)
	}
}

func TestFilesSearchInputAndResultNavigation(t *testing.T) {
	a := filesWorkspaceFixture()
	fake := &fakeFilesRPC{execRes: okExec(`{"hits":[{"path":"/srv/workspace/main.go","name":"main.go","line":4,"snippet":"hello workspace"}]}`)}
	a.files.rpc = fake
	posted := make(chan func(), 1)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1280, 800)
	if err := tt.Click("files search mode"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("files search"); err != nil {
		t.Fatal(err)
	}
	tt.Type("workspace")
	tt.Key(0, ui.KeyEnter)
	select {
	case fn := <-posted:
		var op filesOperation
		if err := json.Unmarshal(fake.execSpecs[0].Input, &op); err != nil {
			t.Fatal(err)
		}
		if op.Op != "search" || !op.Content || op.Query != "workspace" || fake.execSpecs[0].On != "dev-box" {
			t.Fatalf("search request %+v", op)
		}
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("search did not complete")
	}
	tt.Frame()
	if !tt.HasText("main.go:4") {
		t.Fatalf("missing search result: %q", tt.Texts())
	}
	if err := tt.Click("next file result"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.selected != 0 || a.files.workspace.jumpLine != 0 {
		t.Fatal("result did not select editor line")
	}
	if err := tt.Click("files search"); err != nil {
		t.Fatal(err)
	}
	tt.Type("more")
	if a.files.workspace.searched || len(a.files.workspace.hits) != 0 {
		t.Fatal("query edit kept stale results")
	}
}

func TestFilesDiscardAndResetProtectDraft(t *testing.T) {
	a := filesWorkspaceFixture()
	w := &a.files.workspace
	w.document.text = "draft"
	a.resetFiles()
	if w.next == nil || !w.dirty() || a.files.req.target.root == "" {
		t.Fatal("reset silently lost draft")
	}
	w.next = nil
	a.beginFilesRequest(a.files.req.target, "/srv/workspace/internal", "")
	a.discardFilesDocument()
	if w.dirty() || a.files.req.dir != "/srv/workspace/internal" {
		t.Fatal("discard did not navigate")
	}
}
