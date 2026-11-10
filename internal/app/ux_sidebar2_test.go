package app

import (
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/transcript"
)

// sidebarUXFixture has two projects, one conversation in each, one run and
// one connected machine, so every sidebar section draws.
func sidebarUXFixture(t *testing.T) (*App, *ui.Tester, *chatState, *chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.projects = []Project{
		{ID: "p1", Name: "jijm", Path: "/code/jijm"},
		{ID: "p2", Name: "web", Machine: "box", Path: "/srv/web"},
	}
	a.projectsLoaded = true
	alpha, beta := newChatState("alpha", "p1"), newChatState("beta", "p2")
	alpha.meta.Updated, beta.meta.Updated = 2_000, 1_000
	a.chats = []*chatState{alpha, beta}
	a.activeChatID = alpha.meta.ID
	a.loadActiveMirror(alpha)
	a.selectedProjectID = "p1"
	a.runs = []Run{{
		ID: "run-1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working",
		ChatID: alpha.meta.ID, Project: "p1",
		CreatedMS: uint64(time.Now().Add(-5 * time.Minute).UnixMilli()),
	}}
	a.machines = []Machine{{Name: "local", Local: true, State: "connected"}}
	// These tests exercise the opened Runs section; its folded default is
	// covered by sidebar_runs_collapse_test.go.
	a.sidebarView().runsOpen = true
	tt := ui.NewTester(a.View, 1100, 720)
	return a, tt, alpha, beta
}

func sidebarPixel(tt *ui.Tester, r ui.Rect) color.RGBA {
	img := tt.Image()
	return img.RGBAAt(int(r.X+3), int(r.Y+r.H/2))
}

// sidebarSameColor compares a rendered pixel with a theme color, whose
// backing image is straight sRGB like ui.Color's fields.
func sidebarSameColor(px color.RGBA, c ui.Color) bool {
	return px.R == c.R && px.G == c.G && px.B == c.B && px.A == c.A
}

func requireSidebarRect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s missing: %q", label, tt.Texts())
	}
	return r
}

func TestSidebarUXNewSessionEntryStartsAndFocuses(t *testing.T) {
	a, tt, _, beta := sidebarUXFixture(t)
	before := len(a.chats)
	if err := tt.Click("new session sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.chats) != before+1 || a.active() == nil {
		t.Fatalf("new session button did not create one chat: %d -> %d", before, len(a.chats))
	}
	if !tt.Focused("message") {
		t.Fatal("a new session did not focus the composer")
	}

	before = len(a.chats)
	tt.Key(ui.Cmd|ui.Shift, ui.KeyN)
	tt.Frame()
	if len(a.chats) != before+1 {
		t.Fatalf("Cmd+Shift+N did not create a chat: %d -> %d", before, len(a.chats))
	}

	// Cmd+N follows the active chat, not the project last selected in the
	// sidebar: beta lives in p2 while selectedProjectID is still p1.
	a.activeChatID = beta.meta.ID
	a.loadActiveMirror(beta)
	tt.Frame()
	before = len(a.chats)
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Frame()
	if len(a.chats) != before+1 || a.active().meta.ProjectID != "p2" {
		t.Fatalf("Cmd+N did not start a chat in the active project: %d -> %d, project %q",
			before, len(a.chats), a.active().meta.ProjectID)
	}
}

