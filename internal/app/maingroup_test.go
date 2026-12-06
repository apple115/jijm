package app

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/localstore"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
)

type appGroupStore struct {
	mu    sync.Mutex
	items map[string]maingroup.Item
	order []string
}

func newAppGroupStore() *appGroupStore {
	return &appGroupStore{items: make(map[string]maingroup.Item)}
}

func (s *appGroupStore) Load(maingroup.Context) ([]maingroup.Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]maingroup.Item, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.items[id].Clone())
	}
	return out, nil
}

func (s *appGroupStore) Append(_ maingroup.Context, item maingroup.Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[item.ID]; ok {
		return nil
	}
	s.items[item.ID] = item.Clone()
	s.order = append(s.order, item.ID)
	return nil
}

func (s *appGroupStore) Update(_ maingroup.Context, item maingroup.Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[item.ID] = item.Clone()
	return nil
}

type appGroupDelivery struct {
	mu      sync.Mutex
	calls   []string
	gates   map[string]chan struct{}
	started chan string
}

func newAppGroupDelivery() *appGroupDelivery {
	return &appGroupDelivery{gates: make(map[string]chan struct{}), started: make(chan string, 16)}
}

func (d *appGroupDelivery) Deliver(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.run(item)
}

func (d *appGroupDelivery) Retry(ctx maingroup.Context, item maingroup.Item) (maingroup.Delivery, error) {
	return d.run(item)
}

func (d *appGroupDelivery) run(item maingroup.Item) (maingroup.Delivery, error) {
	d.mu.Lock()
	d.calls = append(d.calls, item.ID)
	gate := d.gates[item.ID]
	d.mu.Unlock()
	select {
	case d.started <- item.ID:
	default:
	}
	if gate != nil {
		<-gate
	}
	return maingroup.Delivery{ChatID: "chat-" + item.Target.BotID, RowID: "row-" + item.ID}, nil
}

func (d *appGroupDelivery) gate(id string) chan struct{} {
	ch := make(chan struct{})
	d.mu.Lock()
	d.gates[id] = ch
	d.mu.Unlock()
	return ch
}

func (d *appGroupDelivery) callList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func appTestGroupService(t *testing.T, dispatch bool, delivery *appGroupDelivery) (*maingroup.Service, *appGroupStore) {
	t.Helper()
	store := newAppGroupStore()
	var seq int
	var mu sync.Mutex
	svc, err := maingroup.Open(maingroup.Config{
		WorkspaceID: "ws", ProjectID: "p1", DeviceID: "dev",
		Store: store, Delivery: delivery, Dispatch: dispatch,
		Async: func(fn func()) { go fn() },
		Now:   func() time.Time { return time.Unix(1000, 0) },
		NewID: func() string {
			mu.Lock()
			defer mu.Unlock()
			seq++
			return "m" + strconv.Itoa(seq)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, store
}

func waitGroupStart(t *testing.T, d *appGroupDelivery, id string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-d.started:
			if got == id {
				return
			}
		case <-deadline:
			t.Fatalf("delivery for %s never started", id)
		}
	}
}

func TestMainGroupComposerClearsImmediatelyAndAcceptsASecondBot(t *testing.T) {
	a, _, _ := composerFixture(t)
	delivery := newAppGroupDelivery()
	svc, _ := appTestGroupService(t, true, delivery)
	a.group.svc = svc
	a.group.services["p1"] = svc
	a.group.projectID = "p1"
	a.group.loaded["p1"] = true

	firstGate := make(chan struct{})
	delivery.mu.Lock()
	delivery.gates["m1"] = firstGate
	delivery.mu.Unlock()
	secondGate := make(chan struct{})
	delivery.mu.Lock()
	delivery.gates["m2"] = secondGate
	delivery.mu.Unlock()

	a.group.target = maingroup.Target{ProjectID: "p1", BotID: "botA", BotName: "A", ProjectName: "P1"}
	a.group.draft = "first"
	a.sendMainGroup()
	if a.group.draft != "" {
		t.Fatalf("draft was not cleared immediately: %q", a.group.draft)
	}
	waitGroupStart(t, delivery, "m1")

	a.group.target = maingroup.Target{ProjectID: "p1", BotID: "botB", BotName: "B", ProjectName: "P1"}
	a.group.draft = "second"
	a.sendMainGroup()
	if a.group.draft != "" {
		t.Fatalf("second draft was not cleared: %q", a.group.draft)
	}
	// Another Bot starts while the first delivery is still held.
	waitGroupStart(t, delivery, "m2")
	if got := len(a.group.items); got != 2 {
		t.Fatalf("feed has %d rows, want 2", got)
	}
	close(firstGate)
	close(secondGate)
}

func TestMainGroupReplyProjectsTheChatRowAndLink(t *testing.T) {
	a, _, _ := composerFixture(t)
	delivery := newAppGroupDelivery()
	svc, _ := appTestGroupService(t, false, delivery)
	a.group.svc = svc
	a.group.services["p1"] = svc
	a.group.projectID = "p1"
	target := maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "PM"}
	if _, err := svc.SubmitID("m1", "do the work", &target); err != nil {
		t.Fatal(err)
	}

	botChat := newChatState("PM", "p1")
	botChat.meta.ID = "bbbb0001"
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "p1"
	botChat.items = []ChatItem{
		{ID: "row-1", DocID: "row-1", Kind: ChatUser, Text: "do the work"},
		{ID: "assistant-1", DocID: "assistant-1", Kind: ChatAssistant, Text: "**done**", ReplyTo: "row-1"},
	}
	a.chats = []*chatState{botChat}

	a.projectMainGroupReply("bbbb0001", "row-1", "m1", maingroup.StateDone, "", 1)
	var reply maingroup.Item
	for _, item := range a.group.items {
		if item.Kind == maingroup.ItemKindReply {
			reply = item
		}
	}
	if reply.ReplyTo != "m1" || reply.Text != "**done**" ||
		reply.ChatID != "bbbb0001" || reply.RowID != "assistant-1" {
		t.Fatalf("projected reply = %+v", reply)
	}
	parent, _ := svc.Item("m1")
	if parent.State != maingroup.StateDone {
		t.Fatalf("parent state = %q", parent.State)
	}
}

