package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
)

// fakeFilesRPC answers the Files panel's two hc calls without a
// connection.
type fakeFilesRPC struct {
	execSpecs []hc.ExecSpec
	execRes   hc.ExecResult
	execErr   error

	reads     int
	readOn    string
	readPath  string
	readText  string
	readError error
}

func (f *fakeFilesRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.execSpecs = append(f.execSpecs, spec)
	return f.execRes, f.execErr
}

func (f *fakeFilesRPC) FileRead(_ context.Context, on, path string) (string, error) {
	f.reads++
	f.readOn, f.readPath = on, path
	return f.readText, f.readError
}

func TestFetchFilesListsOnTheTargetMachine(t *testing.T) {
	fake := &fakeFilesRPC{execRes: okExec("web/\nREADME.md\n")}
	req := filesRequest{
		target: filesTarget{key: "run:1", on: "box", root: "/srv/app"},
		dir:    "/srv/app",
	}

	data := fetchFiles(context.Background(), fake, req)
	if data.err != "" {
		t.Fatalf("err = %q", data.err)
	}
	want := []pathEntry{{Name: "README.md"}, {Name: "web", Dir: true}}
	if !slices.Equal(data.entries, want) {
		t.Fatalf("entries = %+v, want %+v", data.entries, want)
	}
	if len(fake.execSpecs) != 1 {
		t.Fatalf("exec calls = %d", len(fake.execSpecs))
	}
	spec := fake.execSpecs[0]
	if spec.On != "box" || !slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/app"}) {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestFetchFilesReadsThroughFileRead(t *testing.T) {
	fake := &fakeFilesRPC{readText: "package main\n"}
	req := filesRequest{
		target: filesTarget{key: "run:1", on: "box", root: "/srv/app"},
		file:   "/srv/app/main.go",
	}

	data := fetchFiles(context.Background(), fake, req)
	if data.err != "" {
		t.Fatalf("err = %q", data.err)
	}
	if fake.reads != 1 || fake.readOn != "box" || fake.readPath != "/srv/app/main.go" {
		t.Fatalf("read = %d on %q path %q", fake.reads, fake.readOn, fake.readPath)
	}
	if data.text != "package main\n" || data.size != len("package main\n") {
		t.Fatalf("data = %+v", data)
	}
	if data.binary || data.truncated {
		t.Fatalf("data = %+v", data)
	}
}

func TestFetchFilesKeepsReadError(t *testing.T) {
	fake := &fakeFilesRPC{readError: context.DeadlineExceeded}
	req := filesRequest{file: "/srv/app/locked"}

	data := fetchFiles(context.Background(), fake, req)
	if data.err == "" || data.file != "/srv/app/locked" {
		t.Fatalf("data = %+v", data)
	}
}

func TestPreviewFileTruncatesPastTheLimit(t *testing.T) {
	text := strings.Repeat("a", filesPreviewLimit+10)
	data := previewFile("/srv/app/big.txt", text)

	if !data.truncated {
		t.Fatal("truncated = false")
	}
	if len(data.text) != filesPreviewLimit {
		t.Fatalf("kept %d bytes, want %d", len(data.text), filesPreviewLimit)
	}
	if data.size != len(text) {
		t.Fatalf("size = %d, want %d", data.size, len(text))
	}
}

func TestPreviewFileKeepsARuneWholeAtTheBoundary(t *testing.T) {
	// The limit falls inside a two-byte rune: its bytes must not survive.
	text := strings.Repeat("a", filesPreviewLimit-1) + "é" + strings.Repeat("b", 10)
	data := previewFile("/srv/app/text.txt", text)

	if !data.truncated {
		t.Fatal("truncated = false")
	}
	if len(data.text) != filesPreviewLimit-1 {
		t.Fatalf("kept %d bytes, want %d", len(data.text), filesPreviewLimit-1)
	}
	if !utf8.ValidString(data.text) {
		t.Fatal("preview is not valid UTF-8")
	}
}

