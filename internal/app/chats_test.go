package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"jijm/internal/hc"
)

// chatDocStore is an in-memory store for ChatsDoc. setErrs are consumed
// one per DocSet call, so the first write can conflict and the retry
// succeed.
type chatDocStore struct {
	value   json.RawMessage
	version uint64
	getErr  error
	setErrs []error
	sets    []docSetCall
}

func (f *chatDocStore) DocGet(_ context.Context, name string) (json.RawMessage, uint64, error) {
	if name != ChatsDoc {
		return nil, 0, &hc.RPCError{Code: -32000, Message: "not_found"}
	}
	if f.getErr != nil {
		return nil, 0, f.getErr
	}
	return f.value, f.version, nil
}

func (f *chatDocStore) DocSet(_ context.Context, name string, value any, version uint64) (uint64, error) {
	f.sets = append(f.sets, docSetCall{name: name, value: value, version: version})
	if len(f.setErrs) > 0 {
		err := f.setErrs[0]
		f.setErrs = f.setErrs[1:]
		return 0, err
	}
	f.version = version + 1
	f.value, _ = json.Marshal(value)
	return f.version, nil
}

func TestChatsDocRoundTrip(t *testing.T) {
	store := &chatDocStore{version: 4}
	want := []Chat{
		{ID: "abcdef01", Title: "chat 1", SessionID: "sess-1", ProjectID: "12345678", Created: 5},
		{ID: "abcdef02", Title: "fix login", Created: 6},
	}
	result, err := SaveChats(context.Background(), store, want, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != 5 {
		t.Fatalf("version %d", result.Version)
	}

	got, gotVersion, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if gotVersion != 5 || len(got) != 2 {
		t.Fatalf("version %d chats %+v", gotVersion, got)
	}
	if got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("chats %+v", got)
	}
}

// TestChatsDocRoundTripsAutoTitle checks the persisted eligibility flag:
// a chat created after the feature shipped keeps it through the document,
// and an old row without it stays ineligible.
func TestChatsDocRoundTripsAutoTitle(t *testing.T) {
	store := &chatDocStore{version: 1}
	want := []Chat{
		{ID: "abcdef01", Title: "chat 1", AutoTitle: true, Created: 5},
		{ID: "abcdef02", Title: "legacy", Created: 6},
	}
	if _, err := SaveChats(context.Background(), store, want, 1, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(store.value), `"auto_title":true`) {
		t.Fatalf("document lost auto_title: %s", store.value)
	}
	got, _, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].AutoTitle || got[1].AutoTitle {
		t.Fatalf("chats after round trip %+v", got)
	}
}

// TestLegacyBackfillKeepsAutoTitleOff checks that the default-title fill a
// legacy document needs never makes the chat eligible for auto titles.
func TestLegacyBackfillKeepsAutoTitleOff(t *testing.T) {
	store := &chatDocStore{
		version: 3,
		value:   json.RawMessage(`{"chats":[{"id":"1234abcd"}]}`),
	}
	chats, _, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 1 || chats[0].Title != "chat 1" {
		t.Fatalf("chats %+v", chats)
	}
	if chats[0].AutoTitle {
		t.Fatal("a legacy chat became auto-title eligible through the backfill")
	}
}

// TestNewChatsAreAutoTitleEligible checks every runtime creation path: the
// startup placeholder, a plain new chat state and the new-chat entry point
// all participate; only chats read from a document can be ineligible.
func TestNewChatsAreAutoTitleEligible(t *testing.T) {
	a := New("")
	if len(a.chats) != 1 || !a.chats[0].meta.AutoTitle {
		t.Fatalf("startup chat %+v", a.chats)
	}
	if c := newChatState("chat 2", ""); !c.meta.AutoTitle {
		t.Fatal("newChatState left the chat ineligible")
	}
	a.newChatWithHost("", "")
	if got := a.active(); got == nil || !got.meta.AutoTitle {
		t.Fatalf("newChatWithHost chat %+v", got)
	}
}