func TestSidebarUXFilterKeyboardWalksChatsAndRuns(t *testing.T) {
	a, tt, alpha, beta := sidebarUXFixture(t)
	a.activeChatID = beta.meta.ID
	a.loadActiveMirror(beta)
	a.sidebarFilter = "a"
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !tt.Focused("filter") {
		t.Fatal("Cmd+K did not focus the sidebar filter")
	}
	tt.Key(0, ui.KeyDown)
	if state := a.sidebarView(); !state.navOn || state.navIdx != 0 {
		t.Fatalf("first Down did not choose the first visible row: %+v", state)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.active() != alpha {
		t.Fatalf("Enter opened %v, want alpha", a.active())
	}
	if !tt.Focused("message") {
		t.Fatal("opening a conversation from the filter did not focus the composer")
	}

	a.sidebarFilter = "fix"
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.selectedRun != "run-1" || !a.cardOpen("run-1") {
		t.Fatalf("Enter did not open the filtered run: selected=%q open=%v", a.selectedRun, a.cardOpen("run-1"))
	}

	a.sidebarFilter = "a"
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.sidebarFilter != "" || !tt.Focused("message") {
		t.Fatalf("Esc left filter=%q focused=%v", a.sidebarFilter, tt.Focused("message"))
	}
}

func TestSidebarUXEmptyFilterKeepsArrowKeys(t *testing.T) {
	a, tt, alpha, _ := sidebarUXFixture(t)
	a.sidebarFilter = ""
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !tt.Focused("filter") {
		t.Fatal("Cmd+K did not focus the filter")
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if a.active() != alpha || a.sidebarView().navOn {
		t.Fatal("an empty filter turned the arrows into sidebar navigation")
	}
}

func TestSidebarUXSectionLabelsAndCounts(t *testing.T) {
	_, tt, _, _ := sidebarUXFixture(t)
	tt.Frame()
	for _, text := range []string{"项目", "会话", "运行", "机器"} {
		if !tt.HasText(text) {
			t.Fatalf("section label %q missing: %q", text, tt.Texts())
		}
	}
	for _, label := range []string{"project section icon", "chats section", "runs section", "machines section"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing: %q", label, tt.Texts())
		}
	}
	if !tt.HasText("已连接") {
		t.Fatalf("machine state is not Chinese: %q", tt.Texts())
	}
}

func TestSidebarUXMachineRowsActAndExplain(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	if err := tt.Click("machine local"); err != nil {
		t.Fatal(err)
	}
	if !a.templateModalOpen || a.templateModalOn != localTemplateKey {
		t.Fatal("clicking a machine row did not open its template dialog")
	}
	a.templateModalOpen = false

	a.machines = []Machine{{Name: "box", State: "needs_login", Why: "token expired"}}
	tt.Frame()
	if !tt.HasText("需要登录") {
		t.Fatalf("needs_login is not shown in Chinese: %q", tt.Texts())
	}
	tip := machineTip(a.machines[0])
	for _, want := range []string{"需要登录", "needs_login", "token expired", "hc login"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("machine tooltip %q lacks %q", tip, want)
		}
	}

	a.machines = nil
	tt.Frame()
	if !tt.HasText("没有机器") || !tt.HasText("hc 未连接") {
		t.Fatalf("empty machines lack a reason: %q", tt.Texts())
	}
}