func TestPreviewFileMarksBinaryAndRendersNothing(t *testing.T) {
	data := previewFile("/srv/app/blob.bin", "abc\x00def")

	if !data.binary || data.text != "" {
		t.Fatalf("data = %+v", data)
	}
	if data.size != 7 {
		t.Fatalf("size = %d", data.size)
	}
	if got := formatBytes(2048); got != "2.0 KB" {
		t.Fatalf("formatBytes = %q", got)
	}
}

func TestFilesUpNeverLeavesTheRoot(t *testing.T) {
	tests := []struct {
		root, path string
		want       string
		ok         bool
	}{
		{"/srv/app", "/srv/app", "", false},
		{"/srv/app", "/srv/app/web", "/srv/app", true},
		{"/srv/app", "/srv/app/web/main.go", "/srv/app/web", true},
		{"/srv/app", "/srv", "", false},
		{"/srv/app", "/srv/app2", "", false},
		{"/srv/app", "/", "", false},
		{"/", "/etc", "/", true},
		{"/", "/", "", false},
	}
	for _, tc := range tests {
		got, ok := filesUpPath(tc.root, tc.path)
		if ok != tc.ok {
			t.Errorf("filesUpPath(%q, %q) ok = %v, want %v", tc.root, tc.path, ok, tc.ok)
			continue
		}
		if ok && got != tc.want {
			t.Errorf("filesUpPath(%q, %q) = %q, want %q", tc.root, tc.path, got, tc.want)
		}
	}
}

func TestFilesEnterAndUpChangeTheRequest(t *testing.T) {
	a := New("")
	a.files.req = filesRequest{
		target: filesTarget{key: "run:1", root: "/srv/app"},
		dir:    "/srv/app",
	}

	a.enterFilesDir("web")
	if a.files.req.dir != "/srv/app/web" || a.files.req.file != "" {
		t.Fatalf("enter = %+v", a.files.req)
	}

	a.enterFilesDir("..")
	if a.files.req.dir != "/srv/app" || a.files.req.file != "" {
		t.Fatalf("up = %+v", a.files.req)
	}

	before := a.files.seq
	a.filesUp() // already at the run cwd
	if a.files.seq != before || a.files.req.dir != "/srv/app" {
		t.Fatalf("root up moved: %+v seq %d", a.files.req, a.files.seq)
	}

	a.openFilesFile("README.md")
	if a.files.req.file != "/srv/app/README.md" {
		t.Fatalf("file = %+v", a.files.req)
	}
	a.filesUp()
	if a.files.req.file != "" || a.files.req.dir != "/srv/app" {
		t.Fatalf("file up = %+v", a.files.req)
	}
}

func TestFilesTargetPrefersTheSelectedRun(t *testing.T) {
	a := New("")
	a.runs = []Run{{ID: "run-1", Host: "box", Cwd: "/srv/run"}}
	a.selectedRun = "run-1"
	a.projects = []Project{{ID: "p", Machine: "local", Path: "/srv/project"}}
	a.selectedProjectID = "p"

	target, ok := a.filesTarget()
	if !ok || target.key != "run:run-1" || target.on != "box" || target.root != "/srv/run" {
		t.Fatalf("target = %+v ok=%v", target, ok)
	}

	a.selectedRun = ""
	target, ok = a.filesTarget()
	if !ok || target.key != "project:p" || target.root != "/srv/project" {
		t.Fatalf("project target = %+v ok=%v", target, ok)
	}

	a.selectedProjectID = ""
	if _, ok := a.filesTarget(); ok {
		t.Fatal("empty selection must have no target")
	}
}