func TestLoadChatsFiltersInvalidIDsAndFillsTitles(t *testing.T) {
	store := &chatDocStore{
		version: 3,
		value: json.RawMessage(`{"chats":[
			{"id":"1234abcd","title":"keep"},
			{"id":"","title":"no id"},
			{"id":"1234abcd","title":"duplicate"},
			{"id":"ABCDEF12"},
			{"id":"not-hex!","title":"bad"},
			{"id":"1234567","title":"short"},
			{"id":"123456789abcdef0","title":"long"}
		]}`),
	}
	chats, version, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if version != 3 || len(chats) != 2 {
		t.Fatalf("version %d chats %+v", version, chats)
	}
	if chats[0].ID != "1234abcd" || chats[0].Title != "keep" {
		t.Fatalf("first %+v", chats[0])
	}
	// The uppercase id is normalized, and the missing title becomes the
	// stable positional placeholder.
	if chats[1].ID != "abcdef12" || chats[1].Title != "chat 2" {
		t.Fatalf("second %+v", chats[1])
	}
}

func TestEmptyTitleTakesTheFirstMessage(t *testing.T) {
	if !isDefaultChatTitle("") {
		t.Fatal("an empty title is a default title")
	}
	if !validChatID("abcdef12") || validChatID("ABCDEF12") ||
		validChatID("abcdef1") || validChatID("") {
		t.Fatal("chat ids must be exactly 8 lowercase hex")
	}

	a := New("")
	c := &chatState{meta: Chat{ID: "abcdef01"}}
	a.deriveChatTitle(c, "hello there")
	if c.meta.Title != "hello there" {
		t.Fatalf("title %q", c.meta.Title)
	}
}

func TestLoadChatsMissingAndNullAreEmpty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store *chatDocStore
	}{
		{"missing", &chatDocStore{getErr: &hc.RPCError{Message: "not_found"}}},
		{"null", &chatDocStore{value: json.RawMessage("null"), version: 2}},
		{"empty", &chatDocStore{value: nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chats, version, err := LoadChats(context.Background(), tc.store)
			if err != nil {
				t.Fatal(err)
			}
			if len(chats) != 0 {
				t.Fatalf("chats %+v", chats)
			}
			if tc.name == "null" && version != 2 {
				t.Fatalf("version %d", version)
			}
		})
	}
}

