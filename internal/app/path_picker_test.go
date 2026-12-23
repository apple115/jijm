package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// pathPickerExec answers machine.exec from fn and records every call, so
// a test can see the home lookup followed by the listing.
type pathPickerExec struct {
	calls []hc.ExecSpec
	fn    func(hc.ExecSpec) (hc.ExecResult, error)
}

func (p *pathPickerExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	p.calls = append(p.calls, spec)
	return p.fn(spec)
}

func okExec(stdout string) hc.ExecResult {
	code := int32(0)
	return hc.ExecResult{Stdout: stdout, Code: &code}
}

// pickerDirTest answers the silent `test -d` probe listPathDir runs before
// every listing, like a real directory.
func pickerDirTest(spec hc.ExecSpec) (hc.ExecResult, bool) {
	if len(spec.Argv) == 3 && spec.Argv[0] == "test" && spec.Argv[1] == "-d" {
		return okExec(""), true
	}
	return hc.ExecResult{}, false
}

func TestParseDirEntriesSortsAndMarksDirectories(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		return okExec("zeta/\n.hidden/\nalpha\r\n.beta\n"), nil
	}}
	entries, err := listPathDir(context.Background(), exec, "", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []pathEntry{
		{Name: ".beta", Dir: false},
		{Name: ".hidden", Dir: true},
		{Name: "alpha", Dir: false},
		{Name: "zeta", Dir: true},
	}
	if !slices.Equal(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
}

func TestParseDirEntriesKeepsHiddenDirectoriesEnterable(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		return okExec(".config/\n"), nil
	}}
	entries, err := listPathDir(context.Background(), exec, "", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != ".config" || !entries[0].Dir {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestParseDirEntriesErrors(t *testing.T) {
	ok := int32(0)
	bad := int32(2)
	boom := errors.New("dial box")
	tests := []struct {
		name   string
		result hc.ExecResult
		err    error
		want   string
	}{
		{"transport", hc.ExecResult{}, boom, "dial box"},
		{"timeout", hc.ExecResult{TimedOut: true, Code: &ok}, nil, "超时"},
		{"no exit code", hc.ExecResult{Stdout: "a\n"}, nil, "退出码"},
		{"exit with stderr", hc.ExecResult{Code: &bad, Stderr: "denied\n"}, nil, "denied"},
		{"exit without stderr", hc.ExecResult{Code: &bad}, nil, "ls 退出 2"},
	}
	for _, tc := range tests {
		exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
			if res, ok := pickerDirTest(spec); ok {
				return res, nil
			}
			return tc.result, tc.err
		}}
		entries, err := listPathDir(context.Background(), exec, "", "/srv/app")
		if err == nil {
			t.Errorf("%s: entries %+v, want error", tc.name, entries)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q missing %q", tc.name, err, tc.want)
		}
	}
}

