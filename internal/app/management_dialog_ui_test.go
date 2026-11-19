package app

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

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
	a.projectModalOpen = screen == "projects"
	a.settingsOpen = screen == "settings"
	a.settingsForm = settingsFormState{modelChoice: "default", theme: "system", notifications: true}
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
	tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, dy)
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
			tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, -16)
			tt.Frame()
		}
		t.Fatalf("could not bring the program paths into view")
	}
}

func TestManagementDialogLayouts(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		for _, size := range [][2]int{{1200, 800}, {600, 520}, {390, 520}, {360, 460}} {
			for _, screen := range []string{"projects", "create", "edit", "settings"} {
				t.Run(fmt.Sprintf("%s/%s/%dx%d", appearance, screen, size[0], size[1]), func(t *testing.T) {
					a := managementFixture("projects", appearance)
					if screen == "settings" {
						a.projectModalOpen, a.settingsOpen = false, true
						a.cfg.HCPath = "/opt/homebrew/bin/hc"
						a.cfg.SidecarPath = "/Applications/jijm.app/Contents/Resources/sidecar/main.mjs"
						// hc can reconnect while the other programs still need restart.
						a.runCtx = context.Background()
					}
					tt := ui.NewTester(a.View, size[0], size[1])
					tt.Frame()
					switch screen {
					case "projects":
						requireDialogBounds(t, tt, "projects dialog", "new project", "close projects", "project row jijm", "project row design-system", "project row research-notes-and-component-experiments")
					case "create":
						managementClick(t, tt, "new project")
						requireDialogBounds(t, tt, "projects dialog", "project name", "machine", "project path", "browse project path", "cancel new project", "create project", "close projects")
					case "edit":
						managementClick(t, tt, "edit path project jijm")
						a.projectPathEdit.err = "路径验证失败：permission denied (EACCES)"
						tt.Frame()
						requireDialogBounds(t, tt, "projects dialog", "project edit path", "browse project edit path", "project path error", "cancel project path", "save project path", "close projects")
					case "settings":
						requireDialogBounds(t, tt, "settings frame", "settings nav", "close settings", "model", "theme")
						settingsGoTo(t, tt, "appearance")
						requireDialogBounds(t, tt, "settings frame", "interface font", "body font", "reset interface font", "reset body font")
						settingsGoTo(t, tt, "notifications")
						requireDialogBounds(t, tt, "settings frame", "notifications", "notification status 已允许", "test notification", "refresh notification status", "system notification settings")
						settingsGoTo(t, tt, "paths")
						managementScrollSettings(t, tt, 1000)
						requireDialogBounds(t, tt, "settings frame", "hc path", "node path", "sidecar path", "browse hc", "browse node", "browse sidecar", "reset sidecar")
						for _, action := range []string{"browse", "detect", "reset"} {
							base, _ := tt.Find(action + " hc")
							for _, name := range []string{"node", "sidecar"} {
								r, _ := tt.Find(action + " " + name)
								if math.Abs(float64(r.X-base.X)) > 1 || math.Abs(float64(r.W-base.W)) > 1 {
									t.Errorf("%s columns do not align: hc=%+v %s=%+v", action, base, name, r)
								}
							}
						}
					}
				})
			}
		}
	}
}

func TestManagementProjectCreateAndNestedPicker(t *testing.T) {
	a := managementFixture("projects", "light")
	a.hc = hc.New(hc.Options{}) // disconnected; no process or real server
	defer a.hc.Close()
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 600, 520)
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
	if !a.pathPicker.open || a.pathPicker.on != "devbox" || !a.projectModalOpen {
		t.Fatalf("nested remote picker = %+v", a.pathPicker)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.pathPicker.open || !a.projectModalOpen || a.projectForm.Name != "draft" || a.projectForm.Path != "/home/dev/work/draft" {
		t.Fatal("picker cancellation changed the project draft or closed its parent")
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
	if a.pathPicker.open || a.projectForm.Path != "/home/dev/work/chosen" || !a.projectModalOpen {
		t.Fatal("picker confirmation did not return its directory to the form")
	}
	managementClick(t, tt, "close projects")
	a.openProjectModal()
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
			tt := ui.NewTester(a.View, 600, 520)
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
	tt := ui.NewTester(a.View, 600, 520)
	tt.Frame()
	settingsGoTo(t, tt, "about")
	requireDialogBounds(t, tt, "settings frame", "settings version 1.2.3-test")
	if !tt.HasText("版本") || !tt.HasText("1.2.3-test") {
		t.Fatalf("version row missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("check for updates"); !ok {
		t.Fatalf("update check missing from About: %q", tt.Texts())
	}
}

func TestManagementSettingsPathActionsAndShortWindow(t *testing.T) {
	for _, target := range []string{pathTargetHC, pathTargetNode, pathTargetSidecar} {
		t.Run(target, func(t *testing.T) {
			a := managementFixture("settings", "light")
			a.post = func(func()) {}
			path := filepath.Join(t.TempDir(), target)
			a.setPathValue(target, path)
			tt := ui.NewTester(a.View, 600, 520)
			tt.Frame()
			settingsGoTo(t, tt, "paths")
			managementScrollSettings(t, tt, 1000)
			managementClick(t, tt, target+" path")
			tt.Type("/typed")
			if a.pathValue(target) != path {
				t.Fatal("program path accepted typing")
			}
			managementClick(t, tt, "browse "+target)
			if !a.settingsForm.picker.open || a.settingsForm.picker.target != target || a.settingsForm.picker.dir != filepath.Dir(path) {
				t.Fatalf("wrong picker target: %+v", a.settingsForm.picker)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if a.settingsForm.picker.open || !a.settingsOpen || a.pathValue(target) != path {
				t.Fatal("file picker cancellation changed the value or closed settings")
			}
		})
	}
	a := managementFixture("settings", "dark")
	a.settingsForm.modelChoice, a.settingsForm.modelCustom = "custom", "invalid id"
	a.settingsForm.modelErr = "模型 id 不能包含空格"
	tt := ui.NewTester(a.View, 390, 360)
	tt.Frame()
	requireDialogBounds(t, tt, "settings frame", "model", "model id", "apply model", "close settings")
	if !tt.HasText(a.settingsForm.modelErr) {
		t.Fatal("custom model error is missing")
	}
	settingsGoTo(t, tt, "paths")
	managementScrollSettings(t, tt, 1000)
	requireDialogBounds(t, tt, "settings frame", "sidecar path", "browse sidecar", "detect sidecar", "reset sidecar")
}
