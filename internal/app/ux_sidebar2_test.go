package app

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/transcript"
)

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

	a.sidebarWidth = 280
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	return a, tt, alpha, beta
}

func switchSidebarProject(t *testing.T, tt *ui.Tester, id string) {
	t.Helper()
	switchSidebarProjectAnyWidth(t, tt, id)
}

func sidebarPixel(tt *ui.Tester, r ui.Rect) color.RGBA {
	img := tt.Image()
	return img.RGBAAt(int(r.X+3), int(r.Y+r.H/2))
}

func sidebarSameColor(px color.RGBA, c s.Color) bool {
	return px.R == c.R && px.G == c.G && px.B == c.B && px.A == c.A
}

// sidebarHasGreen reports whether any pixel inside r carries the running
// green hue (antialiased line icons rarely hit the exact brand colour).
func sidebarHasGreen(tt *ui.Tester, r ui.Rect) bool {
	img := tt.Image()
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			px := img.RGBAAt(x, y)
			if int(px.G)-int(px.R) > 20 && int(px.G)-int(px.B) > 10 {
				return true
			}
		}
	}
	return false
}

func sidebarHasRed(tt *ui.Tester, r ui.Rect) bool {
	img := tt.Image()
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			px := img.RGBAAt(x, y)
			if int(px.R)-int(px.G) > 25 && int(px.R)-int(px.B) > 25 {
				return true
			}
		}
	}
	return false
}

func requireSidebarRect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s missing: %q", label, tt.Texts())
	}
	return r
}