func TestListPathDirRunsLsOnTheTargetMachine(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.On != "box" {
			t.Errorf("on = %q, want box", spec.On)
		}
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		if !slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/app"}) &&
			!slices.Equal(spec.Argv, []string{"ls", "-1ApL", "--", "/srv/app"}) {
			t.Errorf("argv = %q", spec.Argv)
		}
		return okExec("web/\nREADME.md\n"), nil
	}}

	entries, err := listPathDir(context.Background(), exec, "box", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []pathEntry{{Name: "README.md"}, {Name: "web", Dir: true}}
	if !slices.Equal(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
	// The directory probe runs once; the plain listing finds every entry,
	// and the followed one classifies symlinks to directories.
	if len(exec.calls) != 3 {
		t.Fatalf("calls = %d, want probe plus plain and followed listings", len(exec.calls))
	}
	if res, ok := pickerDirTest(exec.calls[0]); !ok || res.Stdout != "" {
		t.Fatalf("first call = %+v, want a silent test -d probe", exec.calls[0])
	}
}

// A symlink to a directory is a directory: ls -p leaves it unmarked, so
// the followed listing decides. A broken symlink the followed listing
// hides stays visible as an unmarked entry.
func TestListPathDirFollowsSymlinksToClassifyDirectories(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		switch {
		case slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/app"}):
			return okExec("broken\nlink\nREADME.md\nrealdir/\n"), nil
		case slices.Equal(spec.Argv, []string{"ls", "-1ApL", "--", "/srv/app"}):
			// BSD ls with -L drops a link that points nowhere.
			return okExec("link/\nREADME.md\nrealdir/\n"), nil
		}
		t.Fatalf("unexpected exec %+v", spec)
		return hc.ExecResult{}, nil
	}}

	entries, err := listPathDir(context.Background(), exec, "box", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []pathEntry{
		{Name: "README.md"},
		{Name: "broken"},
		{Name: "link", Dir: true},
		{Name: "realdir", Dir: true},
	}
	if !slices.Equal(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
}

// A listing of nothing but directories cannot hold a symlink to one, so
// the second listing is skipped.
func TestListPathDirSkipsFollowingWhenEveryEntryIsADirectory(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		return okExec("docs/\ninternal/\n"), nil
	}}

	entries, err := listPathDir(context.Background(), exec, "box", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []pathEntry{{Name: "docs", Dir: true}, {Name: "internal", Dir: true}}
	if !slices.Equal(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("calls = %d, want probe and only the plain listing", len(exec.calls))
	}
}

// A followed listing that fails leaves the plain listing intact.
func TestListPathDirKeepsThePlainListingWhenFollowingFails(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		if slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/app"}) {
			return okExec("link\nREADME.md\n"), nil
		}
		return hc.ExecResult{}, errors.New("dial box")
	}}

	entries, err := listPathDir(context.Background(), exec, "box", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	want := []pathEntry{{Name: "README.md"}, {Name: "link"}}
	if !slices.Equal(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
}

// Real ls prints a regular file and exits 0, so listPathDir must refuse a
// file before trusting that output. The diagnostic ls adds the trailing
// separator that makes ls report Not a directory.
func TestListPathDirRejectsARegularFile(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		switch {
		case slices.Equal(spec.Argv, []string{"test", "-d", "/srv/main.go"}):
			return exitResult(1, "", ""), nil
		case slices.Equal(spec.Argv, []string{"ls", "-1Ap", "--", "/srv/main.go/"}):
			return exitResult(1, "", "ls: /srv/main.go/: Not a directory"), nil
		}
		t.Fatalf("unexpected exec %+v", spec)
		return hc.ExecResult{}, nil
	}}

	entries, err := listPathDir(context.Background(), exec, "box", "/srv/main.go")
	if entries != nil || err == nil || !strings.Contains(err.Error(), "路径不是目录") {
		t.Fatalf("entries=%+v err=%v, want 路径不是目录", entries, err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("calls = %+v, want the probe and one diagnostic ls", exec.calls)
	}
}

// A directory lists as before; missing and permission failures keep their
// precise messages instead of becoming "路径不是目录".
func TestListPathDirKeepsDirectoryMissingAndPermission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		testOK bool
		ls     hc.ExecResult
		want   string
		calls  int
	}{
		{"directory", "/srv/app", true, okExec("web/\nREADME.md\n"), "", 3},
		{"missing", "/srv/gone", false, exitResult(2, "", "ls: /srv/gone/: No such file or directory"), "路径不存在", 2},
		{"permission", "/srv/locked", true, exitResult(2, "", "ls: /srv/locked: Permission denied"), "没有访问权限", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
				if slices.Equal(spec.Argv, []string{"test", "-d", tc.path}) {
					if tc.testOK {
						return okExec(""), nil
					}
					return exitResult(1, "", ""), nil
				}
				if spec.Argv[0] == "ls" {
					return tc.ls, nil
				}
				t.Fatalf("unexpected exec %+v", spec)
				return hc.ExecResult{}, nil
			}}

			entries, err := listPathDir(context.Background(), exec, "box", tc.path)
			if tc.want == "" {
				want := []pathEntry{{Name: "README.md"}, {Name: "web", Dir: true}}
				if err != nil || !slices.Equal(entries, want) {
					t.Fatalf("entries=%+v err=%v", entries, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want %q", err, tc.want)
			}
			if len(exec.calls) != tc.calls {
				t.Fatalf("calls = %+v, want %d", exec.calls, tc.calls)
			}
			if !tc.testOK {
				if got := exec.calls[1].Argv; !slices.Equal(got, []string{"ls", "-1Ap", "--", tc.path + "/"}) {
					t.Fatalf("diagnostic argv = %q, want a trailing separator", got)
				}
			}
		})
	}
}

