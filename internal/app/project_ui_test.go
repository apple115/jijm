package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

func testProjects() []Project {
	return []Project{
		{ID: "abcdef01", Name: "jijm", Machine: "box", Path: "/srv/app"},
		{ID: "abcdef02", Name: "docs", Path: "/home/me/docs"},
	}
}

// gatedExec holds one machine.exec call until the test releases it, so a
// slow directory check can overlap another change to the project list.
type gatedExec struct {
	started chan struct{}
	release chan struct{}
}

func (g *gatedExec) Exec(ctx context.Context, _ hc.ExecSpec) (hc.ExecResult, error) {
	close(g.started)
	select {
	case <-g.release:
		code := int32(0)
		return hc.ExecResult{Code: &code}, nil
	case <-ctx.Done():
		return hc.ExecResult{}, ctx.Err()
	}
}

// TestCreateProjectKeepsProjectsAddedWhileTheCheckRuns is the audit case:
// the list used to be copied before the directory check, so a project a
// reconcile installed while the check ran was silently overwritten.
func TestCreateProjectKeepsProjectsAddedWhileTheCheckRuns(t *testing.T) {
	store := &fakeDocStore{version: 2, value: json.RawMessage(`{"projects":[
		{"id":"aaaaaaaa","name":"one","path":"/srv/one"}]}`)}
	exec := &gatedExec{started: make(chan struct{}), release: make(chan struct{})}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsVersion = 2
	a.projectsBaseline = cloneProjects(a.projects)
	a.projectsLoaded = true
	a.projectForm = projectForm{Machine: "local", Name: "new", Path: "/srv/new"}
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.createProject()
	select {
	case <-exec.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the path check never ran")
	}

	// Another instance adds a project; the reconcile installs it while the
	// check is still running.
	remote := append(cloneProjects(a.projects),
		Project{ID: "bbbbbbbb", Name: "two", Path: "/srv/two"})
	a.applyReloadedProjects(remote, 3)
	if len(store.sets) != 0 {
		t.Fatalf("the reconcile itself wrote the list: %+v", store.sets)
	}

	close(exec.release)
	waitPosted(t, posted, func() bool { return !a.projectSaving })

	ids := make(map[string]bool, len(a.projects))
	for _, p := range a.projects {
		ids[p.ID] = true
	}
	if !ids["aaaaaaaa"] || !ids["bbbbbbbb"] {
		t.Fatalf("saving the new project dropped an entry the other instance added: %+v",
			a.projects)
	}
	created := false
	for _, p := range a.projects {
		if p.Name == "new" && p.Path == "/srv/new" {
			created = true
		}
	}
	if !created || len(a.projects) != 3 {
		t.Fatalf("projects = %+v", a.projects)
	}
	if len(store.sets) != 1 || store.sets[0].version != 3 {
		t.Fatalf("the write must carry the reconciled version: %+v", store.sets)
	}
}

