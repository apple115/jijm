package app

import (
	"context"
	"fmt"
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
	// listPathDir probes with a silent test -d before every listing.
	if len(spec.Argv) == 3 && spec.Argv[0] == "test" && spec.Argv[1] == "-d" {
		return okExec(""), nil
	}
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
	want := []pathEntry{{Name: "web", Dir: true}, {Name: "README.md"}}
	if !slices.Equal(data.entries, want) {
		t.Fatalf("entries = %+v, want %+v", data.entries, want)
	}
	// A silent directory probe runs first; the plain listing finds the
	// entries and a followed one classifies symlinks to directories, which
	// ls -p leaves unmarked.
	if len(fake.execSpecs) != 3 {
		t.Fatalf("exec calls = %d, want probe and two listings", len(fake.execSpecs))
	}
	for i, spec := range fake.execSpecs {
		if spec.On != "box" {
			t.Fatalf("spec = %+v", spec)
		}
		if i == 0 {
			if !slices.Equal(spec.Argv, []string{"test", "-d", "/srv/app"}) {
				t.Fatalf("probe argv = %q", spec.Argv)
			}
			continue
		}
		if !slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/app"}) &&
			!slices.Equal(spec.Argv, []string{"ls", "-1ApL", "--", "/srv/app"}) {
			t.Fatalf("argv = %q", spec.Argv)
		}
	}
}

func TestFilesSizeLabelFollowsTheDesignSteps(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{2150, "2.1K"},
		{6144, "6.0K"},
		{9625, "9.4K"},
		{18944, "18.5K"},
		{131072, "128K"},
		{2 << 20, "2.0M"},
		{3 << 30, "3.0G"},
	} {
		if got := filesSizeLabel(tc.size); got != tc.want {
			t.Errorf("filesSizeLabel(%d) = %q, want %q", tc.size, got, tc.want)
		}
	}
}

func TestFetchFilesReadsThroughTargetExec(t *testing.T) {
	fake := &fakeFilesRPC{execRes: okExec(`{"text":"package main\n","size":13,"revision":"v1"}`)}
	req := filesRequest{
		target: filesTarget{key: "run:1", on: "box", root: "/srv/app"},
		file:   "/srv/app/main.go",
	}

	data := fetchFiles(context.Background(), fake, req)
	if data.err != "" {
		t.Fatalf("err = %q", data.err)
	}
	if fake.reads != 0 || len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "box" || !strings.Contains(string(fake.execSpecs[0].Input), `/srv/app/main.go`) {
		t.Fatalf("read = %d, exec = %+v", fake.reads, fake.execSpecs)
	}
	if data.text != "package main\n" || data.size != len("package main\n") {
		t.Fatalf("data = %+v", data)
	}
	if data.binary || data.truncated {
		t.Fatalf("data = %+v", data)
	}
}

