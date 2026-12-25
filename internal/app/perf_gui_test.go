package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"jijm/internal/chatengine"
)

func TestChatByIDIndexTracksMutations(t *testing.T) {
	a := New("")
	c1 := &chatState{meta: Chat{ID: "c1", Title: "One"}}
	c2 := &chatState{meta: Chat{ID: "c2", Title: "Two"}}
	c3 := &chatState{meta: Chat{ID: "c3", Title: "Three"}}
	a.chats = []*chatState{c1, c2}

	if got := a.chatByID("c1"); got != c1 {
		t.Fatalf("chatByID(c1) = %v, want c1", got)
	}
	if got := a.chatByID("c2"); got != c2 {
		t.Fatalf("chatByID(c2) = %v, want c2", got)
	}
	if got := a.chatByID("missing"); got != nil {
		t.Fatalf("chatByID(missing) = %v, want nil", got)
	}

	a.chats = []*chatState{c2, c3, c1}
	if got := a.chatByID("c1"); got != c1 {
		t.Fatalf("after reorder chatByID(c1) = %v, want c1", got)
	}
	if got := a.chatByID("c3"); got != c3 {
		t.Fatalf("after append chatByID(c3) = %v, want c3", got)
	}

	c1b := &chatState{meta: Chat{ID: "c1", Title: "One-B"}}
	a.chats[2] = c1b
	if got := a.chatByID("c1"); got != c1b {
		t.Fatalf("after replace chatByID(c1) = %v, want c1b", got)
	}

	c3.meta.ID = "c3-renamed"
	if got := a.chatByID("c3"); got != nil {
		t.Fatalf("after rename old id chatByID(c3) = %v, want nil", got)
	}
	if got := a.chatByID("c3-renamed"); got != c3 {
		t.Fatalf("after rename chatByID(c3-renamed) = %v, want c3", got)
	}

	a.chats = []*chatState{c2, c1b}
	if got := a.chatByID("c3-renamed"); got != nil {
		t.Fatalf("after delete chatByID(c3-renamed) = %v, want nil", got)
	}
	if got := a.chatByID("c2"); got != c2 {
		t.Fatalf("after delete chatByID(c2) = %v, want c2", got)
	}
}

func TestReadChatEngineStoreMatchesLoad(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	chatEngineCacheMu.Lock()
	chatEngineCachePath = ""
	chatEngineCacheStore = nil
	chatEngineCacheMu.Unlock()

	a := New("")
	c := &chatState{meta: Chat{ID: "eng-chat", SessionID: "sid-123"}}

	if !a.chatEngineCarry(c) {
		t.Fatal("expected default carry=true")
	}
	if ref := a.chatEngineReference(c, chatengine.Claude); ref.ID != "sid-123" {
		t.Fatalf("claude ref.ID = %q, want sid-123", ref.ID)
	}

	store := loadChatEngineStore()
	store.record(c.meta.ID).Engines[string(chatengine.Codex)] = chatEngineRef{ID: "codex-456", Turns: 2}
	if err := saveChatEngineStore(store); err != nil {
		t.Fatalf("saveChatEngineStore: %v", err)
	}
	a.setChatEngineCarry(c, false)

	if a.chatEngineCarry(c) {
		t.Fatal("expected carry=false after setChatEngineCarry(false)")
	}
	if ref := a.chatEngineReference(c, chatengine.Codex); ref.ID != "codex-456" || ref.Turns != 2 {
		t.Fatalf("codex ref = %+v, want {ID:codex-456 Turns:2}", ref)
	}
}

func TestDesktopHousekeepingSleepsWhenIdle(t *testing.T) {
	a := New("")
	if a.desktopNeedsTick() {
		t.Fatal("expected idle app to report desktopNeedsTick()=false")
	}
	tt := ui.NewTester(func() {
		a.uiCtx = ui.Current()
		ui.Box()
	}, 100, 100)
	tt.Frame()
	a.wakeHousekeeping()
	if !a.desktopHousekeepDirty {
		t.Fatal("expected wakeHousekeeping to mark desktopHousekeepDirty")
	}
	a.desktopHousekeepingPass()
	if a.desktopHousekeepDirty {
		t.Fatal("expected desktopHousekeepingPass (including publishUI) not to re-dirty the loop")
	}
	a.publishUI()
	if !a.desktopHousekeepDirty {
		t.Fatal("expected external publishUI to wake housekeeping")
	}
	a.desktopHousekeepingPass()
	a.notify("hello", false)
	if !a.desktopHousekeepDirty || !a.desktopNeedsTick() {
		t.Fatalf("expected notify to wake and need fast tick: dirty=%v needsTick=%v", a.desktopHousekeepDirty, a.desktopNeedsTick())
	}
}

func TestSyncChatItemsZeroAllocsWhenUnchangedWithoutRuns(t *testing.T) {
	items := []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "hello"},
		{ID: "a1", Kind: ChatAssistant, Text: "world"},
	}
	runs := []Run{
		{ID: "r1", ChatID: "other-chat"},
	}
	allocs := testing.AllocsPerRun(50, func() {
		out, changed := syncChatItems(items, runs, "this-chat", false)
		if changed || len(out) != len(items) {
			t.Fatalf("unexpected result: changed=%v len=%d", changed, len(out))
		}
	})
	if allocs != 0 {
		t.Fatalf("syncChatItems allocs = %v, want 0", allocs)
	}
}

func TestPublishUIDefersSecondHousekeepPublish(t *testing.T) {
	a := New("")
	tt := ui.NewTester(func() {
		a.uiCtx = ui.Current()
		ui.Box()
	}, 100, 100)
	tt.Frame()
	a.desktopHousekeepPublish = false
	a.desktopHousekeepDirty = false
	before := a.publishCount

	a.publishUI()
	if a.publishCount != before+1 {
		t.Fatalf("publishCount = %d, want %d", a.publishCount, before+1)
	}
	if !a.desktopHousekeepDirty {
		t.Fatal("expected publishUI to set desktopHousekeepDirty")
	}
	if a.desktopHousekeepPublish {
		t.Fatal("expected publishUI not to schedule a second publish via desktopHousekeepPublish")
	}
}
