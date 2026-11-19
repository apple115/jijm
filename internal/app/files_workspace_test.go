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
	"jijm/internal/host"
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
	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "世界"})
	if err != nil || len(r.Hits) != 2 || r.Hits[0].Line != 2 || r.Skipped < 3 {
		t.Fatalf("content search: %+v %v", r, err)
	}
	for _, hit := range r.Hits {
		if strings.Contains(hit.Path, "node_modules") {
			t.Fatal("ignored directory searched")
		}
	}
}

// One query must serve both expectations: a file whose name matches and a
// file whose contents match come back from the same search.
func TestFilesSearchMatchesNamesAndContentsTogether(t *testing.T) {
	client, target, _ := filesTempFixture(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(target.root, "needle-name.txt"), []byte("nothing here\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target.root, "haystack.txt"), []byte("first\nneedle body\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	named, content := false, false
	for _, hit := range r.Hits {
		switch filepath.Base(hit.Name) {
		case "needle-name.txt":
			if hit.Line != 0 {
				t.Fatalf("name hit carries a line: %+v", hit)
			}
			named = true
		case "haystack.txt":
			if hit.Line == 2 && strings.Contains(hit.Snippet, "needle") {
				content = true
			}
		}
	}
	if !named || !content || len(r.Hits) != 2 {
		t.Fatalf("one query did not return name and content hits: %+v", r.Hits)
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
	a.applyFilesSave(doc, host.FilesSaveResult{}, errors.New("external conflict"))
	if !w.dirty() || w.saveErr == "" || w.next == nil {
		t.Fatal("failed save lost draft or navigation")
	}
	w.saving = true
	a.applyFilesSave(doc, host.FilesSaveResult{Revision: "rev-2"}, nil)
	if a.files.req.target != target || w.dirty() {
		t.Fatal("successful save did not continue navigation")
	}
	w.document = filesDocument{target: target, path: "/different/new", text: "new", original: "new", revision: "new-rev"}
	w.saving = true
	a.applyFilesSave(doc, host.FilesSaveResult{Revision: "late-reply"}, nil)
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
	if w.searching || w.searched || w.jumpLine != 4 || w.jumpPath != a.files.req.file {
		t.Fatal("result navigation failed")
	}
	start, end := filesLineSelection("你\n世界\n", 2)
	if start != 2 || end != 4 {
		t.Fatalf("unicode line selection %d %d", start, end)
	}
}

// The directory page is one full-width listing at every inspector width,
// with no navigation column beside it. The rows carry the artboard's dim
// kind labels and the parent row names itself.
func TestFilesDirectoryPageFillsThePanelWithoutASideColumn(t *testing.T) {
	for _, width := range []float32{640, 320} {
		a := filesWorkspaceFixture()
		a.inspector.width = width
		a.files.req = filesRequest{target: a.files.req.target, dir: "/srv/workspace/internal"}
		a.files.workspace.document = filesDocument{}
		a.files.data = filesData{dir: "/srv/workspace/internal", entries: []pathEntry{
			{Name: "app", Dir: true},
			{Name: "main.go"},
			{Name: "README"},
		}}
		tt := ui.NewTester(a.View, 1280, 800)
		tt.Frame()
		if tt.HasText("files navigation") {
			t.Fatalf("width %v has a navigation column: %q", width, tt.Texts())
		}
		dir, ok := tt.Find("files directory")
		if !ok {
			t.Fatalf("width %v: no directory page: %q", width, tt.Texts())
		}
		ws, ok := tt.Find("files workspace")
		if !ok {
			t.Fatalf("width %v: no workspace: %q", width, tt.Texts())
		}
		if int(dir.X) != int(ws.X) || int(dir.W) != int(ws.W) {
			t.Fatalf("width %v: directory does not fill the panel: dir=%+v workspace=%+v", width, dir, ws)
		}
		for _, want := range []string{"path entry ..", "path entry app", "path entry main.go", "0 B"} {
			if !tt.HasText(want) {
				t.Fatalf("width %v: missing %q in %q", width, want, tt.Texts())
			}
		}
		if _, ok := tt.Find("files section caption"); !ok {
			t.Fatalf("width %v: the files caption is missing: %q", width, tt.Texts())
		}
	}
}

// An editable document takes the whole panel at every width: the narrow
// read-only gate existed only because the split shrank the editor.
func TestFilesEditableDocumentFillsThePanelAtEveryWidth(t *testing.T) {
	for _, width := range []float32{640, 320} {
		a := filesWorkspaceFixture()
		a.inspector.width = width
		tt := ui.NewTester(a.View, 1280, 800)
		tt.Frame()
		if !tt.HasText("files editor") {
			t.Fatalf("width %v: no editor: %q", width, tt.Texts())
		}
		if tt.HasText("files preview") {
			t.Fatalf("width %v: editable document fell back to a read-only preview", width)
		}
		ws, ok := tt.Find("files workspace")
		if !ok {
			t.Fatalf("width %v: no workspace", width)
		}
		ed, ok := tt.Find("files editor")
		if !ok || int(ed.X) != int(ws.X) || int(ed.W) != int(ws.W) {
			t.Fatalf("width %v: editor does not fill the panel: editor=%+v workspace=%+v", width, ed, ws)
		}
		if err := tt.Click("files editor"); err != nil {
			t.Fatal(err)
		}
		tt.Type("// draft\n")
		tt.Frame()
		if !a.files.workspace.dirty() || !tt.HasText("files unsaved") {
			t.Fatalf("width %v: editing did not mark unsaved: %q", width, tt.Texts())
		}
	}
}

// Opening a file from the directory swaps the page for the full-width
// editor, editable even in a narrow panel.
func TestFilesOpeningAFileShowsTheFullWidthEditor(t *testing.T) {
	a := filesPanelApp([]pathEntry{{Name: "main.go"}})
	a.inspector.width = 320
	fake := &fakeFilesRPC{execRes: okExec(`{"text":"package main\n","revision":"rev-1"}`)}
	a.files.rpc = fake
	posted := make(chan func(), 1)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1280, 800)
	for range 2 {
		if err := tt.Click("path entry main.go"); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("file read did not complete")
	}
	tt.Frame()
	if a.files.req.file != "/srv/app/main.go" {
		t.Fatalf("file = %+v", a.files.req)
	}
	if !tt.HasText("files editor") || tt.HasText("files preview") {
		t.Fatalf("narrow file page is not the editor: %q", tt.Texts())
	}
	if err := tt.Click("files editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type("// draft\n")
	tt.Frame()
	if !a.files.workspace.dirty() {
		t.Fatal("narrow editor did not take edits")
	}
}

// A breadcrumb directory segment navigates there; from a file it returns
// to the file's directory, and the file's own segment is the active one.
func TestFilesBreadcrumbNavigatesToAncestor(t *testing.T) {
	a := filesWorkspaceFixture()
	a.files.req = filesRequest{target: a.files.req.target, file: "/srv/workspace/internal/app/main.go"}
	a.files.workspace.document = filesDocument{
		target: a.files.req.target, path: a.files.req.file,
		original: "package app\n", text: "package app\n", revision: "rev-1",
	}
	a.files.data = filesData{file: a.files.req.file, text: "package app\n", revision: "rev-1"}
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if _, ok := tt.Find("files crumb /srv/workspace/internal/app/main.go"); ok {
		t.Fatalf("the file's own segment is clickable: %q", tt.Texts())
	}
	for _, label := range []string{"files crumb /srv/workspace", "files crumb /srv/workspace/internal", "files crumb /srv/workspace/internal/app"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing crumb %q in %q", label, tt.Texts())
		}
	}
	if err := tt.Click("files crumb /srv/workspace/internal/app"); err != nil {
		t.Fatal(err)
	}
	if a.files.req.dir != "/srv/workspace/internal/app" || a.files.req.file != "" {
		t.Fatalf("crumb = %+v", a.files.req)
	}
}

// Search replaces the page with grouped results: a head per file, hits
// with line numbers and snippets, and the browse control returns to the
// directory.
func TestFilesSearchPageReplacesThePageAndReturns(t *testing.T) {
	a := filesPanelApp([]pathEntry{{Name: "main.go"}, {Name: "internal", Dir: true}})
	fake := &fakeFilesRPC{execRes: okExec(`{"hits":[
		{"path":"/srv/app/main.go","name":"main.go","line":3,"snippet":"revision := 1"},
		{"path":"/srv/app/main.go","name":"main.go","line":9,"snippet":"return revision"},
		{"path":"/srv/app/internal/a.go","name":"internal/a.go","line":2,"snippet":"revision here"}]}`)}
	a.files.rpc = fake
	posted := make(chan func(), 1)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1280, 800)
	if err := tt.Click("files search"); err != nil {
		t.Fatal(err)
	}
	tt.Type("revision")
	tt.Key(0, ui.KeyEnter)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("search did not complete")
	}
	tt.Frame()
	if tt.HasText("path entry main.go") || tt.HasText("path entry internal") {
		t.Fatalf("directory rows survive the search page: %q", tt.Texts())
	}
	for _, want := range []string{
		"搜索结果", "file result group main.go", "file result group internal/a.go",
		"file result main.go:3", "revision := 1", "revision here",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
	if got := a.files.workspace.resultRow; got != -1 {
		t.Fatalf("search started with row %d chosen", got)
	}
	if err := tt.Click("files browse"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("files search page") {
		t.Fatalf("browse control kept the search page: %q", tt.Texts())
	}
	if !tt.HasText("path entry main.go") || !tt.HasText("path entry internal") {
		t.Fatalf("browse control did not return to the directory: %q", tt.Texts())
	}
}

// A search begun from a file returns to that file's directory, not to the
// file page, when the browse control is used.
func TestFilesSearchBrowseFromAFileReturnsToItsDirectory(t *testing.T) {
	a := filesWorkspaceFixture()
	a.files.workspace.hits = []filesHit{{Path: "/srv/workspace/main.go", Name: "main.go", Line: 2, Snippet: "main"}}
	a.files.workspace.searched = true
	a.files.workspace.query = "main"
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if err := tt.Click("files browse"); err != nil {
		t.Fatal(err)
	}
	if a.files.workspace.searched || a.files.req.file != "" || a.files.req.dir != "/srv/workspace" {
		t.Fatalf("browse from a file = %+v searched=%v", a.files.req, a.files.workspace.searched)
	}
}

// Group heads are the list's headers: a click or the keys never choose
// them, and Down steps over one to the next hit.
func TestFilesSearchGroupHeadersAreNotSelectable(t *testing.T) {
	a := filesWorkspaceFixture()
	a.files.workspace.hits = []filesHit{
		{Path: "/srv/workspace/a.go", Name: "a.go", Line: 2, Snippet: "one"},
		{Path: "/srv/workspace/a.go", Name: "a.go", Line: 5, Snippet: "two"},
		{Path: "/srv/workspace/b.go", Name: "b.go", Line: 3, Snippet: "three"},
	}
	a.files.workspace.searched = true
	a.files.workspace.query = "one"
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	head, ok := tt.Find("file result group a.go")
	if !ok {
		t.Fatalf("group head missing: %q", tt.Texts())
	}
	if err := tt.Click("file result a.go:5"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.resultRow != 2 || a.files.workspace.selected != 1 {
		t.Fatalf("hit click: row=%d hit=%d", a.files.workspace.resultRow, a.files.workspace.selected)
	}
	// Rows: head a, hit 0, hit 1, head b, hit 2. Down skips head b.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if a.files.workspace.resultRow != 4 || a.files.workspace.selected != 2 {
		t.Fatalf("Down chose the head instead of the next hit: row=%d hit=%d",
			a.files.workspace.resultRow, a.files.workspace.selected)
	}
	// A click on a head changes nothing.
	tt.ClickAt(head.X+head.W/2, head.Y+head.H/2)
	tt.Frame()
	if a.files.workspace.resultRow != 4 || a.files.workspace.selected != 2 {
		t.Fatalf("group head was chosen: row=%d hit=%d", a.files.workspace.resultRow, a.files.workspace.selected)
	}
}

// The matched text in a snippet is tinted, and the text around it is not.
func TestFilesSnippetSpansTintEveryMatch(t *testing.T) {
	theme := ui.DarkTheme()
	pattern := filesMatchPattern("revision")
	spans := filesSnippetSpans(theme, "revision := REVISION + 1", pattern)
	var tinted []string
	for _, span := range spans {
		if span.Background.A != 0 {
			tinted = append(tinted, span.Text)
		}
	}
	if len(tinted) != 2 || tinted[0] != "revision" || tinted[1] != "REVISION" {
		t.Fatalf("tinted spans = %q", tinted)
	}
	if got := filesSnippetSpans(theme, "nothing here", pattern); len(got) != 1 || got[0].Background.A != 0 {
		t.Fatalf("unmatched snippet = %+v", got)
	}
}

// Cmd-F reaches the search field on the directory and from the editor.
func TestFilesCmdFFocusesSearchOnEveryPage(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		a := filesPanelApp([]pathEntry{{Name: "main.go"}})
		tt := ui.NewTester(a.View, 1280, 800)
		if err := tt.Click("path entry main.go"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyF)
		tt.Frame()
		tt.Type("needle")
		tt.Frame()
		if a.files.workspace.query != "needle" {
			t.Fatalf("query = %q", a.files.workspace.query)
		}
	})
	t.Run("file", func(t *testing.T) {
		a := filesWorkspaceFixture()
		tt := ui.NewTester(a.View, 1280, 800)
		if err := tt.Click("files editor"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyF)
		tt.Frame()
		tt.Type("needle")
		tt.Frame()
		if a.files.workspace.query != "needle" {
			t.Fatalf("query = %q", a.files.workspace.query)
		}
	})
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
	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "search", Query: "MATCH"})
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
		if op.Op != "search" || op.Query != "workspace" || fake.execSpecs[0].On != "dev-box" {
			t.Fatalf("search request %+v", op)
		}
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("search did not complete")
	}
	tt.Frame()
	if !tt.HasText("file result group main.go") || !tt.HasText("hello workspace") {
		t.Fatalf("missing search page: %q", tt.Texts())
	}
	if err := tt.Click("next file result"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.selected != 0 || a.files.workspace.searched {
		t.Fatalf("result did not open: selected=%d searched=%v", a.files.workspace.selected, a.files.workspace.searched)
	}
	if !tt.HasText("files editor") {
		t.Fatalf("result did not show the file: %q", tt.Texts())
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
