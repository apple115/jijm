package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// hoverTip rests the pointer on a named element long enough for its
// tooltip to show in the next frame.
func hoverTip(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no element %q: %q", label, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
}

// Modal headers name themselves in words, not only in an icon's
// accessibility label.
func TestDialogHeadersShowVisibleTitles(t *testing.T) {
	t.Run("settings", func(t *testing.T) {
		a := managementFixture("settings", "light")
		a.post = func(func()) {}
		tt := ui.NewTester(a.View, 1200, 800)
		tt.Frame()
		if !tt.HasText("设置") {
			t.Fatalf("settings header has no visible title: %q", tt.Texts())
		}
	})
	t.Run("templates", func(t *testing.T) {
		a := New("")
		state := a.templateState("devbox")
		state.checked, state.home = true, "/home/dev"
		state.precheck = TemplatePrecheck{On: "devbox", Statuses: []TemplateStatus{
			{Kind: TemplateClaude, Path: TemplatePath("/home/dev", TemplateClaude)},
		}}
		a.templateModalOn, a.templateModalOpen = "devbox", true
		tt := ui.NewTester(a.View, 1000, 700)
		tt.Frame()
		if !tt.HasText("模板") {
			t.Fatalf("templates header has no visible title: %q", tt.Texts())
		}
	})
	t.Run("pairing", func(t *testing.T) {
		a := New("")
		a.mobilePairing.open = true
		tt := ui.NewTester(a.View, 1000, 700)
		tt.Frame()
		if !tt.HasText("配对设备") {
			t.Fatalf("pairing header has no visible title: %q", tt.Texts())
		}
		info, ok := tt.Access("device name")
		if !ok || info.Placeholder != "设备名称" {
			t.Fatalf("device name placeholder = %+v, ok=%v", info, ok)
		}
		if _, ok := tt.Find("new device"); !ok {
			t.Fatalf("pairing has no labeled new device action: %q", tt.Texts())
		}
	})
	t.Run("new worker", func(t *testing.T) {
		a := dialogBFixture("new-worker")
		tt := ui.NewTester(a.View, 1200, 800)
		tt.Frame()
		for _, want := range []string{"新建 worker", "名称", "类型", "机器", "工作目录", "任务", "创建"} {
			if !tt.HasText(want) {
				t.Errorf("new worker form missing %q: %q", want, tt.Texts())
			}
		}
		info, ok := tt.Access("task")
		if !ok || !strings.Contains(info.Placeholder, "第一条消息") {
			t.Fatalf("task placeholder = %+v, ok=%v", info, ok)
		}
	})
	t.Run("rename", func(t *testing.T) {
		a := New("")
		c := activeChat(t, a)
		a.openRename(renameChatKind, c.meta.ID, c.meta.Title)
		tt := ui.NewTester(a.View, 1000, 700)
		tt.Frame()
		if !tt.HasText("重命名") {
			t.Fatalf("rename has no visible title: %q", tt.Texts())
		}
	})
}

