package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func processToolsItems(n int, running bool) []ChatItem {
	now := time.Now().Add(-2 * time.Minute)
	items := []ChatItem{{ID: "user:1", Kind: ChatUser, Text: "检查执行过程"}}
	for i := 1; i <= n; i++ {
		done := !running || i < n
		item := toolItem(fmt.Sprintf("tool:%d", i), fmt.Sprintf("cmd-%d", i), done, true)
		item.Time = now.Add(time.Duration(i) * time.Second)
		items = append(items, item)
	}
	return items
}

func processMotionTester(t *testing.T, n int, running bool) (*App, *ui.Tester) {
	t.Helper()
	a := New("")
	c := a.active()
	if running {
		c.meta.HostID = "host-1"
		a.remoteChats = map[string]*remoteChatLink{"host-1": {
			app: a, state: remoteChatOnline, chatID: c.meta.ID,
			hasVersion: true, projectedChatID: c.meta.ID,
			snapshot: remote.ChatSnapshot{Items: []remote.ChatItem{{ID: "shot-u1", Kind: "user", ExecState: "running"}}},
		}}
	}
	c.items = processToolsItems(n, running)
	c.touchItems()
	a.mirrorActive(c)
	// Keep the sidebar's reply subtitle from duplicating the chat text these
	// motion assertions measure with tt.Find.
	a.sidebarCollapsed = true
	tt := ui.NewTester(a.View, float32(1100), float32(800))
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return a, tt
}