func TestSelectProjectSavesImmediatelyAndClosesTheModal(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = testProjects()
	openProjectSettingsForTest(a)

	a.selectProject("abcdef01")

	if a.selectedProjectID != "abcdef01" {
		t.Fatalf("selected = %q", a.selectedProjectID)
	}
	if a.settingsOpen && a.settingsForm.section == settingsSectionProjects {
		t.Fatal("choosing a project must leave the project page")
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "abcdef01" {
		t.Fatalf("saved project %q", got)
	}
}

func TestApplyProjectsClearsASelectionThatIsGone(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.selectedProjectID = "deadbeef"

	a.applyProjects(testProjects(), 3)

	if a.selectedProjectID != "" {
		t.Fatalf("selection = %q", a.selectedProjectID)
	}
	if a.projectsVersion != 3 {
		t.Fatalf("version = %d", a.projectsVersion)
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "" {
		t.Fatalf("stale selection was saved: %q", got)
	}
}

func TestApplyProjectsKeepsAKnownSelection(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.selectedProjectID = "abcdef01"

	a.applyProjects(testProjects(), 3)

	if a.selectedProjectID != "abcdef01" {
		t.Fatalf("selection = %q", a.selectedProjectID)
	}
}

func TestProjectMismatchMarksRunsWithoutTouchingThem(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"

	matching := Run{ID: "run1", Host: "box", Cwd: "/srv/app/sub"}
	stray := Run{ID: "run2", Host: "box", Cwd: "/srv/other"}
	if _, ok := a.projectMismatch(matching); ok {
		t.Fatal("a run inside the project is not a mismatch")
	}
	p, ok := a.projectMismatch(stray)
	if !ok || p.ID != "abcdef01" {
		t.Fatalf("mismatch = %+v %v", p, ok)
	}
	if stray.State != "" || stray.Status != "" {
		t.Fatal("a mismatch must not change the run")
	}
}

func TestProjectMismatchUsesTheRunLabel(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"

	// The project label alone is enough, even on another machine.
	if _, ok := a.projectMismatch(Run{Project: "abcdef01", Host: "gpu", Cwd: "/elsewhere"}); ok {
		t.Fatal("a run carrying the project label must not be marked")
	}
	if _, ok := a.projectMismatch(Run{Project: "abcdef02", Host: "gpu", Cwd: "/elsewhere"}); !ok {
		t.Fatal("a run outside the project must be marked")
	}
}

func TestGitTargetPrefersTheProject(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"
	a.runs = []Run{{ID: "run1", Host: "gpu", Cwd: "/srv/app/sub"}}
	a.selectedRun = "run1"

	target, ok := a.gitTarget()
	if !ok {
		t.Fatal("no git target")
	}
	if target.runID != "project:abcdef01" || target.on != "box" || target.cwd != "/srv/app" {
		t.Fatalf("target = %+v", target)
	}

	a.selectedProjectID = ""
	target, ok = a.gitTarget()
	if !ok || target.runID != "run1" || target.on != "gpu" || target.cwd != "/srv/app/sub" {
		t.Fatalf("run target = %+v ok=%v", target, ok)
	}
}

func TestNewWorkerDefaultsFromTheProject(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"
	a.runs = []Run{{ID: "run1", Cwd: "/srv/other"}}
	a.selectedRun = "run1"

	a.openNewWorker()

	if a.newWorker.Cwd != "/srv/app" || a.newWorker.On != "box" {
		t.Fatalf("form = %+v", a.newWorker)
	}
	if a.newWorker.Name == "" {
		t.Fatal("the form must still propose a name")
	}
}

func TestNewWorkerDefaultsToTheLocalMachine(t *testing.T) {
	a := New("")
	a.openNewWorker()

	if a.newWorker.On != "local" {
		t.Fatalf("host = %q, want local", a.newWorker.On)
	}
}

func TestNewWorkerTakesALocalProjectMachineAsLocal(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "abcdef03", Name: "here", Path: "/tmp/here"}}
	a.selectedProjectID = "abcdef03"

	a.openNewWorker()

	if a.newWorker.On != "local" || a.newWorker.Cwd != "/tmp/here" {
		t.Fatalf("form = %+v", a.newWorker)
	}
}

func TestWorkerMachineOptionsListKnownMachines(t *testing.T) {
	a := New("")
	a.machines = []Machine{
		{Name: "local", Local: true},
		{Name: "box"},
		{Name: "gpu"},
	}
	a.newWorker.On = "box"

	got := a.workerMachineOptions()
	want := []string{"local", "box", "gpu"}
	if !slices.Equal(got, want) {
		t.Fatalf("options = %q, want %q", got, want)
	}
}

func TestWorkerMachineOptionsHaveOnlyLocalWhenNothingIsKnown(t *testing.T) {
	a := New("")

	if got := a.workerMachineOptions(); !slices.Equal(got, []string{"local"}) {
		t.Fatalf("options = %q", got)
	}
}