// A chat waiting on a person exposes a per-chat pending label and the
// reason in its tooltip; a working or merely blocked worker says so too.
func TestChatSidebarShowsWorkerActivity(t *testing.T) {
	newFixture := func() (*App, []*chatState, *ui.Tester) {
		a := New("")
		chats := loadedChats(a, "alpha", "beta")
		tt := ui.NewTester(a.View, 1200, 800)
		return a, chats, tt
	}

	t.Run("question", func(t *testing.T) {
		a, chats, tt := newFixture()
		chats[1].items = []ChatItem{{
			ID: "q1", Kind: ChatPermission, PermissionState: permissionPending,
			Questions: []ChatQuestion{{Header: "范围", Question: "改哪些文件？"}},
		}}
		chats[1].touchItems()
		tt.Frame()
		if _, ok := tt.Find("chat needs answer beta"); !ok {
			t.Fatalf("the row has no pending question label: %q", tt.Texts())
		}
		hoverTip(t, tt, "chat needs answer beta")
		if !tt.HasText("需要你回答") {
			t.Fatalf("question tooltip missing: %q", tt.Texts())
		}
		_ = a
	})

	t.Run("permission", func(t *testing.T) {
		a, chats, tt := newFixture()
		chats[1].items = []ChatItem{{
			ID: "p1", Kind: ChatPermission, PermissionState: permissionPending,
		}}
		chats[1].touchItems()
		a.runs = []Run{{ID: "r1", ChatID: chats[1].meta.ID, State: "live", Status: "blocked", StatusKind: "permission"}}
		tt.Frame()
		if _, ok := tt.Find("chat needs approval beta"); !ok {
			t.Fatalf("the row has no pending approval label: %q", tt.Texts())
		}
	})

	t.Run("blocked worker", func(t *testing.T) {
		a, chats, tt := newFixture()
		a.runs = []Run{{
			ID: "r1", ChatID: chats[1].meta.ID, State: "live", Status: "blocked",
			StatusKind: "permission", StatusMsg: "needs approval for Bash",
		}}
		tt.Frame()
		if _, ok := tt.Find("chat blocked beta"); !ok {
			t.Fatalf("the row has no blocked label: %q", tt.Texts())
		}
		hoverTip(t, tt, "chat blocked beta")
		if !tt.HasText("needs approval for Bash") {
			t.Fatalf("blocked tooltip missing: %q", tt.Texts())
		}
	})

	t.Run("working", func(t *testing.T) {
		a, chats, tt := newFixture()
		a.runs = []Run{{ID: "r1", ChatID: chats[1].meta.ID, State: "live", Status: "working"}}
		tt.Frame()
		if _, ok := tt.Find("chat working beta"); !ok {
			t.Fatalf("the row has no working label: %q", tt.Texts())
		}
	})

	t.Run("one spinner", func(t *testing.T) {
		a, chats, tt := newFixture()
		chats[1].orchWorking = true
		a.runs = []Run{{ID: "r1", ChatID: chats[1].meta.ID, State: "live", Status: "working"}}
		tt.Frame()
		// The row draws the worker state only; the orchestrator spinner is
		// the idle branch's fallback, so this row shows exactly one spinner.
		if _, ok := tt.Find("chat working beta"); !ok {
			t.Fatal("the working worker lost its spinner")
		}
	})
}

// Destructive confirmations share one footer: 取消 takes the initial
// focus, and the danger action is disabled with its reason in view when
// the write is known to refuse.
func TestDestructiveConfirmationFocusAndRefusal(t *testing.T) {
	t.Run("chat delete", func(t *testing.T) {
		a := New("")
		loadedChats(a, "alpha", "beta")
		tt := ui.NewTester(a.View, 1100, 720)
		b := a.chatByID(a.chats[1].meta.ID)
		if b == nil {
			t.Fatal("no chat")
		}
		a.requestDeleteChat(b.meta.ID)
		tt.Frame()
		if !tt.Focused("cancel delete") {
			t.Fatalf("cancel does not take the initial focus: %q", tt.Texts())
		}
		info, ok := tt.Access("confirm delete action")
		if !ok || info.Disabled {
			t.Fatalf("delete action = %+v, ok=%v", info, ok)
		}
	})

	t.Run("busy project", func(t *testing.T) {
		a := New("")
		a.projects = testProjects()
		a.projectsLoaded = true
		a.selectedProjectID = "abcdef01"
		a.orchWorking = true
		a.requestDeleteProject("abcdef01")
		tt := ui.NewTester(a.View, 1100, 720)
		tt.Frame()
		if !tt.HasText("编排器运行中，先结束它再删除当前项目") {
			t.Fatalf("refusal reason missing: %q", tt.Texts())
		}
		info, ok := tt.Access("confirm delete action")
		if !ok || !info.Disabled {
			t.Fatalf("busy project delete action = %+v, ok=%v", info, ok)
		}
		if !tt.Focused("cancel delete") {
			t.Fatal("cancel does not take the initial focus")
		}
	})
}