func TestSidebarHistoryScroll(t *testing.T) {
	a, tt, _, last := sidebarUXFixture(t)
	for i := range 18 {
		a.chats = append(a.chats, newChatState(fmt.Sprintf("会话 %d", i+1), "p1"))
	}
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	header := requireSidebarRect(t, tt, "workbench chat list header")
	list := requireSidebarRect(t, tt, "workbench chat list scroll")
	row := "chat row " + last.meta.ID
	tt.Scroll(list.Center(), 0, 2000)
	tt.Frame()
	if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
		saveShotCrop(t, filepath.Join(dir, "history.png"), tt, image.Rect(0, 0, 284, 720))
	}
	if got := requireSidebarRect(t, tt, "workbench chat list header"); got != header {
		t.Fatalf("scroll moved header from %+v to %+v", header, got)
	}
	if err := tt.Click(row); err != nil {
		t.Fatalf("last chat unreachable after scrolling: %v", err)
	}
	if a.active() != last {
		t.Fatal("last chat did not open")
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
	header := "turn process 2 steps · 1 failed"
	if _, ok := tt.Find(header); !ok {
		t.Fatalf("%s missing: %q", header, tt.Texts())
	}
	if !tt.HasExactText("2 steps") || !tt.HasText("· 1 failed") {
		t.Fatalf("process failure summary missing: %q", tt.Texts())
	}
	if tt.HasText("true-cmd") {
		t.Fatalf("collapsed process window should hide steps: %q", tt.Texts())
	}
	if tip := chatToolGroupFailureTip(alpha.items); !strings.Contains(tip, "false-cmd") {
		t.Fatalf("failure tooltip lacks the failed command: %q", tip)
	}
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("false-cmd") || !tt.HasText("true-cmd") {
		t.Fatalf("opening the timeline did not reveal the steps: %q", tt.Texts())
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
	if runAge(a.runs[0], time.Now()) != "5m" || runAgeTip(a.runs[0]) == "" {
		t.Fatalf("run card age is not the run's creation age: %q", tt.Texts())
	}
}

func TestSidebarUXRunCardUsesSharedActionRow(t *testing.T) {
	a, tt, alpha, _ := sidebarUXFixture(t)
	alpha.items = []ChatItem{{ID: "run:run-1", Kind: ChatRun, RunID: "run-1"}}
	alpha.touchItems()
	a.loadActiveMirror(alpha)
	tt.Frame()
	if err := tt.Click("run card fix-auth"); err != nil {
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

func TestSidebarMachineHeadersAlwaysShown(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	// gpu has no project/chat in the fixture; it must still be displayed.
	a.machines = append(a.machines, Machine{Name: "gpu", State: "disconnected"})
	tt.Frame()

	local := requireSidebarRect(t, tt, "history machine local")
	box := requireSidebarRect(t, tt, "history machine box")
	requireSidebarRect(t, tt, "history machine gpu")
	jijm := requireSidebarRect(t, tt, "history project p1")
	web := requireSidebarRect(t, tt, "history project p2")
	if !(local.Y < box.Y && local.Y < jijm.Y && jijm.Y < box.Y && box.Y < web.Y) {
		t.Fatalf("machine/project order wrong: local %+v jijm %+v box %+v web %+v", local, jijm, box, web)
	}
	toggle := requireSidebarRect(t, tt, "project toggle p1")
	if toggle.X <= local.X {
		t.Fatalf("project not indented under its machine: machine X %v toggle X %v", local.X, toggle.X)
	}
	for _, want := range []string{"box", machineStatusWord("disconnected"), machineStatusWord("unknown")} {
		if !tt.HasText(want) {
			t.Fatalf("machine header text %q missing: %q", want, tt.Texts())
		}
	}
	// Collapsing a project hides its chats, never its machine header.
	if err := tt.Click("project toggle p1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireSidebarRect(t, tt, "history machine local")
}

func TestSidebarGeneralChatsSplitByMachine(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	genLocal := newChatState("gen local", "")
	genLocal2 := newChatState("gen local 2", "")
	genRemote := newChatState("gen remote", "")
	genRemote.meta.HostID = "remote-host-1"
	a.chats = append(a.chats, genLocal, genLocal2, genRemote)
	tt.Frame()

	var generals []historyGroup
	for _, g := range a.historyGroups() {
		if g.projectID == "" {
			generals = append(generals, g)
		}
	}
	if len(generals) != 2 {
		t.Fatalf("want 2 project-less groups (one per machine), got %+v", generals)
	}
	byMachine := make(map[string]int)
	for _, g := range generals {
		byMachine[g.machine] += len(g.chats)
	}
	if byMachine["local"] != 2 || byMachine["host:remote-host-1"] != 1 {
		t.Fatalf("project-less chats not split by machine: %v", byMachine)
	}

	local := requireSidebarRect(t, tt, "history machine local")
	genLocalRow := requireSidebarRect(t, tt, "history project general:local")
	remote := requireSidebarRect(t, tt, "history machine host:remote-host-1")
	genRemoteRow := requireSidebarRect(t, tt, "history project general:host:remote-host-1")
	if !(local.Y < genLocalRow.Y && genLocalRow.Y < remote.Y && remote.Y < genRemoteRow.Y) {
		t.Fatalf("general groups not nested under their machine: local %+v genLocal %+v remote %+v genRemote %+v", local, genLocalRow, remote, genRemoteRow)
	}
	for _, label := range []string{"history machine new chat local", "history machine new chat host:remote-host-1"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("machine new-chat button %s missing: %q", label, tt.Texts())
		}
		t.Logf("machine new-chat %s rect %+v", label, r)
	}
	// Chat items align their titles with the project name column.
	projName, ok := tt.Find("jijm")
	if !ok {
		t.Fatalf("project name missing: %q", tt.Texts())
	}
	chatTitle, ok := tt.Find("alpha")
	if !ok {
		t.Fatalf("chat title missing: %q", tt.Texts())
	}
	if !nearF(chatTitle.X, projName.X) {
		t.Fatalf("chat title not aligned with project name: title X %v project X %v", chatTitle.X, projName.X)
	}
	if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
		saveShotCrop(t, filepath.Join(dir, "machine-general.png"), tt, image.Rect(0, 0, 284, 720))
	}
	// Collapsing one machine's Chat group leaves the other's chats visible.
	if err := tt.Click("project toggle general:local"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("history project general:host:remote-host-1"); !ok {
		t.Fatalf("remote Chat group gone after collapsing local: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row " + genRemote.meta.ID); !ok {
		t.Fatalf("remote general chat hidden by local collapse: %q", tt.Texts())
	}
}

func TestSidebarMachineHeadersWithRealHostIDs(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	// Real desktop wiring: the local device id is the local host
	// endpoint id, projects and chats carry it as their HostID, and
	// the local machine reports disconnected (hc not connected).
	a.localHostEndpoint = &localHostEndpoint{HostID: "e6963910f70c6a91"}
	for i := range a.projects {
		a.projects[i].HostID = "e6963910f70c6a91"
	}
	for _, c := range a.chats {
		c.meta.HostID = "e6963910f70c6a91"
	}
	gen := newChatState("gen real", "")
	gen.meta.HostID = "e6963910f70c6a91"
	a.chats = append(a.chats, gen)
	tt.Frame()

	local := requireSidebarRect(t, tt, "history machine local")
	genRow := requireSidebarRect(t, tt, "history project general:local")
	jijm := requireSidebarRect(t, tt, "history project p1")
	if !(local.Y < genRow.Y && genRow.Y < jijm.Y) {
		t.Fatalf("real-id order wrong: local %+v gen %+v jijm %+v", local, genRow, jijm)
	}
	if genRow.H < 30 {
		t.Fatalf("general group row collapsed: %+v", genRow)
	}
	if !tt.HasText("Chat") {
		t.Fatalf("general group name missing: %q", tt.Texts())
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