func TestTurnProcessExpandKeepsChipFixedAndSlidesFollowingContent(t *testing.T) {
	a, tt := processMotionTester(t, 7, false)
	c := a.active()
	c.items = append(c.items, ChatItem{ID: "reply", Kind: ChatAssistant, Text: "最终结论在这里"})
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()

	const chip = "turn process 7 steps"
	chipBefore, ok := tt.Find(chip)
	if !ok {
		t.Fatalf("missing process chip: %q", tt.Texts())
	}
	replyBefore, ok := tt.Find("最终结论在这里")
	if !ok {
		t.Fatalf("missing following reply: %q", tt.Texts())
	}
	if err := tt.Click(chip); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	chipStart, _ := tt.Find(chip)
	if chipStart.Y != chipBefore.Y {
		t.Fatalf("chip moved when opening: %v -> %v", chipBefore.Y, chipStart.Y)
	}
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	mid, ok := tt.Find("最终结论在这里")
	if !ok {
		t.Fatalf("following reply vanished while opening: %q", tt.Texts())
	}
	chipMid, _ := tt.Find(chip)
	if chipMid.Y != chipBefore.Y {
		t.Fatalf("chip moved mid-open: %v -> %v", chipBefore.Y, chipMid.Y)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	final, _ := tt.Find("最终结论在这里")
	if !(mid.Y > replyBefore.Y && mid.Y < final.Y) {
		t.Fatalf("reply should advance gradually on open: before=%v mid=%v final=%v", replyBefore.Y, mid.Y, final.Y)
	}
	if tt.HasText("cmd-1") || tt.HasText("cmd-2") {
		t.Fatalf("recent window should hide the oldest calls: %q", tt.Texts())
	}
	if !tt.HasText("cmd-3") || !tt.HasText("cmd-7") {
		t.Fatalf("recent window missing calls: %q", tt.Texts())
	}
	if _, ok := tt.Find("View 2 earlier steps"); !ok {
		t.Fatalf("earlier node missing: %q", tt.Texts())
	}

	if err := tt.Click(chip); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	chipClose, _ := tt.Find(chip)
	if chipClose.Y != chipBefore.Y {
		t.Fatalf("chip moved when closing: %v -> %v", chipBefore.Y, chipClose.Y)
	}
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	midClose, ok := tt.Find("最终结论在这里")
	if !ok {
		t.Fatalf("following reply vanished while closing: %q", tt.Texts())
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	back, _ := tt.Find("最终结论在这里")
	if !(midClose.Y > replyBefore.Y && midClose.Y < final.Y) {
		t.Fatalf("reply should retreat gradually on close: before=%v mid=%v final=%v", replyBefore.Y, midClose.Y, final.Y)
	}
	if back.Y != replyBefore.Y {
		t.Fatalf("reply did not return after closing: %v != %v", back.Y, replyBefore.Y)
	}
}

func TestTurnProcessEarlierNodeIsCompactAndUnfoldsRows(t *testing.T) {
	_, tt := processMotionTester(t, 7, false)
	const chip = "turn process 7 steps"
	if err := tt.Click(chip); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()

	node, ok := tt.Find("View 2 earlier steps")
	if !ok {
		t.Fatalf("earlier node missing: %q", tt.Texts())
	}
	if node.W > 72 {
		t.Fatalf("earlier node is not compact: %+v", node)
	}
	recentFirst, ok := tt.Find("process step bash cmd-3")
	if !ok || node.X >= recentFirst.X {
		t.Fatalf("earlier node should sit on the timeline's left edge: node=%+v recent=%+v", node, recentFirst)
	}
	if node.Y < 0 {
		t.Fatal("invalid node position")
	}

	if err := tt.Click("View 2 earlier steps"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	recentStart, _ := tt.Find("process step bash cmd-3")
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	recentMid, ok := tt.Find("process step bash cmd-3")
	if !ok {
		t.Fatalf("recent row vanished while earlier rows unfold: %q", tt.Texts())
	}
	nodeMid, _ := tt.Find("Collapse 2 earlier steps")
	if nodeMid.Y != node.Y {
		t.Fatalf("earlier node moved while unfolding rows: %v -> %v", node.Y, nodeMid.Y)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	recentEnd, _ := tt.Find("process step bash cmd-3")
	if !(recentStart.Y <= recentMid.Y && recentMid.Y <= recentEnd.Y) || recentMid.Y == recentEnd.Y && recentStart.Y == recentEnd.Y {
		t.Fatalf("recent rows did not slide down as history unfolded: start=%v mid=%v end=%v", recentStart.Y, recentMid.Y, recentEnd.Y)
	}
	if !tt.HasText("cmd-1") || !tt.HasText("cmd-2") {
		t.Fatalf("earlier calls did not appear: %q", tt.Texts())
	}

	if err := tt.Click("Collapse 2 earlier steps"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if tt.HasText("cmd-1") || tt.HasText("cmd-2") {
		t.Fatalf("earlier calls did not fold back: %q", tt.Texts())
	}
	if _, ok := tt.Find("View 2 earlier steps"); !ok {
		t.Fatalf("node did not return to view-earlier state: %q", tt.Texts())
	}
}

func TestTurnProcessLiveStepsTickerAnimate(t *testing.T) {
	a, tt := processMotionTester(t, 7, true)
	const chip = "turn process 7 steps"
	chipBefore, _ := tt.Find(chip)
	if !tt.HasText("bash cmd-5") || !tt.HasText("bash cmd-7") {
		t.Fatalf("preview missing recent calls: %q", tt.Texts())
	}
	lineBefore, _ := tt.Find("bash cmd-7")
	c := a.active()
	c.items = append(c.items, ChatItem{ID: "notice:after", Kind: ChatNotice, Text: "后续通知"})
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	replyBefore, ok := tt.Find("后续通知")
	if !ok {
		t.Fatalf("trailing reply missing: %q", tt.Texts())
	}

	c.items[len(c.items)-2].ToolDone, c.items[len(c.items)-2].ToolOK = true, true
	reply := c.items[len(c.items)-1]
	c.items = append(append(c.items[:len(c.items)-1], toolItem("tool:8", "cmd-8", false, false)), reply)
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if !tt.Animating() {
		t.Fatal("new live preview line did not animate in")
	}
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	chipMid, ok := tt.Find("turn process 8 steps")
	if !ok {
		t.Fatalf("ticker count did not update: %q", tt.Texts())
	}
	if chipMid.Y != chipBefore.Y {
		t.Fatalf("preview ticker moved the chip: %v -> %v", chipBefore.Y, chipMid.Y)
	}
	if replyMid, _ := tt.Find("后续通知"); replyMid.Y != replyBefore.Y {
		t.Fatalf("preview ticker changed the drawer height: reply %v -> %v", replyBefore.Y, replyMid.Y)
	}
	if lineMid, ok := tt.Find("bash cmd-7"); !ok || lineMid.H != lineBefore.H {
		t.Fatalf("existing preview line remounted during ticker: before=%+v mid=%+v ok=%v", lineBefore, lineMid, ok)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if tt.HasText("bash cmd-5") || !tt.HasText("bash cmd-6") || !tt.HasText("bash cmd-8") {
		t.Fatalf("preview did not roll forward: %q", tt.Texts())
	}
	if replyEnd, _ := tt.Find("后续通知"); replyEnd.Y != replyBefore.Y {
		t.Fatalf("preview ticker left the drawer at a different height: reply %v -> %v", replyBefore.Y, replyEnd.Y)
	}
	if err := tt.Click("turn process 8 steps"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("View 3 earlier steps"); !ok {
		t.Fatalf("expanded node missing after opening: %q", tt.Texts())
	}
	if !tt.HasText("bash cmd-4") || tt.HasText("bash cmd-3") {
		t.Fatalf("expanded recent window should be cmd-4..cmd-8: %q", tt.Texts())
	}
	openChip, _ := tt.Find("turn process 8 steps")
	stepBefore, ok := tt.Find("process step bash cmd-8")
	if !ok {
		t.Fatalf("expanded last step missing: %q", tt.Texts())
	}
	c.items[len(c.items)-2].ToolDone, c.items[len(c.items)-2].ToolOK = true, true
	reply = c.items[len(c.items)-1]
	c.items = append(append(c.items[:len(c.items)-1], toolItem("tool:9", "cmd-9", false, false)), reply)
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	openChipMid, _ := tt.Find("turn process 9 steps")
	if openChipMid.Y != openChip.Y {
		t.Fatalf("expanded ticker moved the chip: %v -> %v", openChip.Y, openChipMid.Y)
	}
	if oldLast, ok := tt.Find("process step bash cmd-8"); !ok || oldLast.H != stepBefore.H {
		t.Fatalf("existing step row remounted during ticker: before=%+v mid=%+v ok=%v", stepBefore, oldLast, ok)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if tt.HasText("bash cmd-4") || !tt.HasText("bash cmd-5") || !tt.HasText("bash cmd-9") {
		t.Fatalf("expanded recent window did not roll forward: %q", tt.Texts())
	}
	if _, ok := tt.Find("View 4 earlier steps"); !ok {
		t.Fatalf("node count did not update: %q", tt.Texts())
	}
}

func TestTurnProcessReduceMotionJumpsHeightWithBriefFade(t *testing.T) {
	a := New("")
	c := a.active()
	c.items = append(processToolsItems(7, false), ChatItem{ID: "reply", Kind: ChatAssistant, Text: "最终结论在这里"})
	c.touchItems()
	a.mirrorActive(c)
	a.sidebarCollapsed = true
	tt := ui.NewTester(a.View, float32(1100), float32(800))
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()

	const chip = "turn process 7 steps"
	before, ok := tt.Find("最终结论在这里")
	if !ok {
		t.Fatalf("missing reply: %q", tt.Texts())
	}
	chipBefore, _ := tt.Find(chip)
	if err := tt.Click(chip); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	afterStart, _ := tt.Find("最终结论在这里")
	if chipStart, _ := tt.Find(chip); chipStart.Y != chipBefore.Y {
		t.Fatalf("chip moved under ReduceMotion: %v -> %v", chipBefore.Y, chipStart.Y)
	}
	if afterStart.Y <= before.Y {
		t.Fatalf("drawer did not open under ReduceMotion: %v -> %v", before.Y, afterStart.Y)
	}
	for _, step := range []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 70 * time.Millisecond} {
		tt.Advance(step)
		tt.Frame()
		if row, _ := tt.Find("最终结论在这里"); row.Y != afterStart.Y {
			t.Fatalf("ReduceMotion height kept moving after %v: %v -> %v", step, afterStart.Y, row.Y)
		}
	}

	if err := tt.Click(chip); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	afterClose, _ := tt.Find("最终结论在这里")
	if afterClose.Y != before.Y {
		t.Fatalf("closing under ReduceMotion should jump back: %v -> %v", before.Y, afterClose.Y)
	}
}