func TestRenameValidatesInPlaceWithoutTruncating(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.chatsLoaded = true
	a.openRename(renameChatKind, c.meta.ID, c.meta.Title)
	tt := ui.NewTester(a.View, 1000, 700)
	tt.Frame()

	a.renameDialog.name = "   "
	tt.Frame()
	if err := tt.Click("confirm rename"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || a.renameDialog.err != "名称不能为空" {
		t.Fatalf("empty name: open=%v err=%q", a.renameDialog.open, a.renameDialog.err)
	}
	if !tt.HasText("名称不能为空") || len(a.notices) != 0 {
		t.Fatalf("inline error missing or a toast was used: %q notices=%+v", tt.Texts(), a.notices)
	}

	long := strings.Repeat("长", maxChatTitleRunes+1)
	a.renameDialog.name = long
	tt.Frame()
	if !tt.HasText("65 / 64") {
		t.Fatalf("character counter missing: %q", tt.Texts())
	}
	if err := tt.Click("confirm rename"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || c.meta.Title != "chat 1" {
		t.Fatalf("long name changed the title: open=%v title=%q", a.renameDialog.open, c.meta.Title)
	}
	if !tt.HasText("名称最多 64 个字符") {
		t.Fatalf("limit missing: %q", tt.Texts())
	}
}

func TestSettingsMobilePortCommitsOnClose(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.mobileHost.Config.Port = 47123
	a.openSettings()
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	r, ok := tt.Find("settings content")
	if !ok {
		t.Fatal("missing settings content")
	}
	tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 10000)
	tt.Frame()
	if err := tt.Click("mobile port"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("47124")
	tt.Frame()
	if a.mobileHost.Config.Port != 47123 {
		t.Fatalf("typing applied before the field was committed: %d", a.mobileHost.Config.Port)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen {
		t.Fatal("settings stayed open")
	}
	if a.mobileHost.Config.Port != 47124 {
		t.Fatalf("port draft was discarded on close: %d", a.mobileHost.Config.Port)
	}
}

func TestPairingResetAsksWithTheDeviceCount(t *testing.T) {
	mobileConfigFile(t)
	a := New("")
	a.mobileHost.Config.Port = remote.DefaultPort
	a.mobileHost.Config.Devices = []remote.Device{{ID: "dev-1", Name: "iPhone"}}
	a.mobilePairing = mobilePairingState{open: true}
	tt := ui.NewTester(a.View, 1000, 700)
	tt.Frame()
	if err := tt.Click("reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.mobilePairing.resetOpen {
		t.Fatal("reset did not ask first")
	}
	if !tt.HasText("移除全部 1 台设备？") {
		t.Fatalf("confirmation does not name the count: %q", tt.Texts())
	}
	if !tt.Focused("cancel reset pairing") {
		t.Fatal("cancel does not take the initial focus")
	}
	if err := tt.Click("cancel reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.mobileHost.Config.Devices) != 1 || a.mobilePairing.resetOpen {
		t.Fatalf("cancel changed the devices: %+v", a.mobileHost.Config.Devices)
	}
	if err := tt.Click("reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("confirm reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.mobileHost.Config.Devices) != 0 || a.mobilePairing.resetOpen {
		t.Fatalf("reset left devices=%+v open=%v", a.mobileHost.Config.Devices, a.mobilePairing.resetOpen)
	}
}

func TestTemplatesDescribeKindsAndKeepInstallErrors(t *testing.T) {
	a := New("")
	state := a.templateState("devbox")
	state.checked, state.home = true, "/home/dev"
	state.precheck = TemplatePrecheck{On: "devbox", Statuses: []TemplateStatus{
		{Kind: TemplateClaude, Path: TemplatePath("/home/dev", TemplateClaude)},
		{Kind: TemplateCodex, Path: TemplatePath("/home/dev", TemplateCodex), Missing: true},
		{Kind: TemplatePi, Path: TemplatePath("/home/dev", TemplatePi)},
	}}
	a.templateModalOn, a.templateModalOpen = "devbox", true
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.HasText("Claude Code 的启动模板") {
		t.Fatalf("template descriptions missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("install missing templates"); !ok {
		t.Fatalf("missing template has no labeled action: %q", tt.Texts())
	}

	state.installErr = "模板安装失败：write template jijm-codex.md: disk full"
	tt.Frame()
	if !tt.HasText("disk full") {
		t.Fatalf("install error is not visible in the details pane: %q", tt.Texts())
	}
	state.installErr = ""
	tt.Frame()
	if tt.HasText("disk full") {
		t.Fatal("install error survived an explicit action")
	}
}

func TestSettingsLabelsModelAndAppearance(t *testing.T) {
	a := managementFixture("settings", "light")
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	for _, want := range []string{"模型", "外观", "默认（CLI 默认模型）"} {
		if !tt.HasText(want) {
			t.Errorf("settings row missing %q: %q", want, tt.Texts())
		}
	}
}