func TestProjectMachineChangeClearsThePath(t *testing.T) {
	a := New("")
	a.machines = []Machine{{Name: "local", Local: true}, {Name: "gpu-one"}}
	a.projectForm = projectForm{Machine: "local", Path: "/srv/app"}
	openProjectSettingsForTest(a)

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if err := tt.Click("new project"); err != nil {
		t.Fatalf("open create form: %v", err)
	}
	if err := tt.Click("machine"); err != nil {
		t.Fatalf("open machine select: %v", err)
	}
	// local, then gpu-one, then choose the highlight.
	tt.KeyPress(0, ui.KeyDown)
	tt.KeyPress(0, ui.KeyDown)
	tt.KeyPress(0, ui.KeyEnter)

	if a.projectForm.Machine != "gpu-one" {
		t.Fatalf("machine = %q", a.projectForm.Machine)
	}
	if a.projectForm.Path != "" {
		t.Fatalf("path kept across machines: %q", a.projectForm.Path)
	}
}

func TestWorkerHostChangeClearsTheCwd(t *testing.T) {
	a := New("")
	a.machines = []Machine{{Name: "local", Local: true}, {Name: "gpu-one"}}
	a.newWorker = newWorkerForm{Kind: "claude", On: "local", Cwd: "/srv/app"}
	a.newWorkerOpen = true

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if err := tt.Click("host"); err != nil {
		t.Fatalf("open host select: %v", err)
	}
	// local, then gpu-one, then choose the highlight.
	tt.KeyPress(0, ui.KeyDown)
	tt.KeyPress(0, ui.KeyDown)
	tt.KeyPress(0, ui.KeyEnter)

	if a.newWorker.On != "gpu-one" {
		t.Fatalf("host = %q", a.newWorker.On)
	}
	if a.newWorker.Cwd != "" {
		t.Fatalf("cwd kept across machines: %q", a.newWorker.Cwd)
	}
}