func TestSidebarUXProjectFoldsFromContextMenuAndAlignsChats(t *testing.T) {
	a, tt, alpha, beta := sidebarUXFixture(t)
	tt.Frame()
	if !tt.HasText("chat row alpha") {
		t.Fatalf("projects start folded: %q", tt.Texts())
	}
	selected := a.selectedProjectID
	if err := tt.RightClick("sidebar project jijm"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, item := range []string{"折叠项目", "删除"} {
		found := false
		for _, label := range menu {
			if label == item {
				found = true
			}
		}
		if !found {
			t.Fatalf("project context menu lacks %q: %v", item, menu)
		}
	}
	if err := tt.ChooseMenuItem("折叠项目"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("chat row alpha") {
		t.Fatal("the context menu did not fold the project")
	}
	if a.selectedProjectID != selected {
		t.Fatal("folding a project changed the selection")
	}
	if !tt.HasText("chat row beta") {
		t.Fatal("folding one project hid another")
	}
	tt.Frame()
	if tt.HasText("chat row alpha") {
		t.Fatal("folded state did not persist across frames")
	}
	if _, ok := tt.Find("toggle project jijm"); ok {
		t.Fatal("the project row regained a chevron")
	}
	if _, ok := tt.Find("project icon p1"); ok {
		t.Fatal("the project row regained a folder glyph")
	}

	if err := tt.Click("sidebar project jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("chat row alpha") || a.selectedProjectID != "p1" {
		t.Fatal("clicking the project row did not select and expand it")
	}
	if _, ok := tt.Find("chat icon " + alpha.meta.ID); ok {
		t.Fatal("the chat row regained its conversation glyph")
	}
	status := requireSidebarRect(t, tt, "chat status "+beta.meta.ID)
	run := requireSidebarRect(t, tt, "run icon run-1")
	if math.Abs(float64(status.X-run.X)) > 0.01 {
		t.Fatalf("chat status at %.1f is not in the run icon column at %.1f", status.X, run.X)
	}
}

func TestSidebarUXSelectionUsesOneLook(t *testing.T) {
	a, tt, _, beta := sidebarUXFixture(t)
	a.selectedRun = "run-1"
	tt.Frame()
	project := requireSidebarRect(t, tt, "sidebar project jijm")
	chat := requireSidebarRect(t, tt, "chat row alpha")
	run := requireSidebarRect(t, tt, "run row fix-auth")
	pc, cc, rc := sidebarPixel(tt, project), sidebarPixel(tt, chat), sidebarPixel(tt, run)
	want := lightAppearance.SurfacePressed
	if !sidebarSameColor(pc, want) || !sidebarSameColor(cc, want) || !sidebarSameColor(rc, want) {
		t.Fatalf("selected rows are not the shared fill: project=%v chat=%v run=%v",
			sidebarSameColor(pc, want), sidebarSameColor(cc, want), sidebarSameColor(rc, want))
	}

	r := requireSidebarRect(t, tt, "chat row "+beta.meta.Title)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	hover := sidebarPixel(tt, requireSidebarRect(t, tt, "chat row "+beta.meta.Title))
	if sidebarSameColor(hover, want) {
		t.Fatal("hover is indistinguishable from selection")
	}
	if !sidebarSameColor(hover, lightAppearance.SurfaceHover) {
		t.Fatalf("hover is not the shared hover fill: %v", sidebarSameColor(hover, lightAppearance.SurfaceHover))
	}
}

func TestSidebarUXStatusWordsAreChinese(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	alpha := newChatState("chat 7", "")
	a.chats = append(a.chats, alpha)
	tt.Frame()
	if !tt.HasText("新会话") {
		t.Fatalf("chat 7 is not shown as 新会话: %q", tt.Texts())
	}
	if alpha.meta.Title != "chat 7" {
		t.Fatalf("display changed the saved title to %q", alpha.meta.Title)
	}

	for _, sample := range []struct{ state, want string }{
		{"connected", "已连接"},
		{"needs_login", "需要登录"},
		{"unreachable", "不可达"},
		{"connecting", "连接中"},
	} {
		tip := machineTip(Machine{Name: "m", State: sample.state})
		if !strings.Contains(tip, sample.want) || !strings.Contains(tip, sample.state) {
			t.Fatalf("machineTip(%q) = %q", sample.state, tip)
		}
	}
	tip := statusTip(Run{Status: "blocked", StatusKind: "permission", StatusMsg: "allow?"})
	for _, want := range []string{"阻塞", "blocked", "需要批准", "permission", "allow?"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("statusTip lacks %q: %q", want, tip)
		}
	}
	if got := sidebarChatTitle("chat 12"); got != "新会话" {
		t.Fatalf("sidebarChatTitle(chat 12) = %q", got)
	}
	if got := sidebarChatTitle("release"); got != "release" {
		t.Fatalf("sidebarChatTitle(release) = %q", got)
	}
}

func TestSidebarUXRowsShareGeometry(t *testing.T) {
	_, tt, _, _ := sidebarUXFixture(t)
	tt.Frame()
	for _, label := range []string{
		"project section row", "chats section row", "runs section row", "machines section row",
		"sidebar project jijm", "chat row alpha", "run row fix-auth", "machine local",
	} {
		r := requireSidebarRect(t, tt, label)
		if math.Abs(float64(r.H-sidebarRowHeight)) > 0.01 {
			t.Fatalf("%s height = %v, want %v", label, r.H, sidebarRowHeight)
		}
	}
	for _, label := range []string{
		"project section icon", "chats section", "runs section", "machines section",
		"chat working alpha", "run icon run-1", "machine icon local",
	} {
		r := requireSidebarRect(t, tt, label)
		if r.W != sidebarIconCell || r.H != sidebarIconCell {
			t.Fatalf("%s = %vx%v, want %vx%v", label, r.W, r.H, sidebarIconCell, sidebarIconCell)
		}
	}
	base := requireSidebarRect(t, tt, "project section icon").X
	for _, label := range []string{"chats section", "runs section", "machines section",
		"chat working alpha", "run icon run-1", "machine icon local"} {
		if x := requireSidebarRect(t, tt, label).X; x != base {
			t.Fatalf("%s starts at %.1f, project section at %.1f", label, x, base)
		}
	}
}

func TestSidebarUXFilterFindsPromptRunAndProjectDetails(t *testing.T) {
	a, tt, alpha, beta := sidebarUXFixture(t)
	a.sidebarView().collapsed["p1"] = true
	alpha.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "a needle prompt"}}
	alpha.touchItems()
	a.loadActiveMirror(alpha)

	a.sidebarFilter = "needle"
	tt.Frame()
	if !tt.HasText("chat row alpha") {
		t.Fatalf("a prompt match stayed hidden in the folded project: %q", tt.Texts())
	}

	a.sidebarFilter = "fix-auth"
	tt.Frame()
	if tt.HasText("chat row alpha") || !tt.HasText("run row fix-auth") {
		t.Fatalf("run-card title did not match: %q", tt.Texts())
	}

	a.sidebarFilter = "box"
	tt.Frame()
	if !tt.HasText("sidebar project web") || !tt.HasText("chat row beta") {
		t.Fatalf("project host did not match: %q", tt.Texts())
	}

	a.sidebarFilter = "/srv/web"
	tt.Frame()
	if !tt.HasText("sidebar project web") {
		t.Fatalf("project path did not match: %q", tt.Texts())
	}
	if beta.meta.Title != "beta" {
		t.Fatal("filtering changed a chat title")
	}
}