// A probe that exits 0 but prints something is not a plain directory test,
// so its answer cannot be trusted.
func TestListPathDirRejectsUnverifiableProbe(t *testing.T) {
	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		return okExec("main.go\n"), nil
	}}

	entries, err := listPathDir(context.Background(), exec, "", "/srv/main.go")
	if entries != nil || err == nil || !strings.Contains(err.Error(), "无法确认路径是目录") {
		t.Fatalf("entries=%+v err=%v", entries, err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("calls = %+v, want no listing after a failed probe", exec.calls)
	}
}

// pickerOpenPath must not return a regular file as the picker's directory;
// the existing home fallback still applies, so the file itself is never a
// confirmable cwd.
func TestPickerOpenPathDoesNotAcceptARegularFile(t *testing.T) {
	const home = "/home/box"
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line == remoteHomeLine {
			return okExec(home + "\n"), nil
		}
		if len(spec.Argv) == 3 && spec.Argv[0] == "test" {
			if spec.Argv[2] == home {
				return okExec(""), nil
			}
			return exitResult(1, "", ""), nil
		}
		if spec.Argv[len(spec.Argv)-1] == home {
			return okExec("work/\n"), nil
		}
		return exitResult(1, "", "ls: "+spec.Argv[len(spec.Argv)-1]+": Not a directory"), nil
	}}

	path, entries, err := pickerOpenPath(context.Background(), exec, "box", "/srv/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if path != home {
		t.Fatalf("start = %q, want the home fallback, not the file", path)
	}
	if !slices.Equal(entries, []pathEntry{{Name: "work", Dir: true}}) {
		t.Fatalf("entries = %+v", entries)
	}
}

// A directory reached through a symlink is entered like any other; the
// listing classifies it as a directory before the picker sees it.
func TestPathPickerEntersASymlinkedDirectory(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if res, ok := pickerDirTest(spec); ok {
			return res, nil
		}
		if slices.Equal(spec.Argv, []string{"ls", "-1ApL", "--", "/srv/app"}) {
			return okExec("link/\nREADME.md\n"), nil
		}
		return okExec("link\nREADME.md\n"), nil
	}}
	entries, err := listPathDir(context.Background(), exec, "box", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	a := pathPickerApp(entries)
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("path entry link"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if a.pathPicker.path != "/srv/app/link" {
		t.Fatalf("entered %q, want /srv/app/link", a.pathPicker.path)
	}
}

func TestPickerStartPathKeepsAnAbsoluteFieldValue(t *testing.T) {
	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		t.Fatal("exec must not run for an absolute field value")
		return hc.ExecResult{}, nil
	}}

	got, err := pickerStartPath(context.Background(), exec, "box", " /srv/app/ ")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/srv/app" {
		t.Fatalf("start = %q, want /srv/app", got)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("calls = %d", len(exec.calls))
	}
}

func TestPickerStartPathRejectsARelativeFieldValue(t *testing.T) {
	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		t.Fatal("exec must not run for a relative field value")
		return hc.ExecResult{}, nil
	}}

	for _, value := range []string{"relative", ".", "~/work"} {
		if got, err := pickerStartPath(context.Background(), exec, "", value); err == nil {
			t.Errorf("%q: start %q, want error", value, got)
		}
	}
	if len(exec.calls) != 0 {
		t.Fatalf("calls = %d", len(exec.calls))
	}
}

