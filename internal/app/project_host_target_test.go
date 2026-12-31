package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

type fakeProjectHostCaller struct {
	mu    sync.Mutex
	calls []fakeProjectHostCall
	fn    func(path string) (remote.DirListResult, error)
}

type fakeProjectHostCall struct {
	method string
	path   string
	env    string
}

func (f *fakeProjectHostCaller) Call(_ context.Context, method string, params, result any) error {
	path := ""
	env := ""
	if p, ok := params.(map[string]any); ok {
		path, _ = p["path"].(string)
		env, _ = p["env"].(string)
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeProjectHostCall{method: method, path: path, env: env})
	fn := f.fn
	f.mu.Unlock()
	if method != "dir.list" {
		return errors.New("unexpected method " + method)
	}
	res, err := fn(path)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (f *fakeProjectHostCaller) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, call := range f.calls {
		out = append(out, call.path)
	}
	return out
}

func hostDirFixture(t *testing.T, tree map[string]remote.DirListResult) *fakeProjectHostCaller {
	t.Helper()
	return &fakeProjectHostCaller{fn: func(path string) (remote.DirListResult, error) {
		res, ok := tree[path]
		if !ok {
			return remote.DirListResult{}, errors.New("No such file or directory")
		}
		if res.Path == "" {
			res.Path = path
		}
		return res, nil
	}}
}

func TestProjectHostSummaryStates(t *testing.T) {
	const localID = "bbbbbbbbbbbbbbbb"
	nameOf := func(id string) string {
		switch id {
		case "cccccccccccccccc":
			return "workspace"
		case "dddddddddddddddd":
			return "build"
		case "eeeeeeeeeeeeeeee":
			return "gone"
		}
		return ""
	}
	states := []RemoteHostState{
		{HostID: "cccccccccccccccc", Name: "workspace", Connected: true},
		{HostID: "dddddddddddddddd", Name: "build", LastError: "dial timeout"},
	}
	for _, tc := range []struct {
		name, hostID, want string
		ok                 bool
		tip                string
	}{
		{name: "local binding", hostID: localID},
		{name: "empty binding", hostID: ""},
		{name: "paired online", hostID: "cccccccccccccccc", want: "workspace · Online", ok: true},
		{name: "paired offline", hostID: "dddddddddddddddd", want: "build · Offline", ok: true, tip: "dial timeout"},
		{name: "unpaired", hostID: "eeeeeeeeeeeeeeee", want: "gone · Not paired", ok: true, tip: projectHostUnpairedModalTip},
	} {
		label, tip, ok := projectHostSummary(tc.hostID, localID, nameOf, states)
		if ok != tc.ok || label != tc.want {
			t.Errorf("%s: summary = %q, %v; want %q, %v", tc.name, label, ok, tc.want, tc.ok)
		}
		if tc.tip != "" && !strings.Contains(tip, tc.tip) {
			t.Errorf("%s: tip = %q, want it to contain %q", tc.name, tip, tc.tip)
		}
	}
}

func TestProjectTargetSummaryKeepsLocalAndMachineCopy(t *testing.T) {
	a := New("")
	a.machines = []Machine{{Name: "box", State: "connected"}}
	if got, _ := a.projectTargetSummary("", ""); got != "local · Local" {
		t.Fatalf("local summary = %q", got)
	}
	if got, _ := a.projectTargetSummary("box", ""); got != "box · Connected" {
		t.Fatalf("machine summary = %q", got)
	}
}