func TestMainGroupFailureCarriesTheCauseAndNoFakeReply(t *testing.T) {
	a, _, _ := composerFixture(t)
	delivery := newAppGroupDelivery()
	svc, _ := appTestGroupService(t, false, delivery)
	a.group.svc = svc
	a.group.services["p1"] = svc
	a.group.projectID = "p1"
	target := maingroup.Target{ProjectID: "p1", BotID: "p1"}
	if _, err := svc.SubmitID("m1", "do the work", &target); err != nil {
		t.Fatal(err)
	}
	botChat := newChatState("PM", "p1")
	botChat.meta.ID = "chat-1"
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "p1"
	a.chats = []*chatState{botChat}
	a.projectMainGroupReply("chat-1", "row-1", "m1", maingroup.StateError, "sidecar exited", 1)
	item, _ := svc.Item("m1")
	if item.State != maingroup.StateError || item.Error != "sidecar exited" {
		t.Fatalf("failed message = %+v", item)
	}
	for _, row := range a.group.items {
		if row.Kind == maingroup.ItemKindReply {
			t.Fatalf("a failed turn produced a reply row: %+v", row)
		}
	}
}

func TestMainGroupMemoryPolicyIsPerBot(t *testing.T) {
	a, _, _ := composerFixture(t)
	a.projects = []Project{{
		ID: "p1", Name: "P1",
		Bots: []Bot{{ID: "botA", ProjectID: "p1", Name: "A", MemoryScope: BotMemoryScopeProject}},
	}}
	item := maingroup.Item{Target: maingroup.Target{ProjectID: "p1", BotID: "botA"}}
	if ok, why := a.mainGroupCanRemember(item, memory.ScopeProject); !ok {
		t.Fatalf("project scope refused: %s", why)
	}
	if ok, _ := a.mainGroupCanRemember(item, memory.ScopeProjectShared); !ok {
		t.Fatal("project shared scope refused")
	}
	if ok, why := a.mainGroupCanRemember(item, memory.ScopeGlobal); ok || why == "" {
		t.Fatalf("global scope allowed for a project-scoped bot: %v %q", ok, why)
	}
}

func TestWorkbenchGroupPageShowsFeedAndComposer(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.projects[0].Bots = []Bot{{ID: "botA", ProjectID: "p1", Name: "A"}}
	a.group.projectID = "p1"
	a.group.loaded["p1"] = true
	a.group.items = []maingroup.Item{
		{ID: "m1", Kind: maingroup.ItemKindUser, Text: "把发布说明写一下",
			Target: maingroup.Target{ProjectID: "p1", BotID: "botA", BotName: "A", ProjectName: "jijm"},
			State:  maingroup.StateRunning},
		{ID: "reply-m1", Kind: maingroup.ItemKindReply, Text: "正在整理。",
			ReplyTo: "m1", ChatID: "chat-1", ChatTitle: "发布说明",
			RowID: "row-1", State: maingroup.StateDone},
	}
	a.workbenchPage = pageGroup
	tt.Frame()
	for _, label := range []string{
		"workbench group page", "main group header", "main group feed",
		"main group composer", "main group message", "main group send",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing: %q", label, tt.Texts())
		}
	}
	if !tt.HasText("把发布说明写一下") || !tt.HasText("正在整理。") {
		t.Fatalf("feed text missing: %q", tt.Texts())
	}
	if !tt.HasText("打开会话 · 发布说明") {
		t.Fatalf("reply link missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("rail group"); !ok {
		t.Fatalf("rail entry missing: %q", tt.Texts())
	}
}