func TestProjectsViewShowsNamesHostsAndPaths(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"
	openProjectSettingsForTest(a)

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	for _, want := range []string{"jijm", "box", "/srv/app", "docs", "/home/me/docs"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	// A project this device owns reads 本机's "local" label, but the row
	// gives it its own accessibility handle so it stays scoped to the
	// project instead of the composer's host label.
	if _, ok := tt.Find("project host docs"); !ok {
		t.Fatalf("the local project row lost its host label: %q", tt.Texts())
	}
}

// TestProjectModalRowNamesRemoteHost is the project page's side of the
// sidebar fix: a project bound to a paired host with no hc machine must
// name that host in its row, never "local", while a project this device
// owns still reads "local".
func TestProjectModalRowNamesRemoteHost(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projects = []Project{
		{ID: "abcdef01", Name: "Work", HostID: remoteHostTestID, Path: "/home/apple115/Work"},
		{ID: "abcdef02", Name: "jijm", Path: "/srv/jijm"},
	}
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	// At the default width the sidebar row shows the same host name; a
	// narrow sidebar keeps its copy out of the frame so these assertions
	// see the modal rows alone.
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	remoteRow, ok := tt.Find("project row Work")
	if !ok {
		t.Fatalf("the Work row is missing: %q", tt.Texts())
	}
	host, ok := tt.Find("workspace")
	if !ok || host.X < remoteRow.X || host.X+host.W > remoteRow.X+remoteRow.W ||
		host.Y < remoteRow.Y || host.Y+host.H > remoteRow.Y+remoteRow.H {
		t.Fatalf("the Work row does not name the bound host: host=%+v row=%+v texts=%q",
			host, remoteRow, tt.Texts())
	}

	localRow, ok := tt.Find("project row jijm")
	if !ok {
		t.Fatalf("the local project row is missing: %q", tt.Texts())
	}
	local, ok := tt.Find("project host jijm")
	if !ok || local.X < localRow.X || local.X+local.W > localRow.X+localRow.W ||
		local.Y < localRow.Y || local.Y+local.H > localRow.Y+localRow.H {
		t.Fatalf("the local project row does not read local: local=%+v row=%+v texts=%q",
			local, localRow, tt.Texts())
	}
}

// TestProjectModalRowFlagsUnpairedRemoteHost is the modal's side of the
// dead-binding signal: a project bound to a host that is no longer in
// hosts.json appends 未配对, while the same host name on a paired binding
// stays plain.
func TestProjectModalRowFlagsUnpairedRemoteHost(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	writeTestHost(t, svc, orphanHostTestID, "workspace")
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projects = []Project{
		{ID: "abcdef01", Name: "Work", HostID: orphanHostTestID, Path: "/home/apple115/Work"},
		{ID: "abcdef02", Name: "box", HostID: remoteHostTestID, Path: "/srv/box"},
	}
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	deadRow, ok := tt.Find("project row Work")
	if !ok {
		t.Fatalf("the Work row is missing: %q", tt.Texts())
	}
	dead, ok := tt.Find("workspace · 未配对")
	if !ok || dead.X < deadRow.X || dead.X+dead.W > deadRow.X+deadRow.W ||
		dead.Y < deadRow.Y || dead.Y+dead.H > deadRow.Y+deadRow.H {
		t.Fatalf("the unpaired Work row does not say 未配对: host=%+v row=%+v texts=%q",
			dead, deadRow, tt.Texts())
	}

	liveRow, ok := tt.Find("project row box")
	if !ok {
		t.Fatalf("the box row is missing: %q", tt.Texts())
	}
	live, ok := tt.Find("workspace")
	if !ok || live.X < liveRow.X || live.X+live.W > liveRow.X+liveRow.W ||
		live.Y < liveRow.Y || live.Y+live.H > liveRow.Y+liveRow.H {
		t.Fatalf("the paired box row does not name the host plainly: host=%+v row=%+v texts=%q",
			live, liveRow, tt.Texts())
	}
	// The sidebar's Bot card carries its own labelled copy; the modal's row
	// is the one plain text.
	deadLines := 0
	for _, text := range tt.Texts() {
		if text == "workspace · 未配对" {
			deadLines++
		}
	}
	if deadLines != 1 {
		t.Fatalf("未配对 appears %d times as a row, want once: %q", deadLines, tt.Texts())
	}
}

func TestProjectMismatchClassifiesEachRun(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef01"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("box/t7", "inside", "claude", "0123456789abcdef"),
		workingTerminal("box/t8", "outside", "claude", "fedcba9876543210"),
	}})
	// The helper terminals share the same cwd; one is moved outside.
	for i := range a.runs {
		switch a.runs[i].Title() {
		case "inside":
			a.runs[i].Cwd = "/srv/app/sub"
		case "outside":
			a.runs[i].Cwd = "/srv/other"
		}
	}

	for _, r := range a.runs {
		_, mismatch := a.projectMismatch(r)
		if want := r.Title() == "outside"; mismatch != want {
			t.Errorf("%s: mismatch = %v, want %v", r.Title(), mismatch, want)
		}
	}
}

func TestProjectPathEditPickerUsesTheProjectMachine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine string
		wantOn  string
	}{
		{"local", "", ""},
		{"local literal", "local", ""},
		{"remote", "box", "box"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New("")
			p := Project{ID: "abcdef01", Name: "jijm", Machine: tc.machine, Path: "/srv/app"}
			a.projects = []Project{p}

			a.openProjectPathEdit(p)
			a.openProjectPathPicker()

			if a.pathPicker.field != pathPickerProjectPath {
				t.Fatalf("picker field = %q", a.pathPicker.field)
			}
			if a.pathPicker.on != tc.wantOn {
				t.Fatalf("picker host = %q, want %q", a.pathPicker.on, tc.wantOn)
			}
			// The picker starts at, and writes back, the edited project path.
			if got := a.pathPickerValue(pathPickerProjectPath); got != "/srv/app" {
				t.Fatalf("picker value = %q", got)
			}
		})
	}
}

