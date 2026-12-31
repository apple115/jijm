package app

import (
	"context"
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

func TestProjectRowPlusCreatesChatInThatProject(t *testing.T) {
	a := managementFixture("projects", "light")
	svc := mustOpenLocalDocs(t, t.TempDir())
	a.localDocs = svc
	a.localHostEndpoint = &localHostEndpoint{HostID: svc.DeviceID()}
	before := len(a.chats)
	beforeIDs := make(map[string]bool, before)
	for _, c := range a.chats {
		beforeIDs[c.meta.ID] = true
	}

	tt := ui.NewTester(a.View, float32(1100), float32(900))
	tt.Frame()
	if err := tt.Click("project new chat design-system"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.chats) != before+1 {
		t.Fatalf("chats = %d, want %d after row +", len(a.chats), before+1)
	}
	created := a.active()
	if created == nil || created.meta.ProjectID != "remote" {
		t.Fatalf("active chat = %+v, want a new chat in design-system (remote)", created)
	}
	if beforeIDs[created.meta.ID] {
		t.Fatal("row + did not create a fresh chat")
	}
	for _, c := range a.chats {
		if c == created {
			continue
		}
		if !beforeIDs[c.meta.ID] {
			t.Fatalf("unexpected extra chat %+v", c.meta)
		}
	}
}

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

func TestCreateProjectKeepsProjectsAddedWhileTheCheckRuns(t *testing.T) {
	store := &fakeDocStore{projects: []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}}
	exec := &gatedExec{started: make(chan struct{}), release: make(chan struct{})}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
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

	if err := store.UpsertProject(Project{ID: "bbbbbbbb", Name: "two", Path: "/srv/two"}); err != nil {
		t.Fatal(err)
	}
	store.upserts = nil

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
	if len(store.upserts) != 1 {
		t.Fatalf("upserts = %+v, want 1", store.upserts)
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
	if a.settingsOpen {
		t.Fatal("choosing a project must close the settings frame")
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

	a.applyProjects(testProjects())

	if a.selectedProjectID != "" {
		t.Fatalf("selection = %q", a.selectedProjectID)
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

	a.applyProjects(testProjects())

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

	localGroup := requireSidebarRect(t, tt, "machine group local")
	docs := requireSidebarRect(t, tt, "project row docs")
	if docs.X < localGroup.X || docs.X+docs.W > localGroup.X+localGroup.W ||
		docs.Y < localGroup.Y || docs.Y+docs.H > localGroup.Y+localGroup.H {
		t.Fatalf("docs is not nested under the local machine: group=%+v row=%+v", localGroup, docs)
	}
	boxGroup := requireSidebarRect(t, tt, "machine group box")
	jijm := requireSidebarRect(t, tt, "project row jijm")
	if jijm.X < boxGroup.X || jijm.X+jijm.W > boxGroup.X+boxGroup.W ||
		jijm.Y < boxGroup.Y || jijm.Y+jijm.H > boxGroup.Y+boxGroup.H {
		t.Fatalf("jijm is not nested under the box machine: group=%+v row=%+v", boxGroup, jijm)
	}
	if !(localGroup.Y < docs.Y && docs.Y < boxGroup.Y && boxGroup.Y < jijm.Y) {
		t.Fatalf("groups not ordered by machine: local=%+v docs=%+v box=%+v jijm=%+v", localGroup, docs, boxGroup, jijm)
	}
}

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

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	remoteRow, ok := tt.Find("project row Work")
	if !ok {
		t.Fatalf("the Work row is missing: %q", tt.Texts())
	}
	group, ok := tt.Find("machine group host:" + remoteHostTestID)
	if !ok {
		t.Fatalf("the remote host group is missing: %q", tt.Texts())
	}
	host, ok := tt.Find("workspace")
	if !ok || host.X < group.X || host.X+host.W > group.X+group.W ||
		host.Y < group.Y || host.Y+host.H > group.Y+group.H ||
		remoteRow.X < group.X || remoteRow.X+remoteRow.W > group.X+group.W ||
		remoteRow.Y < group.Y || remoteRow.Y+remoteRow.H > group.Y+group.H {
		t.Fatalf("the Work row is not grouped under its bound host: host=%+v row=%+v group=%+v texts=%q",
			host, remoteRow, group, tt.Texts())
	}

	localGroup, ok := tt.Find("machine group local")
	if !ok {
		t.Fatalf("the local machine group is missing: %q", tt.Texts())
	}
	localRow, ok := tt.Find("project row jijm")
	if !ok || localRow.X < localGroup.X || localRow.X+localRow.W > localGroup.X+localGroup.W ||
		localRow.Y < localGroup.Y || localRow.Y+localRow.H > localGroup.Y+localGroup.H {
		t.Fatalf("the jijm row is not grouped under local: group=%+v row=%+v texts=%q",
			localGroup, localRow, tt.Texts())
	}
}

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

	deadGroup, ok := tt.Find("machine group host:" + orphanHostTestID)
	if !ok {
		t.Fatalf("the unpaired host group is missing: %q", tt.Texts())
	}
	deadAlert, ok := tt.Find("machine alert host:" + orphanHostTestID)
	if !ok || deadAlert.X < deadGroup.X || deadAlert.X+deadAlert.W > deadGroup.X+deadGroup.W ||
		deadAlert.Y < deadGroup.Y || deadAlert.Y+deadAlert.H > deadGroup.Y+deadGroup.H {
		t.Fatalf("the unpaired host group has no alert: alert=%+v group=%+v texts=%q",
			deadAlert, deadGroup, tt.Texts())
	}
	deadRow, ok := tt.Find("project row Work")
	if !ok || deadRow.X < deadGroup.X || deadRow.X+deadRow.W > deadGroup.X+deadGroup.W ||
		deadRow.Y < deadGroup.Y || deadRow.Y+deadRow.H > deadGroup.Y+deadGroup.H {
		t.Fatalf("the Work row is missing from its unpaired host group: row=%+v group=%+v texts=%q",
			deadRow, deadGroup, tt.Texts())
	}

	liveGroup, ok := tt.Find("machine group host:" + remoteHostTestID)
	if !ok {
		t.Fatalf("the paired host group is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("machine alert host:" + remoteHostTestID); ok {
		t.Fatalf("the paired host group falsely shows an alert: %q", tt.Texts())
	}
	liveRow, ok := tt.Find("project row box")
	if !ok || liveRow.X < liveGroup.X || liveRow.X+liveRow.W > liveGroup.X+liveGroup.W ||
		liveRow.Y < liveGroup.Y || liveRow.Y+liveRow.H > liveGroup.Y+liveGroup.H {
		t.Fatalf("the box row is missing from its paired host group: row=%+v group=%+v texts=%q",
			liveRow, liveGroup, tt.Texts())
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
	if a.projectPathEdit.err != "Abs path" {
		t.Fatalf("err = %q", a.projectPathEdit.err)
	}
	if exec.calls != 0 || len(store.upserts) != 0 {
		t.Fatalf("a relative path must not be checked or saved: calls=%d upserts=%d",
			exec.calls, len(store.upserts))
	}
}

func TestProjectPathSaveRefusedWhenThePathIsNotADirectory(t *testing.T) {
	code := int32(1)
	exec := &fakeExecClient{res: hc.ExecResult{
		Code: &code, Stderr: "No such file or directory",
	}}
	store := &fakeDocStore{projects: testProjects()}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = testProjects()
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
	if !strings.Contains(a.projectPathEdit.err, "Invalid path") {
		t.Fatalf("err = %q", a.projectPathEdit.err)
	}
	if len(store.upserts) != 0 {
		t.Fatalf("a failed check wrote the list: %+v", store.upserts)
	}
	if a.projectForm.Path != "/srv/gone" {
		t.Fatalf("path lost: %q", a.projectForm.Path)
	}
}

func TestProjectPathSavePreservesConcurrentAddition(t *testing.T) {
	code := int32(0)
	exec := &fakeExecClient{res: hc.ExecResult{Code: &code}}
	store := &fakeDocStore{
		projects: []Project{
			{ID: "abcdef01", Name: "jijm", Machine: "box", Path: "/srv/app"},
			{ID: "abcdef02", Name: "docs", Path: "/home/me/docs"},
			{ID: "abcdef03", Name: "other", Path: "/srv/other"},
		},
	}
	a := New("")
	a.docsOverride = store
	a.execOverride = exec
	a.projects = testProjects()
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

	if len(store.upserts) != 1 {
		t.Fatalf("upserts = %d, want 1", len(store.upserts))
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
		if strings.Contains(n.text, "Path updated") {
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
	a.docsOverride = &fakeDocStore{projects: []Project{{ID: "abcdef01", Name: "jijm", Path: "/srv/app"}}}
	a.projects = []Project{{ID: "abcdef01", Name: "jijm", Path: "/srv/app"}}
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
		if n.text == "Old dir kept" {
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

func TestProjectsReadFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	oldStore := newMemDocStore()
	if err := oldStore.UpsertProject(Project{ID: "aaaaaaaa", Name: "old", Path: "/old"}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, getGate: gate}
	a, posted := appWithDocs(gated)

	a.reloadProjects()

	newStore := newMemDocStore()
	newStore.seedProjects([]Project{{ID: "bbbbbbbb", Name: "fresh", Path: "/new"}})
	a.docsOverride = newStore
	a.resetProjectDocuments()

	close(gate)
	waitPost(t, posted)

	if a.projectsLoaded {
		t.Fatalf("the old server's document was installed")
	}

	a.loadProjects()
	drainPosts(t, posted)

	if !a.projectsLoaded {
		t.Fatalf("the new document did not load")
	}
	if len(a.projects) != 1 || a.projects[0].ID != "bbbbbbbb" {
		t.Fatalf("new server projects %+v", a.projects)
	}
}

func TestProjectsWriteFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	ctx := context.Background()
	oldStore := newMemDocStore()
	if err := oldStore.UpsertProject(Project{ID: "aaaaaaaa", Name: "old", Path: "/old"}); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	projects, err := LoadProjects(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.projects = projects
	a.projectsLoaded = true

	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, setGate: gate}
	a.docsOverride = gated
	a.projects[0].Name = "local edit"
	a.upsertProjectAsync(a.projects[0], nil)

	newStore := newMemDocStore()
	newStore.seedProjects([]Project{{ID: "bbbbbbbb", Name: "fresh", Path: "/new"}})
	a.docsOverride = newStore
	a.resetProjectDocuments()

	close(gate)
	waitPost(t, posted)

	if a.projectsLoaded {
		t.Fatalf("the old server's result was adopted")
	}
}

func TestProjectsSaveAfterReconnectUsesNewStore(t *testing.T) {
	ctx := context.Background()
	oldStore := newMemDocStore()
	if err := oldStore.UpsertProject(Project{ID: "aaaaaaaa", Name: "old", Path: "/old"}); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	projects, err := LoadProjects(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.projects = projects
	a.projectsLoaded = true

	a.resetProjectDocuments()

	newStore := newMemDocStore()
	newStore.seedProjects([]Project{{ID: "bbbbbbbb", Name: "fresh", Path: "/new"}})
	rec := &gatedDocStore{DocStore: newStore}
	a.docsOverride = rec
	a.loadProjects()
	drainPosts(t, posted)

	if !a.projectsLoaded {
		t.Fatalf("the new document did not load")
	}

	a.upsertProjectAsync(Project{ID: "cccccccc", Name: "extra", Path: "/extra"}, nil)
	drainPosts(t, posted)

	if rec.sets != 1 {
		t.Fatalf("sets = %d, want 1", rec.sets)
	}
	if len(a.projects) != 2 {
		t.Fatalf("projects after save %+v", a.projects)
	}
}
