package app

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

func round3Rect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 {
		t.Fatalf("missing usable %q: %+v", label, r)
	}
	return r
}

func TestRound3NavigationRestoresSidebarChatAndDraft(t *testing.T) {
	settingsFile(t)
	a := navigationFixture(120)
	first := a.active()
	first.orch = &fakeOrch{turns: make(chan string, 1)}
	other := newChatState("Other", "")
	other.orch = &fakeOrch{turns: make(chan string, 1)}
	other.draft = "Other draft"
	other.items = []ChatItem{
		{ID: "user:0", Kind: ChatUser, Text: "Other first question"},
		{ID: "user:15", Kind: ChatUser, Text: "Other second question"},
	}
	other.touchItems()
	a.chats = append(a.chats, other)
	a.mirrorActive(first)
	a.draft = "Unsent navigation draft"
	tt := ui.NewTester(a.View, 1100, 720)
	rail := round3Rect(t, tt, "chat navigation")
	tt.Scroll(rail.X+rail.W/2, rail.Y+rail.H/2, 0, -600)
	if a.chatList.AtEnd() {
		t.Fatal("wheel over navigation did not leave the latest turn")
	}
	for _, label := range []string{"chat turn user:0", "chat turn user:15"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	position, last := a.chatList.Visible()
	if position > 45 || last < 45 {
		t.Fatalf("navigation jump missed turn 15: %d..%d", position, last)
	}
	if err := tt.Click("chat row Other"); err != nil {
		t.Fatal(err)
	}
	if a.activeChatID != other.meta.ID || a.draft != "Other draft" || len(a.chatNavigation.anchors) != 2 || a.chatNavigation.anchors[0].tip != "Other first question" {
		t.Fatalf("sidebar switch mixed chat state: chat=%s draft=%q anchors=%+v", a.activeChatID, a.draft, a.chatNavigation.anchors)
	}
	if err := tt.Click("chat row Navigation"); err != nil {
		t.Fatal(err)
	}
	restored, _ := a.chatList.Visible()
	if a.activeChatID != first.meta.ID || restored != position || a.chatList.AtEnd() || a.draft != "Unsent navigation draft" {
		t.Fatalf("return lost position or draft: %d -> %d chat=%s draft=%q", position, restored, a.activeChatID, a.draft)
	}
	if len(first.orch.(*fakeOrch).turns) != 0 || len(other.orch.(*fakeOrch).turns) != 0 {
		t.Fatal("navigation or chat selection sent a message")
	}
}

func TestRound3NavigationSearchAndInspectorShareViewport(t *testing.T) {
	settingsFile(t)
	a := navigationFixture(36)
	a.draft = "Keep this draft"
	tt := ui.NewTester(a.View, 1400, 800)
	openSearch(t, a, tt)
	tt.Type("Question")
	check := func(stage string, nav bool) {
		t.Helper()
		tt.Frame()
		round3Rect(t, tt, "chat search")
		round3Rect(t, tt, "composer")
		chat := round3Rect(t, tt, "chat pane")
		query := round3Rect(t, tt, "chat search")
		if nav {
			rail := round3Rect(t, tt, "chat navigation")
			list := round3Rect(t, tt, "chat messages")
			composer := round3Rect(t, tt, "composer")
			if rail.X < list.X || rail.X+rail.W > chat.X+chat.W || rail.Y < query.Y+query.H || rail.Y+rail.H > composer.Y+1 {
				t.Fatalf("%s: navigation overlaps search or composer: rail=%+v query=%+v chat=%+v composer=%+v", stage, rail, query, chat, composer)
			}
		}
		for _, labels := range [][]string{
			{"chat search", "previous match", "next match", "close search"},
			{"chat model", "chat effort", "chat permission", "send"},
		} {
			end := chat.X
			for _, label := range labels {
				r := round3Rect(t, tt, label)
				if r.X < end || r.X+r.W > chat.X+chat.W+1 {
					t.Fatalf("%s: %q overlaps or leaves chat: %+v chat=%+v", stage, label, r, chat)
				}
				end = r.X + r.W
			}
		}
		if card, ok := tt.Find("tool card"); ok {
			// The search controls and the composer keep clear of the card.
			if query.X+query.W > card.X+1 {
				t.Fatalf("%s: search bar %+v runs under the card %+v", stage, query, card)
			}
			labels := []string{"next match", "close search"}
			if chat.W >= toolCardMinPane {
				// A narrow pane lets the card float over the composer, so
				// only a pane wide enough to reserve the card's room keeps
				// the send control clear of it.
				labels = append(labels, "send")
			}
			for _, label := range labels {
				r := round3Rect(t, tt, label)
				if r.X+r.W > card.X+1 {
					t.Fatalf("%s: %q %+v runs under the card %+v", stage, label, r, card)
				}
			}
		}
		if nav {
			if err := tt.Click("chat turn user:3"); err != nil {
				t.Fatal(err)
			}
			first, last := a.chatList.Visible()
			if first > 9 || last < 9 || !a.chatSearch.open || a.chatSearch.query != "Question" {
				t.Fatalf("%s: navigation or search state lost: visible=%d..%d search=%+v", stage, first, last, a.chatSearch)
			}
		}
		question := round3Rect(t, tt, "Question 3 — 检查聊天布局")
		if card, ok := tt.Find("tool card"); ok && question.X+question.W > card.X+1 {
			t.Fatalf("%s: message text crosses the card: text=%+v card=%+v", stage, question, card)
		}
	}
	check("closed", true)
	if err := tt.Click("toggle inspector"); err != nil {
		t.Fatal(err)
	}
	// The expanded card owns the ruler's corner, so the marks yield; the
	// search bar and the composer keep their own room beside it.
	check("open", false)
	tt.SetSize(820, 520)
	check("small window", false)
	tt.Key(0, ui.KeyEscape)
	if a.chatSearch.open || !tt.Focused("message") || a.draft != "Keep this draft" {
		t.Fatalf("Escape lost composer state: search=%v focus=%v draft=%q", a.chatSearch.open, tt.Focused("message"), a.draft)
	}
}

func TestRound3EscapeFromMenusAndManagersKeepsDraft(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	chat := a.active()
	fake := &fakeOrch{turns: make(chan string, 1)}
	chat.orch = fake
	chat.modelsLoaded, chat.commandsLoaded = true, true
	chat.models = []claude.ModelInfo{{Value: "default", DisplayName: "Default"}}
	chat.commands = []claude.SlashCommand{{Name: "review", Description: "Review changes"}}
	a.mirrorActive(chat)
	a.draft = "/rev"
	a.draftImages = []ChatImage{previewChatImage(t, "kept.png", color.RGBA{R: 80, G: 80, B: 80, A: 255})}
	chat.images = a.draftImages
	before := len(chat.items)
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "slash palette", true)
	tt.Key(0, ui.KeyEscape)
	requireComposerPopup(t, tt, "slash palette", false)
	if !tt.Focused("message") || a.draft != "/rev" {
		t.Fatal("slash Escape changed draft or keyboard focus")
	}
	a.draft = "Draft with attachment"
	tt.Frame()
	// The capability manager lives in the rail's overflow now: entering it
	// keeps the composer's draft and attachments, and switching back to Git
	// resumes typing.
	enterCapabilityRail(t, tt)
	waitCallback(t, posted)
	tt.Frame()
	if !a.capabilities.open || a.capabilities.chatID != chat.meta.ID || a.capabilities.scope.Path != "/fixture/current" {
		t.Fatalf("capability tool followed the worker: %+v", a.capabilities)
	}
	if err := tt.Click("rail changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorGit || a.draft != "Draft with attachment" || len(a.draftImages) != 1 || a.draftImages[0].Name != "kept.png" || len(chat.items) != before || len(fake.turns) != 0 {
		t.Fatalf("capability tab lost draft/attachment or sent a turn: tab=%v draft=%q images=%d turns=%d", a.inspector.tab, a.draft, len(a.draftImages), len(fake.turns))
	}
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("message") {
		t.Fatal("composer cannot resume after leaving capabilities")
	}
}