func TestSaveChatsRetriesOneVersionConflict(t *testing.T) {
	store := &chatDocStore{
		version: 9,
		setErrs: []error{&hc.RPCError{Message: "version_conflict"}},
	}
	_, err := SaveChats(context.Background(), store, []Chat{{ID: "abcdef01"}}, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 2 {
		t.Fatalf("sets %d", len(store.sets))
	}
	if store.sets[0].version != 3 || store.sets[1].version != 9 {
		t.Fatalf("versions %d then %d", store.sets[0].version, store.sets[1].version)
	}
	if store.sets[1].name != ChatsDoc {
		t.Fatalf("doc %q", store.sets[1].name)
	}
}

func TestNewStartsWithOneDefaultChat(t *testing.T) {
	a := New("")
	if len(a.chats) != 1 {
		t.Fatalf("chats %d", len(a.chats))
	}
	c := a.chats[0]
	if c.meta.Title != "chat 1" || len(c.meta.ID) != 8 {
		t.Fatalf("chat %+v", c.meta)
	}
	if a.activeChatID != c.meta.ID || a.active() != c {
		t.Fatalf("active %q", a.activeChatID)
	}
}

func TestApplyLoadedChatsCreatesTheDefaultWhenTheDocumentIsEmpty(t *testing.T) {
	a := New("")
	a.applyLoadedChats(nil, 0)

	if !a.chatsLoaded || len(a.chats) != 1 {
		t.Fatalf("loaded %v chats %d", a.chatsLoaded, len(a.chats))
	}
	c := a.chats[0]
	if !isDefaultChatTitle(c.meta.Title) || len(c.meta.ID) != 8 {
		t.Fatalf("chat %+v", c.meta)
	}
	if a.activeChatID != c.meta.ID {
		t.Fatalf("active %q", a.activeChatID)
	}
}

func TestApplyLoadedChatsRestoresTheActiveChat(t *testing.T) {
	a := New("")
	a.restoreSettings(settingsState{ActiveChat: "abcdef02"})
	loaded := []Chat{
		{ID: "abcdef01", Title: "chat 1"},
		{ID: "abcdef02", Title: "chat 2", SessionID: "sess-2"},
	}
	a.applyLoadedChats(loaded, 7)

	if a.chatsVersion != 7 || len(a.chats) != 2 {
		t.Fatalf("version %d chats %d", a.chatsVersion, len(a.chats))
	}
	if a.activeChatID != "abcdef02" || a.sessionID != "sess-2" {
		t.Fatalf("active %q session %q", a.activeChatID, a.sessionID)
	}
	if a.chats[1].meta.Title != "chat 2" {
		t.Fatalf("second %+v", a.chats[1].meta)
	}
}

func TestActiveFallsBackWhenTheSavedChatIsGone(t *testing.T) {
	a := New("")
	a.activeChatID = "deadbeef"
	a.chats = []*chatState{newChatState("chat 1", ""), newChatState("chat 2", "")}

	if c := a.active(); c != a.chats[0] {
		t.Fatalf("active %+v", c)
	}
	if a.activeChatID != a.chats[0].meta.ID {
		t.Fatalf("active id %q", a.activeChatID)
	}
}

func TestDeleteChatSelectsANeighbourThenGrowsADefault(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	third := newChatState("chat 3", "")
	a.chats = []*chatState{first, second, third}
	a.activeChatID = second.meta.ID
	a.loadActiveMirror(second)

	// Deleting the active middle chat selects the one after it.
	a.deleteChat(second.meta.ID)
	if len(a.chats) != 2 || a.active() != third {
		t.Fatalf("after delete chats %d active %+v", len(a.chats), a.active())
	}
	if a.activeChatID != third.meta.ID {
		t.Fatalf("active id %q", a.activeChatID)
	}

	// Deleting the last active chat falls back to the previous one.
	a.deleteChat(third.meta.ID)
	if a.active() != first {
		t.Fatalf("after last delete active %+v", a.active())
	}

	// Deleting everything creates a fresh default chat.
	a.deleteChat(first.meta.ID)
	if len(a.chats) != 1 || !isDefaultChatTitle(a.chats[0].meta.Title) {
		t.Fatalf("auto chat %+v", a.chats)
	}
	if a.activeChatID != a.chats[0].meta.ID {
		t.Fatalf("active %q", a.activeChatID)
	}
}

func TestDeleteBackgroundChatKeepsTheActiveOne(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.deleteChat(second.meta.ID)
	if len(a.chats) != 1 || a.active() != first {
		t.Fatalf("chats %d active %+v", len(a.chats), a.active())
	}
}

func TestDeriveChatTitleFromTheFirstMessage(t *testing.T) {
	c := newChatState("chat 3", "")
	text := "  fix the\nlogin bug right now, please, and also clean up  "
	a := New("")
	a.deriveChatTitle(c, text)

	want := shortChatTitle(text)
	if c.meta.Title != want {
		t.Fatalf("title %q, want %q", c.meta.Title, want)
	}
	if strings.ContainsAny(c.meta.Title, "\r\n") || len([]rune(c.meta.Title)) > chatTitleRunes {
		t.Fatalf("title is not one short line: %q", c.meta.Title)
	}

	// A second message no longer retitles the chat.
	a.appendUserFor(c, text, nil)
	a.deriveChatTitle(c, "another message")
	if c.meta.Title != want {
		t.Fatalf("title changed to %q", c.meta.Title)
	}
}

func TestDeriveChatTitleKeepsACustomTitle(t *testing.T) {
	c := newChatState("release notes", "")
	a := New("")
	a.deriveChatTitle(c, "fix the login bug")
	if c.meta.Title != "release notes" {
		t.Fatalf("title %q", c.meta.Title)
	}
}

func TestChatPromptNamesTheChatAndItsLabel(t *testing.T) {
	c := Chat{ID: "abcdef01", Title: "fix login"}
	got := ChatPrompt(c)
	for _, want := range []string{"Active chat: fix login", "Chat id: abcdef01",
		"--label jijm.chat=abcdef01", "hc ls --label jijm.chat=abcdef01"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt %q lacks %q", got, want)
		}
	}
	if ChatPrompt(Chat{}) != "" {
		t.Error("an empty chat adds no prompt")
	}
}

