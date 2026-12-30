package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/chatengine"
	"jijm/internal/core"
	jui "jijm/internal/ui"
)

func TestChatEngineGlyphs(t *testing.T) {
	for id, want := range map[chatengine.ID]*ui.SVG{
		chatengine.Claude: jui.IconClaude,
		chatengine.Codex:  jui.IconCodex,
		chatengine.Pi:     jui.IconPi,
		chatengine.Agy:    jui.IconAntigravity,
	} {
		glyph, _, ok := chatEngineGlyph(string(id), false)
		if !ok || glyph != want {
			t.Errorf("chatEngineGlyph(%q) = %v, %v; want the engine mark", id, glyph, ok)
		}
	}
}

func TestChatHeaderShowsEngineIcon(t *testing.T) {
	a, _, _ := composerFixture(t)
	chat := a.active()
	chat.meta.Engine = "codex"
	tt := ui.NewTester(a.chatHeader, float32(900), float32(jui.ChatHeaderHeight))
	tt.Frame()
	if _, ok := tt.Find("chat engine icon"); !ok {
		t.Fatalf("desktop chat header shows no engine icon: %q", tt.Texts())
	}
	chat.meta.Engine = "pi"
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat engine icon"); !ok {
		t.Fatalf("chat header lost the engine icon after switching engine: %q", tt.Texts())
	}
}

func TestMobileChatHeaderShowsEngineIcon(t *testing.T) {
	core.SetAppDataDir(t.TempDir())
	t.Cleanup(func() { core.SetAppDataDir("") })
	a := NewMobile()
	chat := newChatState("Engine title", "p1")
	chat.meta.Engine = "agy"
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: chat.meta.ID})
	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	if _, ok := tt.Find("chat engine icon"); !ok {
		t.Fatalf("phone chat header shows no engine icon: %q", tt.Texts())
	}
	chat.meta.Effort = "high"
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("effort level icon"); !ok {
		t.Fatalf("phone subtitle shows no effort bars icon: %q", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if text == "·" {
			t.Fatalf("phone subtitle still separates segments with a dot: %q", tt.Texts())
		}
	}
	it := ui.NewTester(a.MobileView, 1180, 820)
	it.Frame()
	if _, ok := it.Find("chat engine icon"); !ok {
		t.Fatalf("ipad chat header shows no engine icon: %q", it.Texts())
	}
}

func TestChatToolIconKindByTool(t *testing.T) {
	for _, tc := range []struct {
		name string
		item ChatItem
		want chatRowToolIconKind
	}{
		{"read", ChatItem{Kind: ChatTool, ToolName: "Read"}, chatRowToolIconRead},
		{"read_file", ChatItem{Kind: ChatTool, ToolName: "read_file"}, chatRowToolIconRead},
		{"edit", ChatItem{Kind: ChatTool, ToolName: "Edit"}, chatRowToolIconEdit},
		{"write", ChatItem{Kind: ChatTool, ToolName: "Write"}, chatRowToolIconEdit},
		{"apply_patch", ChatItem{Kind: ChatTool, ToolName: "apply_patch"}, chatRowToolIconEdit},
		{"grep", ChatItem{Kind: ChatTool, ToolName: "Grep"}, chatRowToolIconSearch},
		{"glob", ChatItem{Kind: ChatTool, ToolName: "Glob"}, chatRowToolIconSearch},
		{"ls", ChatItem{Kind: ChatTool, ToolName: "LS"}, chatRowToolIconSearch},
		{"webfetch", ChatItem{Kind: ChatTool, ToolName: "WebFetch"}, chatRowToolIconWeb},
		{"task", ChatItem{Kind: ChatTool, ToolName: "Task"}, chatRowToolIconBot},
		{"subagent", ChatItem{Kind: ChatTool, ToolName: "invoke_subagent"}, chatRowToolIconBot},
		{"todo", ChatItem{Kind: ChatTool, ToolName: "TodoWrite"}, chatRowToolIconPlan},
		{"monitor", ChatItem{Kind: ChatTool, ToolName: "Monitor"}, chatRowToolIconClock},
		{"cron", ChatItem{Kind: ChatTool, ToolName: "CronCreate"}, chatRowToolIconClock},
		{"bash plain", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "git status --short"}, chatRowToolIconPrompt},
		{"bash python", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "python3 scripts/gen.py"}, chatRowToolIconPython},
		{"bash go", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./..."}, chatRowToolIconGo},
		{"bash cargo", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "cargo test"}, chatRowToolIconRust},
		{"bash swift", ChatItem{Kind: ChatTool, ToolName: "run_command", ToolDetail: "swift build"}, chatRowToolIconSwift},
		{"bash node", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "node server.js"}, chatRowToolIconNode},
		{"bash zig", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "zig build"}, chatRowToolIconZig},
		{"bash ruby", ChatItem{Kind: ChatTool, ToolName: "Bash", ToolDetail: "ruby main.rb"}, chatRowToolIconRuby},
		{"unknown tool", ChatItem{Kind: ChatTool, ToolName: "MCPFetch"}, chatRowToolIconUnknown},
	} {
		if got := chatToolIconKind(tc.item); got != tc.want {
			t.Errorf("%s: chatToolIconKind(%s) = %v, want %v", tc.name, tc.item.ToolName, got, tc.want)
		}
	}
}