func TestSidebarUXToolGroupShowsFailuresAndAge(t *testing.T) {
	a, tt, alpha, _ := sidebarUXFixture(t)
	at := time.Now().Add(-2 * time.Minute)
	alpha.items = []ChatItem{
		{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "false-cmd",
			ToolDone: true, ToolOK: false, Time: at},
		{ID: "t2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "true-cmd",
			ToolDone: true, ToolOK: true, Time: at},
	}
	alpha.touchItems()
	a.loadActiveMirror(alpha)
	tt.Frame()
	group := "tool group 2 true-cmd"
	if _, ok := tt.Find(group); !ok {
		t.Fatalf("%s missing: %q", group, tt.Texts())
	}
	if !tt.HasText("1 个失败") || !tt.HasText("2 分钟前") {
		t.Fatalf("failure count or age missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool group disclosure"); !ok {
		t.Fatalf("tool group has no disclosure arrow: %q", tt.Texts())
	}
	if tip := chatToolGroupFailureTip(alpha.items); !strings.Contains(tip, "false-cmd") {
		t.Fatalf("failure tooltip lacks the failed command: %q", tip)
	}
	if err := tt.Click(group); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("tool group disclosure"); !ok {
		t.Fatalf("disclosure arrow disappeared when opened: %q", tt.Texts())
	}
}

func TestSidebarUXRunCardShowsAge(t *testing.T) {
	a, tt, alpha, _ := sidebarUXFixture(t)
	alpha.items = []ChatItem{{ID: "run:run-1", Kind: ChatRun, RunID: "run-1"}}
	alpha.touchItems()
	a.loadActiveMirror(alpha)
	tt.Frame()
	if _, ok := tt.Find("run age run-1"); !ok {
		t.Fatalf("run card age missing: %q", tt.Texts())
	}
	if a.runs[0].age(time.Now()) != "5m" || a.runs[0].ageTip() == "" {
		t.Fatalf("run card age is not the run's creation age: %q", tt.Texts())
	}
}

func TestSidebarUXRunCardUsesSharedActionRow(t *testing.T) {
	a, tt, alpha, _ := sidebarUXFixture(t)
	alpha.items = []ChatItem{{ID: "run:run-1", Kind: ChatRun, RunID: "run-1"}}
	alpha.touchItems()
	a.loadActiveMirror(alpha)
	tt.Frame()
	if err := tt.Click("run row fix-auth"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	for _, label := range []string{
		"refresh worker screen", "send worker message", "interrupt worker", "more worker actions",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("shared run action row lacks %s: %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("open worker terminal"); ok {
		t.Fatal("the old eight-icon run action row is still drawn")
	}
}

func TestSidebarUXOutboxChipExplainsQueue(t *testing.T) {
	_, tt, alpha, _ := sidebarUXFixture(t)
	alpha.sending = true
	alpha.pending = []pendingTurn{{text: "first queued"}, {text: "second queued"}}
	tt.Frame()
	label, tip := chatOutboxStatus(alpha)
	if label != "发送中 · 排队中 2 条" {
		t.Fatalf("outbox label = %q", label)
	}
	if !tt.HasText("排队中 2 条") {
		t.Fatalf("outbox chip missing: %q", tt.Texts())
	}
	for _, want := range []string{"first queued", "second queued"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("outbox tooltip %q lacks %q", tip, want)
		}
	}
}

func TestSidebarUXChatRowsKeepTheirTime(t *testing.T) {
	at := time.Date(2026, 11, 9, 14, 32, 5, 0, time.Local)
	items := historyItems([]transcript.Item{
		{UUID: "u1", Role: "user", Text: "hello", Time: at},
		{UUID: "a1", Role: "assistant", Text: "hi", Time: at.Add(time.Second)},
	})
	if len(items) != 2 || !items[0].Time.Equal(at) || !items[1].Time.Equal(at.Add(time.Second)) {
		t.Fatalf("replayed rows lost their timestamps: %+v", items)
	}

	settingsFile(t)
	a := New("")
	chat := a.active()
	a.appendChatItem(chat, ChatItem{ID: "live", Kind: ChatUser, Text: "now"})
	if len(chat.items) == 0 || chat.items[len(chat.items)-1].Time.IsZero() {
		t.Fatal("a live row was not stamped")
	}
}