func TestProjectPathSaveRequiresAnAbsolutePath(t *testing.T) {
	store := &fakeDocStore{}
	exec := &fakeExecClient{}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = testProjects()
	a.projectsLoaded = true

	a.openProjectPathEdit(a.projects[0])
	a.projectForm.Path = "relative/dir"
	a.saveProjectPath()

	if a.projectSaving {
		t.Fatal("an invalid path must not start a save")
	}
	if a.projectPathEdit.err != "Project path must be absolute" {
		t.Fatalf("err = %q", a.projectPathEdit.err)
	}
	if exec.calls != 0 || len(store.sets) != 0 {
		t.Fatalf("a relative path must not be checked or saved: calls=%d sets=%d",
			exec.calls, len(store.sets))
	}
}

func TestProjectPathSaveRefusedWhenThePathIsNotADirectory(t *testing.T) {
	code := int32(1)
	exec := &fakeExecClient{res: hc.ExecResult{
		Code: &code, Stderr: "No such file or directory",
	}}
	store := &fakeDocStore{version: 3, value: json.RawMessage(`{"projects":[
		{"id":"abcdef01","name":"jijm","machine":"box","path":"/srv/app"}]}`)}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = testProjects()
	a.projectsVersion = 3
	a.projectsBaseline = cloneProjects(a.projects)
	a.projectsLoaded = true
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	p := a.projects[0]
	a.openProjectPathEdit(p)
	a.projectForm.Path = "/srv/gone"
	a.saveProjectPath()
	waitPosted(t, posted, func() bool { return !a.projectSaving })

	if exec.calls != 1 {
		t.Fatalf("checks = %d", exec.calls)
	}
	if exec.spec.On != "box" ||
		!slices.Equal(exec.spec.Argv, []string{"test", "-d", "/srv/gone"}) {
		t.Fatalf("check spec = %+v", exec.spec)
	}
	if exec.spec.Timeout != projectExecTimeout {
		t.Fatalf("timeout = %v", exec.spec.Timeout)
	}
	if !a.projectPathEdit.open {
		t.Fatal("a failed check must keep the editor open")
	}
	if !strings.Contains(a.projectPathEdit.err, "Path validation failed") {
		t.Fatalf("err = %q", a.projectPathEdit.err)
	}
	if len(store.sets) != 0 {
		t.Fatalf("a failed check wrote the list: %+v", store.sets)
	}
	if a.projectForm.Path != "/srv/gone" {
		t.Fatalf("path lost: %q", a.projectForm.Path)
	}
}

func TestProjectPathSaveUsesTheBaselineAndMerges(t *testing.T) {
	code := int32(0)
	exec := &fakeExecClient{res: hc.ExecResult{Code: &code}}
	store := &fakeDocStore{
		version: 8,
		value: json.RawMessage(`{"projects":[
			{"id":"abcdef01","name":"jijm","machine":"box","path":"/srv/app"},
			{"id":"abcdef02","name":"docs","path":"/home/me/docs"},
			{"id":"abcdef03","name":"other","path":"/srv/other"}]}`),
		setErrs: []error{&hc.RPCError{Code: -32000, Message: "version conflict"}},
	}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = testProjects()
	a.projectsVersion = 7
	a.projectsBaseline = testProjects()
	a.projectsLoaded = true
	a.projectForm = projectForm{Name: "draft", Path: "/draft/path"}
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.openProjectPathEdit(a.projects[0])
	a.projectForm.Path = "/srv/renamed"
	a.saveProjectPath()
	waitPosted(t, posted, func() bool {
		return !a.projectSaving && !a.projectPathEdit.open
	})

	if len(store.sets) != 2 {
		t.Fatalf("writes = %d, want the conflicted write and the retry", len(store.sets))
	}
	if store.sets[0].version != 7 || store.sets[1].version != 8 {
		t.Fatalf("versions = %d, %d", store.sets[0].version, store.sets[1].version)
	}
	got := make(map[string]Project)
	for _, p := range a.projects {
		got[p.ID] = p
	}
	if got["abcdef03"].Name != "other" {
		t.Fatalf("the entry another instance added was dropped: %+v", a.projects)
	}
	if got["abcdef01"].Path != "/srv/renamed" {
		t.Fatalf("path = %q", got["abcdef01"].Path)
	}
	if a.projectForm.Name != "draft" || a.projectForm.Path != "/draft/path" {
		t.Fatalf("the create form was not restored: %+v", a.projectForm)
	}
	found := false
	for _, n := range a.notices {
		if strings.Contains(n.text, "Project path updated") {
			found = true
		}
	}
	if !found {
		t.Fatalf("notices = %+v", a.notices)
	}
}

