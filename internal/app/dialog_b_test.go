package app

import (
	"errors"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

const dialogBPath = "/home/dev/work/jijm"

// Fixed data rendered through the production views, without Start, RPC or sidecar.
func dialogBFixture(screen string) *App {
	a := New("")
	a.cfg.Theme = "light"
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	chat := a.active()
	chat.meta.Title = "Auth tests"
	chat.orch = &fakeOrch{}
	chat.commandsLoaded, chat.modelsLoaded = true, true
	a.mirrorActive(chat)
	a.machineInfo = []hc.MachineView{{Name: "devbox", Host: "devbox", State: "connected"}}
	run := workingTerminal("devbox/t7", "fix-auth", "claude", "0123456789abcdef")
	run.Cwd, run.Status = dialogBPath, &hc.Status{State: "working"}
	a.appendUser("检查 auth 测试失败的原因。")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{run}})
	a.appendAssistant("dialog-b:reply", "已定位到 session 过期后的重试逻辑，正在检查相关测试。")
	a.newWorker = newWorkerForm{Name: "fix-auth", Kind: "claude", On: "devbox", Cwd: dialogBPath,
		Task: "修复 session 过期后的 auth 测试。\n保留现有重试行为，并运行相关测试。"}
	a.templates["devbox"] = &templateCheckState{checked: true, home: "/home/dev", precheck: TemplatePrecheck{
		On: "devbox", Statuses: []TemplateStatus{
			{Kind: TemplateClaude, Path: TemplatePath("/home/dev", TemplateClaude)},
			{Kind: TemplateCodex, Path: TemplatePath("/home/dev", TemplateCodex), Missing: true},
			{Kind: TemplatePi, Path: TemplatePath("/home/dev", TemplatePi), Err: errors.New("permission denied (EACCES)")},
		},
	}}
	a.templateModalOn, a.templateModalOpen = "devbox", screen == "templates"
	a.newWorkerOpen = screen == "new-worker"
	a.pathPicker = pathPickerState{open: screen == "picker", field: pathPickerNewWorkerCwd, on: "devbox",
		path: dialogBPath, start: dialogBPath, selected: -1, entries: []pathEntry{
			{Name: ".git", Dir: true}, {Name: ".github", Dir: true}, {Name: "docs", Dir: true},
			{Name: "internal", Dir: true}, {Name: "README.md"}, {Name: "go.mod"}, {Name: "main.go"},
		}}
	return a
}

func requireDialogBounds(t *testing.T, tt *ui.Tester, dialog string, labels ...string) {
	t.Helper()
	panel, ok := tt.Find(dialog)
	if !ok || panel.W <= 0 || panel.H <= 0 {
		t.Fatalf("missing panel %s: %+v", dialog, panel)
	}
	for _, label := range labels {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < panel.X || r.Y < panel.Y ||
			r.X+r.W > panel.X+panel.W+1 || r.Y+r.H > panel.Y+panel.H+1 {
			t.Errorf("%s leaves %s: control=%+v panel=%+v", label, dialog, r, panel)
		}
	}
}

func TestDialogBLayoutsKeepActionsVisible(t *testing.T) {
	for _, size := range [][2]int{{1200, 800}, {600, 520}, {420, 460}, {740, 360}} {
		for _, screen := range []string{"templates", "new-worker", "picker"} {
			t.Run(fmt.Sprintf("%s/%dx%d", screen, size[0], size[1]), func(t *testing.T) {
				a := dialogBFixture(screen)
				tt := ui.NewTester(a.View, size[0], size[1])
				tt.Frame()
				switch screen {
				case "templates":
					requireDialogBounds(t, tt, "templates dialog", "close", "refresh templates", "install templates", "template choices", "template details")
				case "new-worker":
					requireDialogBounds(t, tt, "new worker dialog", "cancel", "start", "name", "kind", "host", "cwd", "browse cwd", "task")
				case "picker":
					requireDialogBounds(t, tt, "path picker dialog", "close path picker", "choose path", "refresh path picker", "parent directory", "picker directory", "confirm path value")
				}
			})
		}
	}
}

func TestDialogBTemplateSelectionAndBusyRules(t *testing.T) {
	a := dialogBFixture("templates")
	state := a.templates["devbox"]
	var installDisabled bool
	view := func(c *ui.Context) {
		a.View(c)
		// The same predicate controls the production install button.
		installDisabled = !installEnabled(summarizePrecheck(state.precheck, state.homeErr), state.loading, state.installing)
	}
	tt := ui.NewTester(view, 1200, 800)
	tt.Frame()
	if state.selected != TemplatePi || !installDisabled {
		t.Fatalf("failed read selection=%s disabled=%v", state.selected, installDisabled)
	}
	if !tt.HasText("permission denied (EACCES)") || !tt.HasText(TemplatePath("/home/dev", TemplatePi)) {
		t.Fatal("selected failure must show the real path and error")
	}
	if err := tt.Click("select template codex"); err != nil {
		t.Fatal(err)
	}
	if state.selected != TemplateCodex || !installDisabled {
		t.Fatal("selecting missing template changed install eligibility")
	}
	if err := tt.Click("select template claude"); err != nil {
		t.Fatal(err)
	}
	if state.selected != TemplateClaude {
		t.Fatal("installed template cannot be selected")
	}
	state.precheck.Statuses = state.precheck.Statuses[:2]
	tt.Frame()
	if installDisabled {
		t.Fatal("missing-only precheck did not enable installation")
	}
	state.loading = true
	tt.Frame()
	if !installDisabled {
		t.Fatal("refresh did not disable installation")
	}
}

func TestDialogBWorkerReadOnlyPathAndNestedPicker(t *testing.T) {
	a := dialogBFixture("new-worker")
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.Focused("name") {
		t.Fatal("worker name lost initial keyboard focus")
	}
	if err := tt.Click("cwd"); err != nil {
		t.Fatal(err)
	}
	tt.Type("/typed")
	if a.newWorker.Cwd != dialogBPath {
		t.Fatal("read-only directory accepted typing")
	}
	// Exercise the real browse button with a disconnected, in-memory client.
	// It can report a connection error but cannot reach any real service.
	a.hc = hc.New(hc.Options{})
	defer a.hc.Close()
	tt.Frame()
	if err := tt.Click("browse cwd"); err != nil {
		t.Fatal(err)
	}
	if !a.pathPicker.open || a.pathPicker.on != "devbox" || !a.newWorkerOpen {
		t.Fatalf("remote nested picker: %+v", a.pathPicker)
	}
	tt.Key(0, ui.KeyEscape)
	if a.pathPicker.open || !a.newWorkerOpen || a.newWorker.Cwd != dialogBPath {
		t.Fatal("picker cancellation changed or closed the worker form")
	}
}

func TestDialogBPickerSelectionConfirmationAndNavigation(t *testing.T) {
	a := dialogBFixture("picker")
	a.newWorker.Cwd = "/old"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if err := tt.Click("path entry internal"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("choose path"); err != nil {
		t.Fatal(err)
	}
	if a.pathPicker.open || a.newWorker.Cwd != dialogBPath {
		t.Fatal("confirmation used the selected row instead of the entered directory")
	}
	for _, label := range []string{"location /home/dev/work", "breadcrumb /home/dev/work"} {
		a = dialogBFixture("picker")
		tt = ui.NewTester(a.View, 1200, 800)
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		if a.pathPicker.path != "/home/dev/work" || a.pathPicker.on != "devbox" || a.newWorker.Cwd != dialogBPath {
			t.Fatalf("navigation changed target or form: %+v", a.pathPicker)
		}
	}
}