func TestPickerStartPathFallsBackToTheLocalHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		t.Fatal("local home must not use machine.exec")
		return hc.ExecResult{}, nil
	}}

	got, err := pickerStartPath(context.Background(), exec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if got != home {
		t.Fatalf("start = %q, want %q", got, home)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("calls = %d", len(exec.calls))
	}
}

func TestPickerStartPathAsksTheRemoteForItsHome(t *testing.T) {
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		return okExec("/home/box\n"), nil
	}}

	got, err := pickerStartPath(context.Background(), exec, "box", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/box" {
		t.Fatalf("start = %q, want /home/box", got)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("calls = %d", len(exec.calls))
	}
	spec := exec.calls[0]
	if spec.On != "box" || spec.Line != remoteHomeLine || len(spec.Argv) != 0 {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestPickerStartPathReportsARemoteHomeFailure(t *testing.T) {
	bad := int32(1)
	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		return hc.ExecResult{Code: &bad, Stderr: "no home"}, nil
	}}

	if got, err := pickerStartPath(context.Background(), exec, "box", ""); err == nil {
		t.Fatalf("start %q, want error", got)
	}
}

func TestPickerMachineFollowsTheForm(t *testing.T) {
	tests := map[string]string{
		"":        "",
		"  ":      "",
		"local":   "",
		" box ":   "box",
		"gpu-one": "gpu-one",
	}
	for in, want := range tests {
		if got := pathPickerOn(in); got != want {
			t.Errorf("pathPickerOn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickerOpenPathFallsBackToTheRemoteHomeOnce(t *testing.T) {
	bad := int32(2)
	var calls []hc.ExecSpec
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		calls = append(calls, spec)
		if spec.Line == remoteHomeLine {
			return okExec("/home/box\n"), nil
		}
		if len(spec.Argv) == 3 && spec.Argv[0] == "test" {
			if spec.Argv[2] == "/srv/gone" {
				code := int32(1)
				return hc.ExecResult{Code: &code}, nil
			}
			return okExec(""), nil
		}
		switch spec.Argv[len(spec.Argv)-1] {
		case "/srv/gone/":
			return hc.ExecResult{Code: &bad, Stderr: "no such directory"}, nil
		case "/home/box":
			return okExec("work/\n"), nil
		}
		t.Fatalf("unexpected exec %+v", spec)
		return hc.ExecResult{}, nil
	}}

	path, entries, err := pickerOpenPath(context.Background(), exec, "box", "/srv/gone")
	if err != nil {
		t.Fatal(err)
	}
	if path != "/home/box" {
		t.Fatalf("start = %q, want /home/box", path)
	}
	if !slices.Equal(entries, []pathEntry{{Name: "work", Dir: true}}) {
		t.Fatalf("entries = %+v", entries)
	}
	if len(calls) != 5 {
		t.Fatalf("calls = %d, want probe, diagnostic ls, home, probe, ls", len(calls))
	}
	for _, spec := range calls {
		if spec.On != "box" {
			t.Errorf("exec on %q, want box", spec.On)
		}
	}
}

func TestPickerOpenPathReportsAFailedHomeFallback(t *testing.T) {
	bad := int32(2)
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line == remoteHomeLine {
			return okExec("/home/box\n"), nil
		}
		if len(spec.Argv) == 3 && spec.Argv[0] == "test" {
			code := int32(1)
			return hc.ExecResult{Code: &code}, nil
		}
		return hc.ExecResult{Code: &bad, Stderr: "denied"}, nil
	}}

	if path, _, err := pickerOpenPath(context.Background(), exec, "box", "/srv/gone"); err == nil {
		t.Fatalf("start %q, want error", path)
	}
	if len(exec.calls) != 5 {
		t.Fatalf("calls = %d, want probe/diagnostic for start and fallback", len(exec.calls))
	}
}