func TestWorkbenchGroupTargetPickerIsProjectScoped(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.projects = []Project{
		{ID: "p1", Name: "项目一", Bots: []Bot{{ID: "botA", ProjectID: "p1", Name: "同名"}}},
		{ID: "p2", Name: "项目二", Bots: []Bot{{ID: "botB", ProjectID: "p2", Name: "同名"}}},
	}
	a.group.projectID = "p1"
	a.group.loaded["p1"] = true
	a.workbenchPage = pageGroup
	tt.Frame()
	if err := tt.Click("group target chip"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("group target picker"); !ok {
		t.Fatalf("target picker missing: %q", tt.Texts())
	}
	if !tt.HasText("同名 · 项目一") {
		t.Fatalf("current project's bot missing: %q", tt.Texts())
	}
	if tt.HasText("同名 · 项目二") {
		t.Fatalf("another project's bot leaked into the picker: %q", tt.Texts())
	}
}

// The host memory adapter writes the message as an explicit, scoped entry with
// the main group message as its source.
func TestMainGroupMemoryAdapterKeepsTheSourceAndScope(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	a := New("")
	a.localDocs = mustOpenLocalDocs(t, dir)
	a.projectsLoaded, a.chatsLoaded = true, true
	a.post = func(fn func()) { fn() }
	a.projects = []Project{{
		ID: "p1", Name: "P", Path: dir,
		Bots: []Bot{{ID: "p1", ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject}},
	}}
	item := maingroup.Item{
		ID: "m1", Kind: maingroup.ItemKindUser, Text: "发布前先跑完整测试",
		Target: maingroup.Target{ProjectID: "p1", BotID: "p1"},
	}
	entryID, err := (appMainGroupMemory{a: a}).Remember(nil, item, string(memory.ScopeProject))
	if err != nil {
		t.Fatal(err)
	}
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.GetEntry(entryID)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Scope != memory.ScopeProject || entry.ProjectID != "p1" || entry.Body != item.Text {
		t.Fatalf("entry = %+v", entry)
	}
	if !strings.Contains(entry.Source, "maingroup/") || !strings.Contains(entry.Source, "m1") {
		t.Fatalf("source = %q", entry.Source)
	}
	if _, err := (appMainGroupMemory{a: a}).Remember(nil, item, string(memory.ScopeGlobal)); err == nil {
		t.Fatal("a project-scoped bot wrote global memory")
	}
}

// The real delivery path writes one durable user row into the Bot's own chat
// document under the synthetic author the executor already knows how to run.
func TestMainGroupDeliveryWritesTheBotChatDocument(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	a := New("")
	a.localDocs = mustOpenLocalDocs(t, dir)
	a.guiClient = false
	a.projectsLoaded, a.chatsLoaded = true, true
	a.runCtx = context.Background()
	a.post = func(fn func()) { fn() }
	a.projects = []Project{{
		ID: "p1", Name: "P", Path: dir,
		Bots: []Bot{{ID: "p1", ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject}},
	}}
	a.selectedProjectID = "p1"
	svc := a.mainGroupServiceFor("p1")
	if svc == nil {
		t.Fatalf("main group service: %s", a.group.err)
	}
	target := maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "PM"}
	if _, err := svc.SubmitID("m1", "write the release note", &target); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		item, ok := svc.Item("m1")
		if ok && item.ChatID != "" {
			fields, found, err := a.localStore().ChatItemFields(item.ChatID, "mg-m1")
			if err != nil {
				t.Fatal(err)
			}
			if found && docString(fields, "main_group_message_id") == "m1" {
				chat, err := a.localStore().ChatDoc(item.ChatID)
				if err != nil {
					t.Fatal(err)
				}
				if row := chat.Items["mg-m1"]; row == nil || row.Author != localstore.MainGroupDeliveryAuthor {
					t.Fatalf("delivery row = %+v", row)
				}
				// The row is durable whether or not the workspace chat row has
				// synced yet; the executor only needs the binding at claim time.
				if _, _, err := a.localStore().ChatItemExec(item.ChatID, "mg-m1"); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			item, _ := svc.Item("m1")
			t.Fatalf("delivery did not reach the Bot chat: %+v", item)
		}
	}
}