func TestProjectPathSaveWarnsThatRunningWorkersKeepTheOldDirectory(t *testing.T) {
	code := int32(0)
	a := New("")
	a.execOverride = &fakeExecClient{res: hc.ExecResult{Code: &code}}
	a.docsOverride = &fakeDocStore{version: 1, value: json.RawMessage(`{"projects":[
		{"id":"abcdef01","name":"jijm","path":"/srv/app"}]}`)}
	a.projects = []Project{{ID: "abcdef01", Name: "jijm", Path: "/srv/app"}}
	a.projectsVersion = 1
	a.projectsBaseline = cloneProjects(a.projects)
	a.projectsLoaded = true
	a.runs = []Run{{ID: "run1", Cwd: "/srv/app/sub", State: "live"}}
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.openProjectPathEdit(a.projects[0])
	a.projectForm.Path = "/srv/moved"
	a.saveProjectPath()
	waitPosted(t, posted, func() bool {
		return !a.projectSaving && !a.projectPathEdit.open
	})

	found := false
	for _, n := range a.notices {
		if n.text == "Running workers still use the old directory" {
			found = true
		}
	}
	if !found {
		t.Fatalf("notices = %+v", a.notices)
	}
	if len(a.runs) != 1 || a.runs[0].State != "live" || a.runs[0].Cwd != "/srv/app/sub" {
		t.Fatalf("a running worker was touched: %+v", a.runs)
	}
}

func TestProjectsViewHasTheEditPathEntryAndEditor(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	openProjectSettingsForTest(a)

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if err := tt.RightClick("project row jijm"); err != nil {
		t.Fatalf("open the project menu: %v", err)
	}
	tt.Frame()
	if !tt.HasText("编辑路径") {
		t.Fatalf("menu lacks the edit path entry: %q", tt.Texts())
	}
	if err := tt.Click("编辑路径"); err != nil {
		t.Fatalf("choose edit path: %v", err)
	}
	if !a.projectPathEdit.open || a.projectPathEdit.id != "abcdef01" {
		t.Fatalf("editor = %+v", a.projectPathEdit)
	}
	if _, ok := tt.Find("project edit path"); !ok {
		t.Fatalf("no read-only path field: %q", tt.Texts())
	}
	if _, ok := tt.Find("save project path"); !ok {
		t.Fatalf("no save glyph: %q", tt.Texts())
	}

	// The icon on the row reaches the same editor.
	b := New("")
	b.projects = testProjects()
	openProjectSettingsForTest(b)
	tb := ui.NewTester(b.View, float32(1100), float32(720))
	if err := tb.Click("edit path project jijm"); err != nil {
		t.Fatalf("click the edit-path glyph: %v", err)
	}
	if !b.projectPathEdit.open || b.projectPathEdit.id != "abcdef01" {
		t.Fatalf("editor = %+v", b.projectPathEdit)
	}
}