func TestPickerOpenPathReportsARemoteHomeFailure(t *testing.T) {
	bad := int32(2)
	exec := &pathPickerExec{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line == remoteHomeLine {
			return hc.ExecResult{Code: &bad, Stderr: "no home"}, nil
		}
		if len(spec.Argv) == 3 && spec.Argv[0] == "test" {
			code := int32(1)
			return hc.ExecResult{Code: &code}, nil
		}
		return hc.ExecResult{Code: &bad, Stderr: "gone"}, nil
	}}

	if path, _, err := pickerOpenPath(context.Background(), exec, "box", "/srv/gone"); err == nil {
		t.Fatalf("start %q, want error", path)
	}
}

func TestPickerMachineLabelNamesTheTarget(t *testing.T) {
	if got := pickerMachineLabel(""); got != "local" {
		t.Fatalf("local label = %q", got)
	}
	if got := pickerMachineLabel("box"); got != "box" {
		t.Fatalf("remote label = %q", got)
	}
}

func TestPathPickerShowsTheTargetMachine(t *testing.T) {
	a := New("")
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerNewWorkerCwd,
		on:    "box",
		path:  "/srv/app",
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if !tt.HasText("box") {
		t.Fatalf("missing target machine in %q", tt.Texts())
	}
}

func TestPickerEnterAndUpChangeTheCurrentPath(t *testing.T) {
	a := New("")
	a.pathPicker = pathPickerState{open: true, path: "/srv/app"}

	a.enterPathPickerDir("web")
	if a.pathPicker.path != "/srv/app/web" {
		t.Fatalf("enter path = %q", a.pathPicker.path)
	}

	a.pathPicker.path = "/srv"
	a.enterPathPickerDir(".config")
	if a.pathPicker.path != "/srv/.config" {
		t.Fatalf("hidden enter path = %q", a.pathPicker.path)
	}

	a.pathPicker.path = "/srv/app"
	a.pathPickerUp()
	if a.pathPicker.path != "/srv" {
		t.Fatalf("up path = %q", a.pathPicker.path)
	}

	a.pathPicker.path = "/"
	a.pathPickerUp()
	if a.pathPicker.path != "/" {
		t.Fatalf("root up path = %q", a.pathPicker.path)
	}
}

func TestApplyPathListingIgnoresStaleResults(t *testing.T) {
	a := New("")
	a.pathPicker = pathPickerState{open: true, seq: 4, loading: true, path: "/old"}

	entries := []pathEntry{{Name: "web", Dir: true}}
	a.applyPathListing(4, "/srv", entries, nil)
	if a.pathPicker.path != "/srv" || a.pathPicker.loading ||
		a.pathPicker.err != "" || !slices.Equal(a.pathPicker.entries, entries) {
		t.Fatalf("listing = %+v", a.pathPicker)
	}

	a.applyPathListing(3, "/stale", nil, nil)
	if a.pathPicker.path != "/srv" || !slices.Equal(a.pathPicker.entries, entries) {
		t.Fatalf("stale listing applied: %+v", a.pathPicker)
	}

	a.applyPathListing(4, "/srv/denied", nil, errors.New("permission denied"))
	if a.pathPicker.err != "permission denied" || len(a.pathPicker.entries) != 0 {
		t.Fatalf("error listing = %+v", a.pathPicker)
	}

	a.pathPicker.open = false
	a.applyPathListing(4, "/after-close", nil, nil)
	if a.pathPicker.path != "/srv/denied" {
		t.Fatalf("closed picker changed: %+v", a.pathPicker)
	}
}

func TestConfirmPathPickerWritesBackAndCloses(t *testing.T) {
	a := New("")
	a.newWorker.Cwd = "/old"
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerNewWorkerCwd,
		path:  "/srv/app",
	}
	a.confirmPathPicker()
	if a.newWorker.Cwd != "/srv/app" {
		t.Fatalf("worker cwd = %q", a.newWorker.Cwd)
	}
	if a.pathPicker.open {
		t.Fatal("picker stayed open after confirm")
	}

	a.projectForm.Path = "/old"
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerProjectPath,
		path:  "/srv/docs",
	}
	a.confirmPathPicker()
	if a.projectForm.Path != "/srv/docs" {
		t.Fatalf("project path = %q", a.projectForm.Path)
	}
	if a.pathPicker.open {
		t.Fatal("picker stayed open after confirm")
	}
}