func TestRunsRouteByChatLabel(t *testing.T) {
	runs := []Run{
		{ID: "a", ChatID: "chat0001"},
		{ID: "b", ChatID: "chat0002"},
		{ID: "c"},
	}

	items, changed := syncChatItems(nil, runs, "chat0001", false)
	if !changed {
		t.Fatal("adding a run card must report a change")
	}
	var got []string
	for _, item := range items {
		if item.Kind == ChatRun {
			got = append(got, item.RunID)
		}
	}
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("chat0001 runs %v", got)
	}

	// Unlabelled runs appear only in the pre-load compatibility mode.
	items, _ = syncChatItems(nil, runs, "chat0001", true)
	got = got[:0]
	for _, item := range items {
		if item.Kind == ChatRun {
			got = append(got, item.RunID)
		}
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("pre-load runs %v", got)
	}

	if runBelongsToChat(runs[1], "chat0001", true) {
		t.Fatal("a labelled run belongs only to its own chat")
	}
}

func TestSyncChatItemsDropsStaleAndDuplicateCards(t *testing.T) {
	items := []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "hi"},
		{ID: "run:old", Kind: ChatRun, RunID: "old"},
		{ID: "run:new", Kind: ChatRun, RunID: "new"},
		{ID: "run:new", Kind: ChatRun, RunID: "new"},
	}
	runs := []Run{{ID: "new", ChatID: "chat0001"}}
	got, changed := syncChatItems(items, runs, "chat0001", false)

	if len(got) != 2 || got[0].Kind != ChatUser || got[1].RunID != "new" {
		t.Fatalf("items %+v", got)
	}
	if !changed {
		t.Fatal("dropping stale and duplicate cards must report a change")
	}

	// Reconciling the same run set again leaves the slice alone, so the
	// row memo can serve another frame.
	again, changed := syncChatItems(got, runs, "chat0001", false)
	if changed {
		t.Fatal("an unchanged run set reported a change")
	}
	if len(again) != len(got) {
		t.Fatalf("unchanged sync resized the list: %d", len(again))
	}
}

func TestFreshChatStateRetriesDuplicateIDs(t *testing.T) {
	old := newChatIDFunc
	t.Cleanup(func() { newChatIDFunc = old })
	ids := []string{"aaaaaaaa", "aaaaaaaa", "bbbbbbbb"}
	newChatIDFunc = func() string {
		if len(ids) == 0 {
			return "cccccccc"
		}
		id := ids[0]
		ids = ids[1:]
		return id
	}

	a := New("") // the default chat takes the first aaaaaaaa
	before := len(a.chats)
	c := a.freshChatState("chat 2", "")

	if c.meta.ID != "bbbbbbbb" {
		t.Fatalf("duplicate id kept: %q", c.meta.ID)
	}
	// Building candidates must not add them to the tab list; only the
	// caller appends the one it keeps.
	if len(a.chats) != before {
		t.Fatalf("freshChatState changed the chat list: %d -> %d", before, len(a.chats))
	}
}

func TestFreshChatStateStopsRetryingABrokenIDSource(t *testing.T) {
	old := newChatIDFunc
	t.Cleanup(func() { newChatIDFunc = old })
	calls := 0
	newChatIDFunc = func() string {
		calls++
		return "aaaaaaaa"
	}

	a := New("") // the default chat takes aaaaaaaa
	c := a.freshChatState("chat 2", "")

	if c.meta.ID != "00000000" {
		t.Fatalf("fallback id %q, want 00000000", c.meta.ID)
	}
	if a.chatByID(c.meta.ID) != nil {
		t.Fatal("the fallback id collides with an existing chat")
	}
	// New, the 100 bounded attempts, then the fallback candidate. A cap
	// that is missing or different never takes this path.
	if calls != 102 {
		t.Fatalf("newChatID calls %d, want 102: the retry cap is wrong", calls)
	}
}