// TestProjectsReadFromTheOldServerIsDroppedAfterReconnect covers a read
// racing an hc path change: the old document must not be installed as the
// new server's project list.
func TestProjectsReadFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveProjects(ctx, oldStore,
		[]Project{{ID: "aaaaaaaa", Name: "old", Path: "/old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, getGate: gate}
	a, posted := appWithDocs(gated)

	a.reloadProjects() // the read is held inside the old server's DocGet

	newStore := newMemDocStore()
	newStore.setRaw(ProjectsDoc,
		`{"projects":[{"id":"bbbbbbbb","name":"fresh","path":"/new"}]}`, 7)
	a.docsOverride = newStore
	a.resetProjectDocuments()

	close(gate)
	waitPost(t, posted) // the old read's result arrives late

	if a.projectsLoaded || a.projectsVersion != 0 || a.projectsBaseline != nil {
		t.Fatalf("the old server's document was installed: loaded %v version %d baseline %v",
			a.projectsLoaded, a.projectsVersion, a.projectsBaseline)
	}

	a.loadProjects()
	drainPosts(t, posted)

	if !a.projectsLoaded || a.projectsVersion != 7 {
		t.Fatalf("the new document did not load: loaded %v version %d",
			a.projectsLoaded, a.projectsVersion)
	}
	if len(a.projects) != 1 || a.projects[0].ID != "bbbbbbbb" {
		t.Fatalf("new server projects %+v", a.projects)
	}
}

// TestProjectsWriteFromTheOldServerIsDroppedAfterReconnect covers a save
// already in flight when the hc path changed: its result carries the old
// server's version and must not become the new server's state.
func TestProjectsWriteFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveProjects(ctx, oldStore,
		[]Project{{ID: "aaaaaaaa", Name: "old", Path: "/old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	projects, version, err := LoadProjects(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.projects = projects
	a.projectsVersion = version
	a.projectsBaseline = cloneProjects(projects)
	a.projectsLoaded = true

	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, setGate: gate}
	a.docsOverride = gated
	a.projects[0].Name = "local edit"
	a.saveProjectsList(a.projects, nil) // held inside the old server's DocSet

	newStore := newMemDocStore()
	newStore.setRaw(ProjectsDoc,
		`{"projects":[{"id":"bbbbbbbb","name":"fresh","path":"/new"}]}`, 7)
	a.docsOverride = newStore
	a.resetProjectDocuments()

	close(gate)
	waitPost(t, posted) // the old write's result arrives late

	if a.projectsLoaded || a.projectsVersion != 0 || a.projectsBaseline != nil {
		t.Fatalf("the old server's result was adopted: loaded %v version %d baseline %v",
			a.projectsLoaded, a.projectsVersion, a.projectsBaseline)
	}
}

// TestProjectsSaveAfterReconnectUsesTheNewBaseline covers the first write
// after an hc path change: it must carry the new document's version, not
// the old server's CAS token or merge base.
func TestProjectsSaveAfterReconnectUsesTheNewBaseline(t *testing.T) {
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveProjects(ctx, oldStore,
		[]Project{{ID: "aaaaaaaa", Name: "old", Path: "/old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	projects, version, err := LoadProjects(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.projects = projects
	a.projectsVersion = version
	a.projectsBaseline = cloneProjects(projects)
	a.projectsLoaded = true

	a.resetProjectDocuments()

	newStore := newMemDocStore()
	newStore.setRaw(ProjectsDoc,
		`{"projects":[{"id":"bbbbbbbb","name":"fresh","path":"/new"}]}`, 7)
	rec := &gatedDocStore{DocStore: newStore}
	a.docsOverride = rec
	a.loadProjects()
	drainPosts(t, posted)

	if !a.projectsLoaded || a.projectsVersion != 7 {
		t.Fatalf("the new document did not load: loaded %v version %d",
			a.projectsLoaded, a.projectsVersion)
	}

	next := append(cloneProjects(a.projects),
		Project{ID: "cccccccc", Name: "extra", Path: "/extra"})
	a.saveProjectsList(next, nil)
	drainPosts(t, posted)

	written, ok := rec.firstSetVersion()
	if !ok {
		t.Fatal("the save never reached the new server")
	}
	if written != 7 {
		t.Fatalf("write used version %d, want the new document's 7", written)
	}
	if a.projectsVersion != 8 {
		t.Fatalf("version after the write %d, want 8", a.projectsVersion)
	}
	if len(a.projectsBaseline) != 2 {
		t.Fatalf("baseline after the write %+v", a.projectsBaseline)
	}
}
