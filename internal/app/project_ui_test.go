package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

func testProjects() []Project {
	return []Project{
		{ID: "abcdef01", Name: "jijm", Machine: "box", Path: "/srv/app"},
		{ID: "abcdef02", Name: "docs", Path: "/home/me/docs"},
	}
}

func TestSelectProjectSavesImmediatelyAndClosesTheModal(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = testProjects()
	a.projectModalOpen = true

	a.selectProject("abcdef01")

	if a.selectedProjectID != "abcdef01" {
		t.Fatalf("selected = %q", a.selectedProjectID)
	}
	if a.projectModalOpen {
		t.Fatal("choosing a project must close the modal")
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "abcdef01" {
		t.Fatalf("saved project %q", got)
	}
}

func TestSelectProjectRefusedWhileATurnRuns(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef02"
	a.orchWorking = true

	a.selectProject("abcdef01")

	if a.selectedProjectID != "abcdef02" {
		t.Fatalf("selection moved to %q", a.selectedProjectID)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("notices %+v", a.notices)
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "" {
		t.Fatalf("a refused switch must not save: %q", got)
	}
}

func TestSelectProjectRefusedWhileStarting(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = testProjects()
	a.orchStarting = true

	a.selectProject("abcdef01")

	if a.selectedProjectID != "" {
		t.Fatalf("selection = %q", a.selectedProjectID)
	}
	if len(a.notices) != 1 {
		t.Fatalf("notices %+v", a.notices)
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
	a.projectModalOpen = true

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("machine"); err != nil {
		t.Fatalf("open machine select: %v", err)
	}
	// local, then gpu-one, then choose the highlight.
	tt.KeyDown(ui.KeyDown)
	tt.KeyDown(ui.KeyDown)
	tt.KeyDown(ui.KeyEnter)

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

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("host"); err != nil {
		t.Fatalf("open host select: %v", err)
	}
	// local, then gpu-one, then choose the highlight.
	tt.KeyDown(ui.KeyDown)
	tt.KeyDown(ui.KeyDown)
	tt.KeyDown(ui.KeyEnter)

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
	a.projectModalOpen = true

	tt := ui.NewTester(a.View, 1100, 720)
	for _, want := range []string{"jijm", "box", "/srv/app", "docs", "local", "/home/me/docs"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestProjectPaneShowsTheActiveProject(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.selectedProjectID = "abcdef02"

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("docs") || !tt.HasText("local") {
		t.Fatalf("project row missing: %q", tt.Texts())
	}
}

func TestProjectPaneIsAlwaysPresent(t *testing.T) {
	a := New("")
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("project") {
		t.Fatalf("the project glyph is missing: %q", tt.Texts())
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