func TestShellCommandToolIconFirstProgram(t *testing.T) {
	for command, want := range map[string]chatRowToolIconKind{
		"git status":                    chatRowToolIconPrompt,
		"python3 x.py":                  chatRowToolIconPython,
		"/usr/bin/python3.11 x.py":      chatRowToolIconPython,
		"pytest -q":                     chatRowToolIconPython,
		"./script.py":                   chatRowToolIconPython,
		"go vet ./...":                  chatRowToolIconGo,
		"cargo build":                   chatRowToolIconRust,
		"swiftc main.swift":             chatRowToolIconSwift,
		"bun run dev":                   chatRowToolIconCode,
		"make test":                     chatRowToolIconCode,
		"FOO=1 go test ./...":           chatRowToolIconGo,
		"cd /tmp/x && go test ./...":    chatRowToolIconGo,
		"cd /tmp/x && python3 s.py":     chatRowToolIconPython,
		"bash scripts/install-local.sh": chatRowToolIconPrompt,
		"":                              chatRowToolIconPrompt,
	} {
		if got := shellCommandToolIcon(command); got != want {
			t.Errorf("shellCommandToolIcon(%q) = %v, want %v", command, got, want)
		}
	}
}

func statusShotChats() []*chatState {
	mk := func(title string) *chatState { return newChatState(title, "p1") }
	py := mk("运行 Python 脚本")
	py.items = []ChatItem{{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "python3 scripts/gen.py"}}
	goRun := mk("运行 Go 测试")
	goRun.items = []ChatItem{{ID: "t2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./..."}}
	rustRun := mk("编译 Rust")
	rustRun.items = []ChatItem{{ID: "t3", Kind: ChatTool, ToolName: "Bash", ToolDetail: "cargo test"}}
	swiftRun := mk("运行 Swift")
	swiftRun.items = []ChatItem{{ID: "t4", Kind: ChatTool, ToolName: "Bash", ToolDetail: "swift build"}}
	approval := mk("等批准删文件")
	approval.items = []ChatItem{{Kind: ChatPermission, PermissionState: permissionPending, ToolName: "Bash", ToolDetail: "rm -rf build/cache"}}
	question := mk("等你回答方案")
	question.items = []ChatItem{{Kind: ChatPermission, PermissionState: permissionPending, Questions: []ChatQuestion{{Question: "Which target?"}}}}
	blocked := mk("worker 被阻塞")
	errChat := mk("上次执行出错")
	errChat.items = []ChatItem{{ID: "e1", Kind: ChatNotice, IsErr: true, Text: "boom"}}
	idle := mk("空闲对话")
	idle.items = []ChatItem{{Kind: ChatAssistant, Text: "done"}}
	return []*chatState{py, goRun, rustRun, swiftRun, approval, question, blocked, errChat, idle}
}

func TestChatStatusIconShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat status icon screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), "build", "chat-status-shots")
	// Desktop sidebar (macOS workbench).
	a, tt := workbenchFixture(t)
	chats := statusShotChats()
	a.chats = append(a.chats, chats...)
	for _, c := range chats[:4] {
		a.runs = append(a.runs, Run{ID: "r-" + c.meta.ID, ChatID: c.meta.ID, State: "live", Status: "working"})
	}
	a.runs = append(a.runs, Run{ID: "r-blocked", ChatID: chats[6].meta.ID, State: "live", Status: "blocked", StatusMsg: "waiting on hc"})
	a.activeChatID = chats[0].meta.ID
	a.publishUI()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	saveStatusShot(t, filepath.Join(dir, "desktop.png"), tt)
	// Phone list (iPhone).
	core.SetAppDataDir(t.TempDir())
	t.Cleanup(func() { core.SetAppDataDir("") })
	m := NewMobile()
	m.projects = []Project{{ID: "p1", Name: "Alpha"}}
	mChats := statusShotChats()
	m.chats = mChats
	m.activeChatID = mChats[0].meta.ID
	for _, c := range mChats[:4] {
		m.runs = append(m.runs, Run{ID: "r-" + c.meta.ID, ChatID: c.meta.ID, State: "live", Status: "working"})
	}
	m.runs = append(m.runs, Run{ID: "r-blocked", ChatID: mChats[6].meta.ID, State: "live", Status: "blocked", StatusMsg: "waiting on hc"})
	pt := ui.NewTester(m.MobileView, 390, 844)
	pt.Frame()
	saveStatusShot(t, filepath.Join(dir, "phone.png"), pt)
	// iPad sidebar beside the chat column.
	it := ui.NewTester(m.MobileView, 1180, 820)
	it.Frame()
	saveStatusShot(t, filepath.Join(dir, "ipad.png"), it)
}

// saveStatusShot is saveShot without the desktop window-size floor, so the
// phone (390pt) and iPad captures can be written at their real sizes.
func saveStatusShot(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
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
	t.Logf("wrote %s", path)
}

func TestRunningChatRowShowsToolInsideRing(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.items = append(chat.items, ChatItem{
		ID: "tool-python", Kind: ChatTool, ToolName: "Bash",
		ToolDetail: "python3 scripts/gen.py",
	})
	a.runs = []Run{{ID: "r1", ChatID: chat.meta.ID, State: "live", Status: "working"}}
	tt.Frame()
	if _, ok := tt.Find("chat status " + chat.meta.ID + " arc"); !ok {
		t.Fatalf("the running row has no rotating arc: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat status " + chat.meta.ID + " tool"); !ok {
		t.Fatalf("the running row shows no tool glyph in the ring: %q", tt.Texts())
	}
}

func TestRunningChatRowWithoutToolLeavesRingCentreEmpty(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	a.runs = []Run{{ID: "r1", ChatID: chat.meta.ID, State: "live", Status: "working"}}
	tt.Frame()
	if _, ok := tt.Find("chat status " + chat.meta.ID); !ok {
		t.Fatalf("the running row has no ring: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat status " + chat.meta.ID + " tool"); ok {
		t.Fatal("a row with no current tool drew a centre glyph")
	}
}

func TestEffortBarsLevel(t *testing.T) {
	for effort, want := range map[string]int{
		"": 0, "inherit": 0, "low": 1, "minimal": 1, "medium": 2,
		"high": 3, "xhigh": 4, "max": 4, "High": 3,
	} {
		if got := effortBarsLevel(effort); got != want {
			t.Errorf("effortBarsLevel(%q) = %d, want %d", effort, got, want)
		}
	}
}

func TestStripRoutingGroup(t *testing.T) {
	if got := stripRoutingGroup("muse · routing group"); got != "muse" {
		t.Fatalf("stripRoutingGroup = %q, want muse", got)
	}
	if got := stripRoutingGroup("opus"); got != "opus" {
		t.Fatalf("stripRoutingGroup changed a plain name: %q", got)
	}
}
