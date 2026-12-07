package app

import (
	"fmt"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// openProjectSettingsForTest shows the project page without starting the app.
func openProjectSettingsForTest(a *App) {
	a.settingsOpen = true
	a.settingsForm.section = settingsSectionProjects
}

// Only the production views run: no app start, notification service or sidecar.
func managementFixture(screen, appearance string) *App {
	a := New("")
	a.cfg.Theme = appearance
	a.projects = []Project{
		{ID: "local", Name: "jijm", Path: "/Users/apple115/Develop/jijm"},
		{ID: "remote", Name: "design-system", Machine: "devbox", Path: "/home/dev/work/design-system"},
		{ID: "long", Name: "research-notes-and-component-experiments", Machine: "build-machine", Path: "/srv/workspaces/research/notes-and-component-experiments"},
	}
	a.projectsLoaded = true
	a.selectedProjectID = "local"
	a.settingsForm = settingsFormState{modelChoice: "default", theme: "system", notifications: true}
	switch screen {
	case "projects":
		openProjectSettingsForTest(a)
	case "settings":
		a.settingsOpen = true
	}
	a.notifications.access = notificationAuthorized
	return a
}

func managementClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func settingsGoTo(t *testing.T, tt *ui.Tester, section string) {
	t.Helper()
	managementClick(t, tt, "settings nav "+section)
}

func managementScrollSettings(t *testing.T, tt *ui.Tester, dy float32) {
	t.Helper()
	r, ok := tt.Find("settings content")
	if !ok {
		t.Fatal("missing settings scroll container")
	}
	tt.Scroll(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 0, dy)
	tt.Frame()
	// Sections after the program paths grow the content, so a long downward
	// scroll lands past the rows these tests act on. Nudge back until the
	// last path row is fully on screen, which is what the callers need. The
	// range covers every section that has been added after the paths.
	if dy > 0 {
		for range 240 {
			top, ok := tt.Find("hc path")
			if ok && top.W > 0 && top.H >= 25 {
				return
			}
			tt.Scroll(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 0, -16)
			tt.Frame()
		}
		t.Fatalf("could not bring the program paths into view")
	}
}

func TestManagementProjectCreateAndNestedPicker(t *testing.T) {
	a := managementFixture("projects", "light")
	a.hc = hc.New(hc.Options{}) // disconnected; no process or real server
	defer a.hc.Close()
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, float32(600), float32(520))
	tt.Frame()
	if _, ok := tt.Find("project name"); ok {
		t.Fatal("create form must not be present before the plus is chosen")
	}
	managementClick(t, tt, "new project")
	if !tt.Focused("project name") {
		t.Fatal("new project name did not receive keyboard focus")
	}
	tt.Type("draft")
	a.projectForm.Machine, a.projectForm.Path = "devbox", "/home/dev/work/draft"
	tt.Frame()
	managementClick(t, tt, "project path")
	tt.Type("/typed")
	if a.projectForm.Path != "/home/dev/work/draft" {
		t.Fatal("directory accepted typed text")
	}
	managementClick(t, tt, "browse project path")
	if !a.pathPicker.open || a.pathPicker.on != "devbox" || !a.projectSettingsOpen() {
		t.Fatalf("nested remote picker = %+v", a.pathPicker)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.pathPicker.open || !a.projectSettingsOpen() || a.projectForm.Name != "draft" || a.projectForm.Path != "/home/dev/work/draft" {
		t.Fatal("picker cancellation changed the project draft or closed its page")
	}
	managementClick(t, tt, "cancel new project")
	if _, ok := tt.Find("project name"); ok {
		t.Fatal("cancel must return to the project list")
	}
	managementClick(t, tt, "new project")
	if a.projectForm.Name != "draft" || a.projectForm.Machine != "devbox" {
		t.Fatal("opening the form discarded its draft")
	}
	a.pathPicker = pathPickerState{open: true, field: pathPickerProjectPath, on: "devbox", path: "/home/dev/work/chosen", selected: -1}
	tt.Frame()
	managementClick(t, tt, "choose path")
	if a.pathPicker.open || a.projectForm.Path != "/home/dev/work/chosen" || !a.projectSettingsOpen() {
		t.Fatal("picker confirmation did not return its directory to the form")
	}
	a.settingsOpen = false
	tt.Frame()
	a.openSettingsProjects()
	tt.Frame()
	if _, ok := tt.Find("project name"); ok {
		t.Fatal("reopening project management should show the list first")
	}
}

func TestManagementProjectCreateSaveAndValidation(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(fmt.Sprintf("valid=%v", valid), func(t *testing.T) {
			a := managementFixture("projects", "light")
			a.selectedProjectID = ""
			activeID := a.activeChatID
			a.hc = hc.New(hc.Options{})
			defer a.hc.Close()
			code := int32(0)
			if !valid {
				code = 1
			}
			a.execOverride = &fakeExecClient{res: hc.ExecResult{Code: &code, Stderr: "permission denied"}}
			store := &fakeDocStore{}
			a.docsOverride = store
			a.projectsBaseline = cloneProjects(a.projects)
			posted := make(chan func(), 8)
			a.post = func(fn func()) { posted <- fn }
			tt := ui.NewTester(a.View, float32(600), float32(520))
			managementClick(t, tt, "new project")
			a.projectForm.Path = "/srv/new"
			tt.Frame()
			managementClick(t, tt, "create project")
			waitPosted(t, posted, func() bool { return !a.projectSaving })
			tt.Frame()
			_, formVisible := tt.Find("project name")
			if valid {
				if formVisible || a.projectForm.Path != "" || len(store.sets) != 1 || len(a.projects) != 4 {
					t.Fatalf("save did not return to list: visible=%v form=%+v writes=%d projects=%d", formVisible, a.projectForm, len(store.sets), len(a.projects))
				}
				if a.projects[3].Name != "new" {
					t.Fatal("empty name must still default to the directory name")
				}
			} else if !formVisible || a.projectForm.Path != "/srv/new" || len(store.sets) != 0 || !tt.HasText("permission denied") {
				t.Fatal("validation failure lost the form, error or wrote a project")
			}
			if a.selectedProjectID != "" || a.activeChatID != activeID {
				t.Fatal("creating a project must not automatically select it")
			}
		})
	}
}

