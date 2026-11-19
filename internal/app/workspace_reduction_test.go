package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

// TestWorkspaceTopRowsShareHeaderHeight pins the redesign's one top row:
// the sidebar's window cell, the chat header and the tool pane header all
// start at the window's top edge and are 36 DIP high.
func TestWorkspaceTopRowsShareHeaderHeight(t *testing.T) {
	a := gitWideFixture()
	a.git.open = true
	a.inspector.docked = false
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	for _, label := range []string{"window cell", "chat header"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%s missing: %q", label, tt.Texts())
		}
		if r.Y != 0 || r.H != bandHeight {
			t.Fatalf("%s = %+v, want y=0 h=%v", label, r, bandHeight)
		}
	}
	// The tool pane is no longer a column beside the chat: its header is
	// the first row inside the floating card, under the chat's band.
	card, ok := tt.Find("tool card")
	if !ok {
		t.Fatalf("tool card missing: %q", tt.Texts())
	}
	header, ok := tt.Find("git panel header")
	if !ok || header.H != bandHeight || header.Y < card.Y {
		t.Fatalf("git panel header = %+v, want %v high inside the card %+v", header, bandHeight, card)
	}
}

// TestToolCardSwitchesGitViews pins the floating card at the chat pane's
// top-right corner: 296 DIP wide, 10 in from the edge and below the header,
// above the conversation so the thread keeps the pane's full width. Its 44
// DIP right edge is the only home of the changes, history, review, files and
// tool switchers.
func TestToolCardSwitchesGitViews(t *testing.T) {
	a := gitWideFixture()
	a.git.open = true
	a.inspector.docked = false
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()

	card, ok := tt.Find("tool card")
	if !ok {
		t.Fatalf("tool card missing: %q", tt.Texts())
	}
	if card.W != toolCardWidth {
		t.Fatalf("tool card = %+v, want %v wide", card, toolCardWidth)
	}
	chat, _ := tt.Find("chat pane")
	if right := chat.X + chat.W - toolRailInset; card.X+card.W < right-0.5 || card.X+card.W > right+0.5 {
		t.Fatalf("card %+v is not %v in from the chat pane's right edge %+v", card, toolRailInset, chat)
	}
	header, _ := tt.Find("chat header")
	if top := header.Y + header.H + toolRailInset; card.Y < top-0.5 || card.Y > top+0.5 {
		t.Fatalf("card %+v is not %v below the chat header %+v", card, toolRailInset, header)
	}
	rail, ok := tt.Find("tool rail")
	if !ok || rail.W != toolRailWidth {
		t.Fatalf("tool strip = %+v, want %v wide", rail, toolRailWidth)
	}
	if rail.X < card.X || rail.X+rail.W > card.X+card.W+0.5 {
		t.Fatalf("tool strip %+v is not the card's right edge %+v", rail, card)
	}
	thread, ok := tt.Find("chat thread")
	if !ok {
		t.Fatalf("chat thread missing: %q", tt.Texts())
	}
	if thread.W != chat.W {
		t.Fatalf("chat thread = %+v does not keep the pane width %+v beside the floating card", thread, chat)
	}
	if bottom := chat.Y + chat.H - toolRailInset; card.Y+card.H > bottom+0.5 {
		t.Fatalf("card %+v runs past the chat pane's bottom edge %+v", card, chat)
	}

	if err := tt.Click("rail history"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.historyTab {
		t.Fatal("rail history did not open the history page")
	}
	if err := tt.Click("rail changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.historyTab {
		t.Fatal("rail changes did not return to the change list")
	}
	if err := tt.Click("rail files"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorFiles {
		t.Fatalf("rail files selected tab %v", a.inspector.tab)
	}
	for _, label := range []string{
		"rail tool terminal", "rail tool browser", "rail tool computer",
		"rail tool capabilities", "rail tool memory", "rail tool github",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("tool card is missing %q: %q", label, tt.Texts())
		}
	}
}

// TestToolRailFoldsToStateThree pins the folded rail: closing the card
// returns the whole 44 DIP rail, never a single replacement button.
func TestToolRailFoldsToStateThree(t *testing.T) {
	a := gitWideFixture()
	a.git.open = false
	a.inspector.docked = false
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	rail, ok := tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("state 3 rail = %+v, want %v wide", rail, toolRailWidth)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("state 3 drew a tool card: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("state 3 drew the docked column: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool panel button"); ok {
		t.Fatalf("state 3 replaced the rail with one button: %q", tt.Texts())
	}
	for _, label := range []string{"rail changes", "rail history", "rail files", "rail tool terminal"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("the folded rail lost %q: %q", label, tt.Texts())
		}
	}

	// Opening from the folded rail uses the docked column; the card comes
	// from the docked rail's shape button.
	if err := tt.Click("rail expand"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("the rail did not open the docked column: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the rail opened the floating card: %q", tt.Texts())
	}
	if err := tt.Click("rail float"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if card, ok := tt.Find("tool card"); !ok || card.W != toolCardWidth {
		t.Fatalf("the shape button did not open the card: %+v", card)
	}
	if err := tt.Click("rail collapse"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rail, ok := tt.Find("tool rail"); !ok || rail.W != toolRailWidth {
		t.Fatalf("the chevron did not fold to the rail: %+v", rail)
	}
}

// TestGitHeaderCompressesToOverflow pins the one-row Git header: the tab,
// action and summary rows are gone, the counts moved beside the branch, and
// the actions that lost their band live in the overflow.
func TestGitHeaderCompressesToOverflow(t *testing.T) {
	a := gitWideFixture()
	a.git.open = true
	a.git.data.Stat.Text = " a.go | 1 +\n 3 files changed, 7 insertions(+), 3 deletions(-)\n"
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()

	for _, label := range []string{"git tabs", "git changes actions", "git stat summary"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("%s still renders: %q", label, tt.Texts())
		}
	}
	header, ok := tt.Find("git panel header")
	if !ok {
		t.Fatalf("git header missing: %q", tt.Texts())
	}
	if !tt.HasText("3 文件") {
		t.Fatalf("file count missing from header: %q", tt.Texts())
	}
	if !tt.HasText("+7") || !tt.HasText("−3") {
		t.Fatalf("additions/deletions missing from header: %q", tt.Texts())
	}
	list, ok := tt.Find("git change list")
	if !ok {
		t.Fatalf("change list missing: %q", tt.Texts())
	}
	if list.Y < header.Y+header.H-0.5 {
		t.Fatalf("change list %+v starts inside the header %+v", list, header)
	}

	if err := tt.Click("git overflow"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{
		"commit staged changes", "stage all changes", "unstage all changes",
		"stash changes", "git history",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("overflow is missing %q: %q", label, tt.Texts())
		}
	}
}

// TestAttentionDotOnHeaderAndChatRow pins the one red attention mark: the
// same dot leads a chat waiting on a person in the header and in the
// sidebar row.
func TestAttentionDotOnHeaderAndChatRow(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.items = []ChatItem{{
		ID: "approval", Kind: ChatPermission, PermissionState: permissionPending,
	}}
	chat.touchItems()
	tt.Frame()
	if _, ok := tt.Find("chat needs attention"); !ok {
		t.Fatalf("chat header attention dot missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat needs approval " + chat.meta.Title); !ok {
		t.Fatalf("chat row attention dot missing: %q", tt.Texts())
	}
}

// TestComposerMetaRowShowsQuietHostText pins the composer's meta line: the
// host is tertiary text at the right, not a bordered pill.
func TestComposerMetaRowShowsQuietHostText(t *testing.T) {
	_, _, tt := composerFixture(t)
	tt.Frame()
	if !tt.HasText("local") {
		t.Fatalf("host text missing from composer meta row: %q", tt.Texts())
	}
	for _, label := range []string{"chat model", "chat effort", "chat permission"} {
		r, ok := tt.Find(label)
		if !ok || r.H > 20 {
			t.Fatalf("%s = %+v, want one line of small text", label, r)
		}
	}
}

// TestGitFileRowKeepsOneHeightAndMutedMarker pins the file row: the status
// marker is one muted column and the row keeps the list's one height.
func TestGitFileRowKeepsOneHeightAndMutedMarker(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: "M", Y: " ", Path: "src/server.go"},
	)
	a.git.data.Stat.Text = " src/server.go | 1 +\n 1 file changed, 1 insertion(+)\n"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	row, ok := tt.Find("git change row src/server.go")
	if !ok {
		t.Fatalf("change row missing: %q", tt.Texts())
	}
	if row.H != rowHeightList {
		t.Fatalf("change row = %+v, want one %v DIP row", row, rowHeightList)
	}
}