func TestProjectTargetOptionsCarryBothIdentities(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t,
		testRemoteHostRecord("cccccccccccccccc", "workspace"),
		testRemoteHostRecord("dddddddddddddddd", "build"))
	a.machines = []Machine{{Name: "local", Local: true}, {Name: "gpu-one"}}
	a.projects = []Project{{ID: "abcdef01", Name: "legacy", Machine: "legacy-box", Path: "/srv/legacy"}}
	a.projectForm = projectForm{Machine: "local"}

	opts := a.projectTargetOptions()
	var keys, labels []string
	for _, opt := range opts {
		keys = append(keys, opt.key)
		labels = append(labels, opt.label)
	}
	wantKeys := []string{"local", "host:dddddddddddddddd", "host:cccccccccccccccc", "machine:gpu-one", "machine:legacy-box"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("keys = %q, want %q", keys, wantKeys)
	}
	wantLabels := []string{"Local", "build", "workspace", "gpu-one", "legacy-box"}
	if !slices.Equal(labels, wantLabels) {
		t.Fatalf("labels = %q, want %q", labels, wantLabels)
	}

	for _, opt := range opts {
		if strings.HasPrefix(opt.key, "host:") && opt.machine != "" {
			t.Fatalf("host option %+v carries a machine name", opt)
		}
	}
}

func TestApplyProjectTargetMapsIdentityAndClearsPath(t *testing.T) {
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.machines = []Machine{{Name: "local", Local: true}, {Name: "gpu-one"}}
	a.projectForm = projectForm{Machine: "local", Path: "/srv/app", Name: "app"}
	a.projectPathEdit.createErr = "boom"

	a.applyProjectTarget("host:" + remoteHostTestID)
	if a.projectForm.HostID != remoteHostTestID || a.projectForm.Machine != "" {
		t.Fatalf("host choice = %+v", a.projectForm)
	}
	if a.projectForm.Path != "" || a.projectForm.Name != "" {
		t.Fatalf("a target change must clear the path and untouched name: %+v", a.projectForm)
	}
	if a.projectPathEdit.createErr != "" {
		t.Fatalf("a target change kept the old path error %q", a.projectPathEdit.createErr)
	}

	a.applyProjectTarget("machine:gpu-one")
	if a.projectForm.Machine != "gpu-one" || a.projectForm.HostID != "" {
		t.Fatalf("machine choice = %+v", a.projectForm)
	}
}

func TestCreateFormOffersPairedHost(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	openProjectSettingsForTest(a)
	a.projectCreating = true
	a.projectForm = projectForm{Machine: "local"}

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Local") {
		t.Fatalf("the create form does not offer 本机: %q", tt.Texts())
	}
	if err := tt.Click("machine"); err != nil {
		t.Fatalf("open target chooser: %v", err)
	}

	tt.KeyPress(0, ui.KeyDown)
	tt.KeyPress(0, ui.KeyEnter)
	if a.projectForm.HostID != remoteHostTestID || a.projectForm.Machine != "" {
		t.Fatalf("choosing the paired host wrote %+v", a.projectForm)
	}
}

func TestCreateProjectWithPairedHostWritesHostID(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	caller := hostDirFixture(t, map[string]remote.DirListResult{
		"/home/u/Work": {Entries: []remote.DirEntry{{Name: "src", Dir: true}}},
	})
	a.projectHost = projectHostLink{hostID: remoteHostTestID, state: projectHostLinkOnline, rpc: caller}
	a.projectsLoaded = true
	a.projectForm = projectForm{HostID: remoteHostTestID, Name: "Work", Path: "/home/u/Work"}
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }

	a.createProject()
	waitPosted(t, posted, func() bool { return !a.projectSaving && len(a.projects) == 1 })

	if got := caller.paths(); !slices.Equal(got, []string{"/home/u/Work"}) {
		t.Fatalf("dir.list paths = %q", got)
	}
	list := svc.ProjectList()
	if len(list) != 1 || list[0].HostID != remoteHostTestID || list[0].Machine != "" {
		t.Fatalf("stored project = %+v, want the paired host and no machine", list)
	}
	if a.projectForm.HostID != "" || a.projectForm.Machine != "local" {
		t.Fatalf("the form did not reset to 本机: %+v", a.projectForm)
	}
}