func TestFetchFilesKeepsReadError(t *testing.T) {
	fake := &fakeFilesRPC{execErr: context.DeadlineExceeded}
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

func TestToolRailSwitchesAndRendersGit(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.git.open = true
	a.git.data = gitData{Status: git.Status{Branch: "main"}}

	tt := ui.NewTester(a.View, 1400, 800)
	if !tt.HasText("rail changes") || !tt.HasText("rail files") {
		t.Fatalf("rail entries missing: %q", tt.Texts())
	}
	if !tt.HasText("main") {
		t.Fatalf("git content missing: %q", tt.Texts())
	}
	if err := tt.Click("rail files"); err != nil {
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
	// One click chooses a row; it does not act on it.
	if err := tt.Click("path entry README.md"); err != nil {
		t.Fatal(err)
	}
	rows := a.filesRows()
	if a.files.req.file != "" {
		t.Fatalf("one click opened the file: %+v", a.files.req)
	}
	if a.files.selected < 0 || a.files.selected >= len(rows) || rows[a.files.selected].name != "README.md" {
		t.Fatalf("click chose %d (%+v), want README.md", a.files.selected, rows)
	}
	// A second click is a double click, which opens the file.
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

// filesPanelApp is the Files tab bound to /srv/app with the given
// listing, rendered in a window tall enough for about thirty rows.
func filesPanelApp(entries []pathEntry) *App {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.files.req = filesRequest{
		target: filesTarget{key: "run:1", root: "/srv/app"},
		dir:    "/srv/app",
	}
	a.files.data = filesData{dir: "/srv/app", entries: entries}
	return a
}

func fakeEntries(n int) []pathEntry {
	entries := make([]pathEntry, n)
	for i := range entries {
		// Every other entry is a directory; the names sort as listed.
		entries[i] = pathEntry{Name: fmt.Sprintf("entry-%05d", i), Dir: i%2 == 0}
	}
	return entries
}

// A directory of ten thousand entries must build only the rows in view,
// and its rows are keyed by their paths.
func TestFilesPanelVirtualizesALargeDirectory(t *testing.T) {
	a := filesPanelApp(fakeEntries(10000))
	tt := ui.NewTester(a.View, 1100, 720)
	if a.files.builtRows == 0 {
		t.Fatal("the list built no rows")
	}
	if a.files.builtRows > 100 {
		t.Fatalf("built %d rows of 10000", a.files.builtRows)
	}
	if !tt.HasText("entry-00000") {
		t.Fatalf("first row missing: %q", tt.Texts())
	}
	if tt.HasText("entry-09999") {
		t.Fatalf("last row was built off screen")
	}
	if got := a.files.list.Key(0); got != "/srv/app/entry-00000" {
		t.Fatalf("key(0) = %v", got)
	}
	// Rows are the folders, the caption heading the files, then the files.
	if got := a.files.list.Key(5000); got != "/srv/app\x00caption" {
		t.Fatalf("key(5000) = %v, want the files caption", got)
	}
	if got := a.files.list.Key(10000); got != "/srv/app/entry-09999" {
		t.Fatalf("key(10000) = %v", got)
	}
	first, last := a.files.list.Visible()
	if first != 0 || last < 1 || last > 100 {
		t.Fatalf("visible %d to %d", first, last)
	}
}

// Scrolling far keeps building bounded rows, the same keys, and the
// choice on its item.
func TestFilesPanelKeepsKeysAndChoiceWhileScrolling(t *testing.T) {
	a := filesPanelApp(fakeEntries(10000))
	tt := ui.NewTester(a.View, 1100, 720)
	// entry-05000 is a folder, so it sits in the folders above the caption.
	a.files.selected = 2500
	tt.Frame()
	if a.files.selected != 2500 {
		t.Fatalf("selected = %d", a.files.selected)
	}
	a.files.list.ScrollTo(2500, ui.Start)
	tt.Frame()
	if a.files.builtRows > 100 {
		t.Fatalf("built %d rows after scrolling", a.files.builtRows)
	}
	if !tt.HasText("entry-05000") {
		t.Fatalf("scrolled row missing: %q", tt.Texts())
	}
	first, last := a.files.list.Visible()
	if first > 2500 || last < 2500 {
		t.Fatalf("visible %d to %d does not hold row 2500", first, last)
	}
	if got := a.files.list.Key(2500); got != "/srv/app/entry-05000" {
		t.Fatalf("key after scrolling = %v", got)
	}
	if a.files.selected != 2500 {
		t.Fatalf("choice moved to %d while scrolling", a.files.selected)
	}
}

// The rows are joined once per listing, not on every frame, and a new
// listing replaces them.
func TestFilesRowsAreCachedUntilTheListingChanges(t *testing.T) {
	a := filesPanelApp([]pathEntry{{Name: "a"}, {Name: "b", Dir: true}})
	first := a.filesRows()
	if len(first) != 3 || first[0].name != "b" || !first[1].caption || first[2].name != "a" {
		t.Fatalf("rows = %+v", first)
	}
	first[2].name = "mutated"
	again := a.filesRows()
	if len(again) != 3 || !again[1].caption || again[2].name != "mutated" {
		t.Fatalf("rows rebuilt: %+v", again)
	}

	a.files.seq++
	a.applyFilesResult(a.files.seq, filesData{
		dir:     "/srv/app",
		entries: []pathEntry{{Name: "c"}},
	})
	if got := a.filesRows(); len(got) != 1 || got[0].name != "c" {
		t.Fatalf("stale rows: %+v", got)
	}
}

// Enter on the chosen directory enters it, and Enter on ".." goes back up.
func TestFilesPanelEntersDirectoriesByKeyboardAndDoubleClick(t *testing.T) {
	a := filesPanelApp([]pathEntry{{Name: "README.md"}, {Name: "web", Dir: true}})
	tt := ui.NewTester(a.View, 1100, 720)

	if err := tt.Click("path entry web"); err != nil {
		t.Fatal(err)
	}
	if a.files.req.dir != "/srv/app" {
		t.Fatalf("click acted at once: %+v", a.files.req)
	}
	tt.Key(0, ui.KeyEnter)
	if a.files.req.dir != "/srv/app/web" || a.files.req.file != "" {
		t.Fatalf("Enter on a directory: %+v", a.files.req)
	}

	// A listing with a parent row opens on double click.
	a = filesPanelApp(nil)
	a.files.req.dir = "/srv/app/web"
	a.files.data = filesData{dir: "/srv/app/web"}
	tt = ui.NewTester(a.View, 1100, 720)
	for range 2 {
		if err := tt.Click("path entry .."); err != nil {
			t.Fatal(err)
		}
	}
	if a.files.req.dir != "/srv/app" {
		t.Fatalf("double click on ..: %+v", a.files.req)
	}
}

// The empty listing and a failed one keep their own states.
func TestFilesPanelShowsEmptyAndErrorStates(t *testing.T) {
	a := filesPanelApp(nil)
	tt := ui.NewTester(a.View, 1100, 720)
	if a.files.builtRows != 0 {
		t.Fatalf("empty directory built %d rows", a.files.builtRows)
	}
	if tt.HasText("entry-") {
		t.Fatalf("empty directory shows rows: %q", tt.Texts())
	}

	a = filesPanelApp(nil)
	a.files.data.err = "permission denied"
	tt = ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("permission denied") {
		t.Fatalf("error missing: %q", tt.Texts())
	}
	if !tt.HasText("retry files") {
		t.Fatalf("retry missing: %q", tt.Texts())
	}
}