func TestConfirmPathPickerRefusesAnUnreadablePath(t *testing.T) {
	tests := []struct {
		name  string
		state pathPickerState
	}{
		{"loading", pathPickerState{open: true, loading: true, path: "/srv"}},
		{"error", pathPickerState{open: true, err: "denied", path: "/srv"}},
		{"relative", pathPickerState{open: true, path: "srv"}},
		{"empty", pathPickerState{open: true}},
		{"closed", pathPickerState{field: pathPickerNewWorkerCwd, path: "/srv"}},
	}
	for _, tc := range tests {
		a := New("")
		a.newWorker.Cwd = "/old"
		tc.state.field = pathPickerNewWorkerCwd
		a.pathPicker = tc.state
		a.confirmPathPicker()
		if a.newWorker.Cwd != "/old" {
			t.Errorf("%s: wrote %q", tc.name, a.newWorker.Cwd)
		}
		if !a.pathPicker.open && tc.name != "closed" {
			t.Errorf("%s: picker closed", tc.name)
		}
	}
}

func TestPathPickerRendersTheDirectory(t *testing.T) {
	a := New("")
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerNewWorkerCwd,
		path:  "/srv/app",
		entries: []pathEntry{
			{Name: ".config", Dir: true},
			{Name: "README.md"},
			{Name: "web", Dir: true},
		},
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	for _, want := range []string{"/srv/app", "..", ".config", "README.md", "web"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

// pathPickerApp opens the picker at /srv/app with the given listing.
func pathPickerApp(entries []pathEntry) *App {
	a := New("")
	a.pathPicker = pathPickerState{
		open:    true,
		field:   pathPickerNewWorkerCwd,
		path:    "/srv/app",
		entries: entries,
	}
	return a
}

// A directory of ten thousand entries builds only the rows in view, keyed
// by their paths.
func TestPathPickerVirtualizesALargeDirectory(t *testing.T) {
	a := pathPickerApp(fakeEntries(10000))
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if a.pathPicker.builtRows == 0 {
		t.Fatal("the list built no rows")
	}
	if a.pathPicker.builtRows > 100 {
		t.Fatalf("built %d rows of 10000", a.pathPicker.builtRows)
	}
	if !tt.HasText("entry-00000") {
		t.Fatalf("first row missing: %q", tt.Texts())
	}
	if tt.HasText("entry-09999") {
		t.Fatal("last row was built off screen")
	}
	// Row 0 is "..", which stands for the parent; the entries follow.
	if got := a.pathPickerRows()[0].path; got != "/srv" {
		t.Fatalf("key(0) = %v", got)
	}
	if got := a.pathPickerRows()[1].path; got != "/srv/app/entry-00000" {
		t.Fatalf("key(1) = %v", got)
	}
	first, last := a.pathPicker.list.Visible()
	if first != 0 || last < 1 || last > 100 {
		t.Fatalf("visible %d to %d", first, last)
	}
}

// Scrolling the picker keeps its keys and builds bounded rows.
func TestPathPickerKeepsKeysWhileScrolling(t *testing.T) {
	a := pathPickerApp(fakeEntries(10000))
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	a.pathPicker.list.ScrollTo(5000, s.Start)
	tt.Frame()
	if a.pathPicker.builtRows > 100 {
		t.Fatalf("built %d rows after scrolling", a.pathPicker.builtRows)
	}
	if got := a.pathPickerRows()[5001].path; got != "/srv/app/entry-05000" {
		t.Fatalf("key after scrolling = %v", got)
	}
	first, last := a.pathPicker.list.Visible()
	if first > 5001 || last < 5001 {
		t.Fatalf("visible %d to %d does not hold row 5001", first, last)
	}
}

// The rows are joined once per listing, not on every frame, and a new
// listing for the same request replaces them.
func TestPathPickerRowsAreCachedUntilTheListingChanges(t *testing.T) {
	a := pathPickerApp([]pathEntry{{Name: "a"}, {Name: "b", Dir: true}})
	first := a.pathPickerRows()
	if len(first) != 3 || first[2].name != "b" {
		t.Fatalf("rows = %+v", first)
	}
	first[2].name = "mutated"
	again := a.pathPickerRows()
	if len(again) != 3 || again[2].name != "mutated" {
		t.Fatalf("rows rebuilt: %+v", again)
	}

	// applyPathListing keeps the request's seq, so it must drop the cache
	// itself.
	a.applyPathListing(a.pathPicker.seq, "/srv/app", []pathEntry{{Name: "c", Dir: true}}, nil)
	rebuilt := a.pathPickerRows()
	if len(rebuilt) != 2 || rebuilt[1].name != "c" || !rebuilt[1].dir {
		t.Fatalf("stale rows: %+v", rebuilt)
	}
}

// Enter on a directory enters it; Escape closes the picker without
// writing the field.
func TestPathPickerEntersAndCancels(t *testing.T) {
	a := pathPickerApp([]pathEntry{
		{Name: "README.md"},
		{Name: "web", Dir: true},
	})
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	// The click that opens a modal is not the one it takes: let the
	// frame that opened it settle before clicking a row.
	tt.Frame()
	if err := tt.Click("path entry web"); err != nil {
		t.Fatal(err)
	}
	if a.pathPicker.path != "/srv/app" {
		t.Fatalf("click acted at once: %+v", a.pathPicker)
	}
	tt.Key(0, ui.KeyEnter)
	if a.pathPicker.path != "/srv/app/web" {
		t.Fatalf("Enter on a directory: %q", a.pathPicker.path)
	}

	a = pathPickerApp([]pathEntry{{Name: "web", Dir: true}})
	a.newWorker.Cwd = "/old"
	tt = ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	if a.pathPicker.open || a.newWorker.Cwd != "/old" {
		t.Fatalf("Escape: open=%v cwd=%q", a.pathPicker.open, a.newWorker.Cwd)
	}
}

// An empty listing still offers the parent row, and the root's is muted.
func TestPathPickerEmptyListingKeepsTheParentRow(t *testing.T) {
	a := pathPickerApp(nil)
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if !tt.HasText("..") {
		t.Fatalf("parent row missing: %q", tt.Texts())
	}
	if a.pathPicker.builtRows != 1 {
		t.Fatalf("empty listing built %d rows", a.pathPicker.builtRows)
	}

	a = pathPickerApp(nil)
	a.pathPicker.path = "/"
	tt = ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("..") {
		t.Fatalf("root parent row missing: %q", tt.Texts())
	}
	if err := tt.Click("path entry .."); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if a.pathPicker.path != "/" {
		t.Fatalf("root .. entered %q", a.pathPicker.path)
	}
}

func TestPathPickerRendersTheErrorWithRetry(t *testing.T) {
	a := New("")
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerNewWorkerCwd,
		path:  "/srv/denied",
		err:   "permission denied",
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	for _, want := range []string{"/srv/denied", "permission denied"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if err := tt.Click("retry listing"); err != nil {
		t.Fatalf("retry button: %v", err)
	}
}

func TestOpenPathPickerWithoutAConnectionKeepsTheField(t *testing.T) {
	a := New("")
	a.newWorker.Cwd = "/srv/app"
	a.openPathPicker(pathPickerNewWorkerCwd, "box")
	if !a.pathPicker.open || a.pathPicker.loading {
		t.Fatalf("picker = %+v", a.pathPicker)
	}
	if a.pathPicker.path != "/srv/app" || a.pathPicker.on != "box" {
		t.Fatalf("picker = %+v", a.pathPicker)
	}
	if !strings.Contains(a.pathPicker.err, "hc") {
		t.Fatalf("err = %q", a.pathPicker.err)
	}

	a.newWorker.Cwd = "relative/path"
	a.openPathPicker(pathPickerNewWorkerCwd, "")
	if a.pathPicker.loading || a.pathPicker.path != "" ||
		!strings.Contains(a.pathPicker.err, "not absolute") {
		t.Fatalf("relative picker = %+v", a.pathPicker)
	}
}