func TestCreateProjectPairedHostRefusesAnUnreadablePath(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	caller := &fakeProjectHostCaller{fn: func(string) (remote.DirListResult, error) {
		return remote.DirListResult{}, errors.New("permission denied")
	}}
	a.projectHost = projectHostLink{hostID: remoteHostTestID, state: projectHostLinkOnline, rpc: caller}
	a.projectsLoaded = true
	a.projectForm = projectForm{HostID: remoteHostTestID, Name: "Work", Path: "/home/u/Work"}
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }

	a.createProject()
	waitPosted(t, posted, func() bool { return !a.projectSaving })

	if !strings.Contains(a.projectPathEdit.createErr, "Invalid path") ||
		!strings.Contains(a.projectPathEdit.createErr, "permission denied") {
		t.Fatalf("create error = %q", a.projectPathEdit.createErr)
	}
	if len(a.projects) != 0 || len(svc.ProjectList()) != 0 {
		t.Fatalf("a failed host check created a project: %+v", a.projects)
	}
}

func TestSaveProjectPathKeepsTheHostBinding(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const projectID = "abcdef01"
	writeLocalProjects(t, svc, []Project{
		{ID: projectID, Name: "Work", HostID: remoteHostTestID, Path: "/home/u/old"},
	})
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	caller := hostDirFixture(t, map[string]remote.DirListResult{
		"/home/u/new": {Entries: []remote.DirEntry{{Name: "src", Dir: true}}},
	})
	a.projectHost = projectHostLink{hostID: remoteHostTestID, state: projectHostLinkOnline, rpc: caller}
	a.projects = svc.ProjectList()
	a.projectsLoaded = true
	a.projectsLoaded = true
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }

	p, _ := a.projectByID(projectID)
	a.openProjectPathEdit(p)
	if a.projectPathEdit.hostID != remoteHostTestID || a.projectForm.HostID != remoteHostTestID {
		t.Fatalf("the path editor lost the host binding: %+v", a.projectPathEdit)
	}
	a.projectForm.Path = "/home/u/new"
	a.saveProjectPath()
	waitPosted(t, posted, func() bool { return !a.projectSaving && !a.projectPathEdit.open })

	got := svc.ProjectList()[0]
	if got.HostID != remoteHostTestID || got.Machine != "" || got.Path != "/home/u/new" {
		t.Fatalf("stored project = %+v, want only the path changed", got)
	}
	if a.projectForm.Machine != "local" || a.projectForm.Path != "" || a.projectForm.HostID != "" {
		t.Fatalf("the create form was not restored: %+v", a.projectForm)
	}
}

func TestHostPathPickerListsThroughDirList(t *testing.T) {
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	caller := hostDirFixture(t, map[string]remote.DirListResult{
		"/home/u/work": {Entries: []remote.DirEntry{
			{Name: "src", Dir: true},
			{Name: "README.md", Size: 12},
		}},
		"/home/u/work/src": {Entries: []remote.DirEntry{{Name: "main.go", Size: 7}}},
	})
	a.projectHost = projectHostLink{hostID: remoteHostTestID, state: projectHostLinkOnline, rpc: caller}
	a.projectForm = projectForm{HostID: remoteHostTestID, Path: "/home/u/work"}
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }

	a.openHostPathPicker(pathPickerProjectPath, remoteHostTestID, "")
	waitPosted(t, posted, func() bool { return !a.pathPicker.loading })

	if a.pathPicker.hostID != remoteHostTestID || a.pathPicker.on != "" {
		t.Fatalf("picker = %+v", a.pathPicker)
	}
	if len(a.pathPicker.entries) != 2 || !a.pathPicker.entries[0].Dir {
		t.Fatalf("entries = %+v", a.pathPicker.entries)
	}
	if !strings.Contains(a.pathPickerSummary(), "workspace") {
		t.Fatalf("picker summary = %q, want the host name", a.pathPickerSummary())
	}

	a.enterPathPickerDir("src")
	waitPosted(t, posted, func() bool { return !a.pathPicker.loading })
	if a.pathPicker.path != "/home/u/work/src" || len(a.pathPicker.entries) != 1 {
		t.Fatalf("child listing = %q %+v", a.pathPicker.path, a.pathPicker.entries)
	}
	if got := caller.paths(); !slices.Equal(got, []string{"/home/u/work", "/home/u/work/src"}) {
		t.Fatalf("dir.list paths = %q", got)
	}

	a.confirmPathPicker()
	if a.projectForm.Path != "/home/u/work/src" {
		t.Fatalf("confirmed path = %q", a.projectForm.Path)
	}
	if len(a.pathPicker.recent) == 0 || a.pathPicker.recent[0].on != "host:"+remoteHostTestID {
		t.Fatalf("host recents = %+v, want a host identity", a.pathPicker.recent)
	}
}

