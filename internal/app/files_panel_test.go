package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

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
		target: filesTarget{Key: "run:1", On: "box", Root: "/srv/app"},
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
		target: filesTarget{Key: "run:1", On: "box", Root: "/srv/app"},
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
		target: filesTarget{Key: "run:1", Root: "/srv/app"},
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
	if !ok || target.Key != "run:run-1" || target.On != "box" || target.Root != "/srv/run" {
		t.Fatalf("target = %+v ok=%v", target, ok)
	}

	a.selectedRun = ""
	target, ok = a.filesTarget()
	if !ok || target.Key != "project:p" || target.Root != "/srv/project" {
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
	if a.files.req.target.Key != "run:"+first.Labels["jijm.run"] ||
		a.files.req.dir != "/srv/app" {
		t.Fatalf("first target = %+v", a.files.req)
	}
	seq := a.files.seq

	a.selectRun(second.Labels["jijm.run"])
	if a.files.req.target.Key != "run:"+second.Labels["jijm.run"] ||
		a.files.req.target.On != "box" || a.files.req.dir != "/srv/other" {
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
		target: filesTarget{Key: "run:1", On: "box", Root: "/srv/app"},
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

// filesPanelApp is the Files tab bound to /srv/app with the given
// listing, rendered in a window tall enough for about thirty rows.
func filesPanelApp(entries []pathEntry) *App {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.files.req = filesRequest{
		target: filesTarget{Key: "run:1", Root: "/srv/app"},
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