func TestManagementSettingsShowsTheRunningVersion(t *testing.T) {
	a := managementFixture("settings", "light")
	a.appVersion = func() string { return "1.2.3-test" }
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, float32(600), float32(520))
	tt.Frame()
	settingsGoTo(t, tt, "about")
	requireDialogBounds(t, tt, "settings frame", "settings version 1.2.3-test")
	if !tt.HasText("settings version 1.2.3-test label") || !tt.HasText("1.2.3-test") {
		t.Fatalf("version row missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("check for updates"); !ok {
		t.Fatalf("update check missing from About: %q", tt.Texts())
	}
}

// TestSettingsProjectsWideAndNarrowLayouts keeps every project control inside
// the settings column at the wide desktop size and at the narrow one, both
// with the list and with an inline form open.
func TestSettingsProjectsWideAndNarrowLayouts(t *testing.T) {
	for _, size := range [][2]int{{1528, 960}, {820, 520}, {390, 520}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			a := managementFixture("projects", "light")
			a.post = func(func()) {}
			tt := ui.NewTester(a.View, float32(size[0]), float32(size[1]))
			tt.Frame()
			if _, ok := tt.Find("projects dialog"); ok {
				t.Fatalf("the old projects dialog is still drawn: %q", tt.Texts())
			}
			requireDialogBounds(t, tt, "settings rail", "settings nav projects", "close settings")
			requireDialogBounds(t, tt, "settings frame", "new project")
			requireDialogBounds(t, tt, "settings form", "project count", "project row jijm",
				"project row design-system", "project row research-notes-and-component-experiments")

			managementClick(t, tt, "new project")
			requireDialogBounds(t, tt, "settings form", "project editor 新建项目", "project name",
				"machine", "project path", "browse project path", "cancel new project", "create project")

			managementClick(t, tt, "cancel new project")
			managementClick(t, tt, "edit path project jijm")
			requireDialogBounds(t, tt, "settings form", "project editor 编辑路径", "project edit path",
				"browse project edit path", "cancel project path", "save project path")

			managementClick(t, tt, "cancel project path")
			managementClick(t, tt, "rename project design-system")
			requireDialogBounds(t, tt, "settings form", "project editor 重命名", "rename project name",
				"cancel project rename", "save project rename")
		})
	}
}

// TestSettingsProjectsShots writes the wide and narrow pages the report
// shows. It renders the production view offscreen and never runs unless the
// screenshot env is set, so the PNGs stay out of the test run and the repo.
func TestSettingsProjectsShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the settings project screenshots")
	}
	for _, shot := range []struct {
		path string
		w, h int
	}{
		{"/tmp/jijm-settings-projects-wide-1528x960.png", 1528, 960},
		{"/tmp/jijm-settings-projects-narrow-820x520.png", 820, 520},
	} {
		a := managementFixture("projects", "light")
		a.post = func(func()) {}
		tt := ui.NewTester(a.View, float32(shot.w), float32(shot.h))
		tt.Frame()
		f, err := os.Create(shot.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%dx%d)", shot.path, shot.w, shot.h)
	}
}