func TestApplyFilesResultIgnoresStaleRequests(t *testing.T) {
	a := New("")
	a.files.seq = 2
	a.files.loading = true
	a.files.data = filesData{text: "old"}

	a.applyFilesResult(1, filesData{text: "stale"})
	if a.files.data.text != "old" || !a.files.loading {
		t.Fatalf("stale applied: %+v loading=%v", a.files.data, a.files.loading)
	}

	a.applyFilesResult(2, filesData{file: "/srv/app/a.go", text: "fresh"})
	if a.files.loading || a.files.data.text != "fresh" ||
		a.files.data.file != "/srv/app/a.go" {
		t.Fatalf("current result = %+v loading=%v", a.files.data, a.files.loading)
	}
}

func TestSyncFilesPanelReloadsOnRunSwitch(t *testing.T) {
	a := New("")
	a.git.open = true

	first := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	first.CreatedMS = 1
	second := workingTerminal("box/t8", "review", "codex", "fedcba9876543210")
	second.CreatedMS = 2
	second.Cwd = "/srv/other"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{first, second}})

	if a.selectedRun != first.Labels["jijm.run"] {
		t.Fatalf("selection = %q", a.selectedRun)
	}
	if a.files.req.target.key != "run:"+first.Labels["jijm.run"] ||
		a.files.req.dir != "/srv/app" {
		t.Fatalf("first target = %+v", a.files.req)
	}
	seq := a.files.seq

	a.selectRun(second.Labels["jijm.run"])
	if a.files.req.target.key != "run:"+second.Labels["jijm.run"] ||
		a.files.req.target.on != "box" || a.files.req.dir != "/srv/other" {
		t.Fatalf("switched target = %+v", a.files.req)
	}
	if a.files.seq <= seq {
		t.Fatalf("seq %d did not advance past %d", a.files.seq, seq)
	}
}

func TestRetryFilesRepeatsTheLastRequest(t *testing.T) {
	a := New("")
	a.files.seq = 3
	a.files.req = filesRequest{
		seq:    3,
		target: filesTarget{key: "run:1", on: "box", root: "/srv/app"},
		dir:    "/srv/app/web",
	}
	a.files.data = filesData{dir: "/srv/app/web", err: "permission denied"}
	seq := a.files.seq

	a.retryFiles()
	if a.files.seq <= seq {
		t.Fatalf("seq stayed %d", a.files.seq)
	}
	if a.files.req.dir != "/srv/app/web" || a.files.req.file != "" {
		t.Fatalf("retried request = %+v", a.files.req)
	}
	// No connection: the retry fails visibly instead of leaving the old
	// error in place.
	if !strings.Contains(a.files.data.err, "hc") {
		t.Fatalf("err = %q", a.files.data.err)
	}
}

func TestInspectorTabsSwitchAndRenderGit(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.git.open = true
	a.git.data = gitData{Status: git.Status{Branch: "main"}}

	tt := ui.NewTester(a.View, 1400, 800)
	if !tt.HasText("git tab") || !tt.HasText("files tab") {
		t.Fatalf("tabs missing: %q", tt.Texts())
	}
	if !tt.HasText("main") {
		t.Fatalf("git content missing: %q", tt.Texts())
	}
	if err := tt.Click("files tab"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorFiles {
		t.Fatalf("tab = %d", a.inspector.tab)
	}
}

func TestFilesPanelRendersAndOpensAFile(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.files.req = filesRequest{
		target: filesTarget{key: "run:1", root: "/srv/app"},
		dir:    "/srv/app",
	}
	a.files.data = filesData{dir: "/srv/app", entries: []pathEntry{
		{Name: "README.md"},
		{Name: "web", Dir: true},
	}}

	tt := ui.NewTester(a.View, 1400, 800)
	for _, want := range []string{"README.md", "web"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if err := tt.Click("path entry README.md"); err != nil {
		t.Fatal(err)
	}
	if a.files.req.file != "/srv/app/README.md" {
		t.Fatalf("file = %+v", a.files.req)
	}
}

func TestFilesPanelRendersTheEmptyTarget(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles

	tt := ui.NewTester(a.View, 1400, 800)
	if !tt.HasText("no files target") {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}
}