// A Windows jijm-host must be browsable from a macOS client: C:\ paths
// are not filepath.IsAbs here, so navigation/confirm need env-aware checks.
func TestHostPathPickerWindowsPathsSelectable(t *testing.T) {
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "win-box"))
	caller := hostDirFixture(t, map[string]remote.DirListResult{
		`C:\Users\me\work`:      {Entries: []remote.DirEntry{{Name: "proj", Dir: true}}},
		`C:\Users\me\work\proj`: {Entries: []remote.DirEntry{{Name: "main.go", Size: 7}}},
	})
	a.projectHost = projectHostLink{hostID: remoteHostTestID, state: projectHostLinkOnline, rpc: caller}
	a.projectForm = projectForm{HostID: remoteHostTestID, Env: "windows", Path: `C:\Users\me\work`}
	a.projectCreating = true
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }

	if got, want := pickerPathChain(`C:\Users\me\work`), []string{`C:\`, `C:\Users`, `C:\Users\me`, `C:\Users\me\work`}; !slices.Equal(got, want) {
		t.Fatalf("windows chain = %q, want %q", got, want)
	}

	a.openHostPathPicker(pathPickerProjectPath, remoteHostTestID, "windows")
	waitPosted(t, posted, func() bool { return !a.pathPicker.loading })
	if a.pathPicker.path != `C:\Users\me\work` || len(a.pathPicker.entries) != 1 {
		t.Fatalf("windows listing = %q %+v", a.pathPicker.path, a.pathPicker.entries)
	}

	a.enterPathPickerDir("proj")
	waitPosted(t, posted, func() bool { return !a.pathPicker.loading })
	if a.pathPicker.path != `C:\Users\me\work\proj` {
		t.Fatalf("windows child = %q (err=%q)", a.pathPicker.path, a.pathPicker.err)
	}
	if reason := a.pathPickerConfirmReason(); reason != "" {
		t.Fatalf("windows confirm reason = %q, want selectable", reason)
	}
	a.confirmPathPicker()
	if a.projectForm.Path != `C:\Users\me\work\proj` || a.projectForm.Name != "proj" {
		t.Fatalf("confirmed = %+v, want path and name from directory", a.projectForm)
	}
	if len(a.pathPicker.recent) == 0 || a.pathPicker.recent[0].path != `C:\Users\me\work\proj` {
		t.Fatalf("windows recents = %+v, want the chosen path remembered", a.pathPicker.recent)
	}
}

func TestHostPathPickerRefusesToFallBackToHc(t *testing.T) {
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projectHost = projectHostLink{
		hostID: remoteHostTestID, state: projectHostLinkOffline, err: "dial timeout",
	}
	a.projectForm = projectForm{HostID: remoteHostTestID, Path: "/home/u/work"}
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.openHostPathPicker(pathPickerProjectPath, remoteHostTestID, "")
	waitPosted(t, posted, func() bool { return !a.pathPicker.loading })

	if a.pathPicker.err == "" || !strings.Contains(a.pathPicker.err, "Host offline") {
		t.Fatalf("offline picker error = %q", a.pathPicker.err)
	}
	if a.pathPicker.on != "" || a.pathPicker.hostID != remoteHostTestID {
		t.Fatalf("the picker fell back to an hc machine: %+v", a.pathPicker)
	}
}

func TestAppDirListListsHomeSortedAndFollowsSymlinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{"beta", "alpha"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "z.txt"), []byte("123"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "alpha"), filepath.Join(home, "linkdir")); err != nil {
		t.Fatal(err)
	}

	a := New("")
	res, err := a.Host().Files().DirList(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != home {
		t.Fatalf("empty path resolved to %q, want the home %q", res.Path, home)
	}
	var names []string
	for _, entry := range res.Entries {
		names = append(names, entry.Name)
	}
	want := []string{"alpha", "beta", "linkdir", "z.txt"}
	if !slices.Equal(names, want) {
		t.Fatalf("entries = %q, want dirs first then names %q", names, want)
	}
	if !res.Entries[2].Dir {
		t.Fatalf("a symlink to a directory is not browsable: %+v", res.Entries[2])
	}
	if res.Entries[3].Dir || res.Entries[3].Size != 3 {
		t.Fatalf("file entry = %+v, want its size", res.Entries[3])
	}

	for _, bad := range []string{"relative/dir", "/tmp/\x00x"} {
		if _, err := a.Host().Files().DirList(context.Background(), bad); !errors.Is(err, remote.ErrFileInvalid) {
			t.Fatalf("DirList(%q) error = %v, want ErrFileInvalid", bad, err)
		}
	}
}

func TestAppDirListCapsEntries(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < remote.MaxFilesListEntries+5; i++ {
		name := filepath.Join(dir, "f"+strings.Repeat("x", 4)+string(rune('a'+i%26))+string(rune('a'+i/26)))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := New("")
	res, err := a.Host().Files().DirList(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != remote.MaxFilesListEntries {
		t.Fatalf("entries = %d, want the cap %d", len(res.Entries), remote.MaxFilesListEntries)
	}
}

func TestValidateProjectPathOnHostPassesEnv(t *testing.T) {
	caller := hostDirFixture(t, map[string]remote.DirListResult{
		"/home/dev/repo": {Entries: []remote.DirEntry{{Name: "cmd", Dir: true}}},
	})
	if err := validateProjectPathOnHost(context.Background(), caller, "wsl:Ubuntu", "/home/dev/repo"); err != nil {
		t.Fatalf("validateProjectPathOnHost: %v", err)
	}
	if len(caller.calls) != 1 || caller.calls[0].env != "wsl:Ubuntu" || caller.calls[0].path != "/home/dev/repo" {
		t.Fatalf("calls = %+v, want env=wsl:Ubuntu path=/home/dev/repo", caller.calls)
	}
}

func TestPickerWindowsDriveRootNavigation(t *testing.T) {
	if got := pickerParentPath(`C:\Users\dev`); got != `C:\Users` {
		t.Fatalf("parent(C:\\Users\\dev) = %q", got)
	}
	if got := pickerParentPath(`C:\Users`); got != `C:\` {
		t.Fatalf("parent(C:\\Users) = %q", got)
	}
	if !pickerCanGoUp(`C:\`) {
		t.Fatal("pickerCanGoUp(C:\\) = false, want true so user can switch drives")
	}
	if got := pickerParentPath(`C:\`); got != `\` {
		t.Fatalf("parent(C:\\) = %q, want \\", got)
	}
	if pickerCanGoUp(`\`) {
		t.Fatal("pickerCanGoUp(\\) = true, want false at drive list root")
	}
	if got := pickerChildPath(`\`, `D:\`); got != `D:\` {
		t.Fatalf("child(\\, D:\\) = %q, want D:\\", got)
	}
	if got := pickerChildPath(`\`, `E:`); got != `E:\` {
		t.Fatalf("child(\\, E:) = %q, want E:\\", got)
	}
}
