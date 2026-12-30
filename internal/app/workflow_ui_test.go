package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type workflowDocStore struct {
	mu       sync.Mutex
	chats    []Chat
	projects []Project
	writes   chan string
}

func newWorkflowDocStore() *workflowDocStore {
	return &workflowDocStore{
		writes: make(chan string, 16),
	}
}

func (s *workflowDocStore) LoadChats(_ context.Context) ([]Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneChats(s.chats), nil
}

func (s *workflowDocStore) UpdateChatFields(chat Chat) error {
	s.mu.Lock()
	found := false
	for i := range s.chats {
		if s.chats[i].ID == chat.ID {
			s.chats[i] = chat
			found = true
			break
		}
	}
	if !found {
		s.chats = append(s.chats, chat)
	}
	s.mu.Unlock()
	select {
	case s.writes <- "chat":
	default:
	}
	return nil
}

func (s *workflowDocStore) RemoveChat(id string) error {
	s.mu.Lock()
	out := s.chats[:0]
	for _, c := range s.chats {
		if c.ID != id {
			out = append(out, c)
		}
	}
	s.chats = out
	s.mu.Unlock()
	select {
	case s.writes <- "chat.delete":
	default:
	}
	return nil
}

func (s *workflowDocStore) LoadProjects(_ context.Context) ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneProjects(s.projects), nil
}

func (s *workflowDocStore) UpsertProject(p Project) error {
	s.mu.Lock()
	found := false
	for i := range s.projects {
		if s.projects[i].ID == p.ID {
			s.projects[i] = p
			found = true
			break
		}
	}
	if !found {
		s.projects = append(s.projects, p)
	}
	s.mu.Unlock()
	select {
	case s.writes <- "project":
	default:
	}
	return nil
}

func (s *workflowDocStore) RemoveProject(id string) error {
	s.mu.Lock()
	out := s.projects[:0]
	for _, p := range s.projects {
		if p.ID != id {
			out = append(out, p)
		}
	}
	s.projects = out
	s.mu.Unlock()
	select {
	case s.writes <- "project.delete":
	default:
	}
	return nil
}

func (s *workflowDocStore) waitWrite(t *testing.T) string {
	t.Helper()
	select {
	case kind := <-s.writes:
		return kind
	case <-time.After(2 * time.Second):
		t.Fatal("the document was never written")
		return ""
	}
}

func (s *workflowDocStore) storedChats() []Chat {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneChats(s.chats)
}

func (s *workflowDocStore) storedProjects() []Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneProjects(s.projects)
}

func postedCallbacks(a *App) chan func() {
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	return posted
}

func runPosted(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the save callback never ran")
	}
}

func loadedChats(a *App, names ...string) []*chatState {
	chats := make([]*chatState, 0, len(names))
	for _, name := range names {
		chats = append(chats, newChatState(name, ""))
	}
	a.chats = chats
	if len(chats) > 0 {
		a.activeChatID = chats[0].meta.ID
		a.loadActiveMirror(chats[0])
	}
	a.chatsLoaded = true
	return chats
}

func TestRenameChatRejectsAnEmptyName(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.chatsLoaded = true

	if a.renameChat(c.meta.ID, "   ") {
		t.Fatal("an empty name must be refused")
	}
	if c.meta.Title != "chat 1" {
		t.Fatalf("title changed to %q", c.meta.Title)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "不能为空") {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestRenameChatTruncatesALongName(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.chatsLoaded = true

	if !a.renameChat(c.meta.ID, strings.Repeat("长", 200)) {
		t.Fatal("rename refused")
	}
	if got := len([]rune(c.meta.Title)); got != maxChatTitleRunes {
		t.Fatalf("title has %d runes, want %d", got, maxChatTitleRunes)
	}
}

func TestRenameChatPersistsToTheChatsDocument(t *testing.T) {
	a := New("")
	store := newWorkflowDocStore()
	a.docsOverride = store
	posted := postedCallbacks(a)
	c := activeChat(t, a)
	a.chatsLoaded = true

	if !a.renameChat(c.meta.ID, "  fixed   login ") {
		t.Fatal("rename refused")
	}
	if c.meta.Title != "fixed login" {
		t.Fatalf("title %q", c.meta.Title)
	}

	runPosted(t, posted)
	if kind := store.waitWrite(t); kind != "chat" {
		t.Fatalf("wrote %q", kind)
	}
	chats := store.storedChats()
	if len(chats) != 1 || chats[0].Title != "fixed login" {
		t.Fatalf("chats %+v", chats)
	}
}

func TestRenameProjectRejectsAnEmptyName(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.projectsLoaded = true

	if a.renameProject("abcdef01", "  ") {
		t.Fatal("an empty project name must be refused")
	}
	if a.projects[0].Name != "jijm" {
		t.Fatalf("project name changed to %q", a.projects[0].Name)
	}
}

func TestRenameProjectPersistsToTheProjectsDocument(t *testing.T) {
	a := New("")
	store := newWorkflowDocStore()
	a.docsOverride = store
	posted := postedCallbacks(a)
	a.projects = testProjects()
	store.projects = cloneProjects(a.projects)
	a.projectsLoaded = true

	if !a.renameProject("abcdef01", "  review  box ") {
		t.Fatal("rename refused")
	}
	runPosted(t, posted)

	store.waitWrite(t)
	projects := store.storedProjects()
	if len(projects) != 2 || projects[0].Name != "review box" {
		t.Fatalf("projects %+v", projects)
	}
	if a.projects[0].Name != "review box" {
		t.Fatalf("in-memory project %+v", a.projects[0])
	}
}

func TestDeleteChatAsksFirstAndNamesItsWorkers(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	a.runs = []Run{
		{ID: "r1", ChatID: chats[1].meta.ID, State: "live", Terminal: "t7"},
		{ID: "r2", ChatID: chats[1].meta.ID, State: "finished", Terminal: "t8"},
	}

	a.requestDeleteChat(chats[1].meta.ID)
	if want := sidebarChatTitle(chats[1].meta.Title); !a.confirmDialog.open || a.confirmDialog.name != want {
		t.Fatalf("dialog %+v, want name %q", a.confirmDialog, want)
	}
	if !strings.Contains(a.confirmDialog.impact, "1 个关联 worker") {
		t.Fatalf("impact %q", a.confirmDialog.impact)
	}

	a.cancelDelete()
	if len(a.chats) != 2 {
		t.Fatalf("cancel deleted: %d chats", len(a.chats))
	}

	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	if len(a.chats) != 2 || !a.chatDeleting(chats[1].meta.ID) {
		t.Fatalf("confirm removed the chat before its sidecar closed: %+v", a.chats)
	}
	finishPendingChatDeletes(a)
	if len(a.chats) != 1 || a.chats[0].meta.Title != "chat 1" {
		t.Fatalf("chats after delete %+v", a.chats)
	}
	if a.chatDeleting(chats[1].meta.ID) || len(a.deleting) != 0 {
		t.Fatalf("delete state survived: %+v", a.deleting)
	}
}

func TestDeleteChatWithNoWorkersHasNoImpactSentence(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "chat 1", "chat 2")
	chats[1].items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "hello"}}

	a.requestDeleteChat(chats[1].meta.ID)
	if a.confirmDialog.impact != "" {
		t.Fatalf("impact %q, want none when nothing is running", a.confirmDialog.impact)
	}
}

func TestDeleteNeverSentChatSkipsConfirmation(t *testing.T) {
	setup := func(mutate func(c *chatState)) (*App, *chatState) {
		a := New("")
		a.deleteDwell = 0
		chats := loadedChats(a, "chat 1", "chat 2")
		if mutate != nil {
			mutate(chats[1])
		}
		return a, chats[1]
	}

	a, c := setup(nil)
	if !a.chatNeverSent(c) {
		t.Fatal("an untouched default chat must count as never sent")
	}
	a.requestDeleteChat(c.meta.ID)
	if a.confirmDialog.open {
		t.Fatalf("never-sent chat asked first: %+v", a.confirmDialog)
	}
	if !a.chatDeleting(c.meta.ID) {
		t.Fatalf("never-sent chat did not begin deleting: %+v", a.deleting)
	}
	finishPendingChatDeletes(a)
	if len(a.chats) != 1 || a.chats[0].meta.Title != "chat 1" {
		t.Fatalf("chats after delete %+v", a.chats)
	}

	for name, mutate := range map[string]func(c *chatState){
		"sent":      func(c *chatState) { c.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "hello"}} },
		"draft":     func(c *chatState) { c.draft = "half typed" },
		"session":   func(c *chatState) { c.meta.SessionID = "session-1" },
		"renamed":   func(c *chatState) { c.meta.Title = "mine"; c.meta.TitleLocked = true },
		"attaching": func(c *chatState) { c.images = []ChatImage{{}} },
	} {
		a, c := setup(mutate)
		if a.chatNeverSent(c) {
			t.Fatalf("%s: chat must not count as never sent", name)
		}
		a.requestDeleteChat(c.meta.ID)
		if !a.confirmDialog.open {
			t.Fatalf("%s: delete did not ask first", name)
		}
		if a.chatDeleting(c.meta.ID) {
			t.Fatalf("%s: delete began before confirmation", name)
		}
	}
}

func TestDeleteChatClearsItsPanelsAndDraft(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	second := chats[1]
	a.selectChat(second.meta.ID)
	second.items = []ChatItem{
		{ID: "tool:1", Kind: ChatTool},
		{ID: "run:r1", Kind: ChatRun, RunID: "r1"},
	}
	a.draft = "half typed"
	a.toolGroups["tool:1"] = true

	a.runs = []Run{{ID: "r1", ChatID: second.meta.ID, State: "live", Terminal: "t9"}}
	b := a.chatTerminalBucketFor(second.meta.ID)
	b.open = true
	b.active = "t9"

	a.requestDeleteChat(second.meta.ID)
	a.confirmDelete()

	if len(a.chats) != 2 || !a.chatDeleting(second.meta.ID) {
		t.Fatalf("the confirmed delete removed the chat early: %+v", a.chats)
	}
	finishPendingChatDeletes(a)

	if a.toolGroups["tool:1"] {
		t.Fatal("the deleted chat's tool group survived")
	}
	if a.chatTerm.byChat[second.meta.ID] != nil {
		t.Fatalf("chat terminal bucket survived delete: %+v", a.chatTerm.byChat[second.meta.ID])
	}
	if a.draft != "" {
		t.Fatalf("draft survived the delete: %q", a.draft)
	}
}

func TestDeleteProjectAsksFirstAndNamesItsWorkers(t *testing.T) {
	a := New("")
	store := newWorkflowDocStore()
	a.docsOverride = store
	posted := postedCallbacks(a)
	a.projects = testProjects()
	store.projects = cloneProjects(a.projects)
	a.projectsLoaded = true
	a.runs = []Run{{ID: "r1", State: "live", Host: "box", Cwd: "/srv/app/sub"}}

	a.requestDeleteProject("abcdef01")
	if !a.confirmDialog.open || a.confirmDialog.name != "jijm" {
		t.Fatalf("dialog %+v", a.confirmDialog)
	}
	if !strings.Contains(a.confirmDialog.impact, "1 个关联 worker") {
		t.Fatalf("impact %q", a.confirmDialog.impact)
	}

	a.cancelDelete()
	if len(a.projects) != 2 {
		t.Fatalf("cancel deleted: %d projects", len(a.projects))
	}

	a.requestDeleteProject("abcdef01")
	a.confirmDelete()
	runPosted(t, posted)
	store.waitWrite(t)

	if len(a.projects) != 1 || a.projects[0].ID != "abcdef02" {
		t.Fatalf("projects after delete %+v", a.projects)
	}
}

func TestFilterMatchesProjectsAndChats(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	loadedChats(a, "alpha chat", "beta chat")

	a.sidebarFilter = "docs"
	if got := a.filteredProjects(); len(got) != 1 || got[0].Name != "docs" {
		t.Fatalf("projects %+v", got)
	}
	if got := a.filteredChats(); len(got) != 0 {
		t.Fatalf("chats %+v", got)
	}

	a.sidebarFilter = "beta"
	if got := a.filteredChats(); len(got) != 1 || got[0].meta.Title != "beta chat" {
		t.Fatalf("chats %+v", got)
	}
}

func TestProjectRenameButtonWritesTheDocument(t *testing.T) {
	a := New("")
	store := newWorkflowDocStore()
	a.docsOverride = store
	posted := postedCallbacks(a)
	a.projects = testProjects()
	store.projects = cloneProjects(a.projects)
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	if err := tt.Click("rename project docs"); err != nil {
		t.Fatal(err)
	}
	if !a.projectPathEdit.renameOpen || a.projectPathEdit.renameID != a.projects[1].ID {
		t.Fatalf("rename did not open inline: %+v", a.projectPathEdit)
	}
	if err := tt.Click("rename project name"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("documentation")
	tt.Frame()
	if err := tt.Click("save project rename"); err != nil {
		t.Fatal(err)
	}

	runPosted(t, posted)
	store.waitWrite(t)
	projects := store.storedProjects()
	if len(projects) != 2 || projects[1].Name != "documentation" {
		t.Fatalf("rename not persisted: %+v", projects)
	}
	tt.Frame()
	if !tt.HasText("project row documentation") {
		t.Fatalf("modal did not show the new name: %q", tt.Texts())
	}
}

func TestProjectDeleteButtonConfirmsBeforeDeleting(t *testing.T) {
	a := New("")
	store := newWorkflowDocStore()
	a.docsOverride = store
	posted := postedCallbacks(a)
	a.projects = testProjects()
	store.projects = cloneProjects(a.projects)
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	a.runs = []Run{{ID: "r1", State: "live", Host: "box", Cwd: "/srv/app/sub"}}
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	if err := tt.Click("delete project jijm"); err != nil {
		t.Fatal(err)
	}
	if !a.confirmDialog.open || a.confirmDialog.name != "jijm" {
		t.Fatalf("confirmation %+v", a.confirmDialog)
	}
	if !tt.HasText("关联 worker") {
		t.Fatalf("running workers not named: %q", tt.Texts())
	}
	if len(a.projects) != 2 {
		t.Fatal("the dialog deleted before confirmation")
	}

	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	runPosted(t, posted)
	store.waitWrite(t)
	if len(a.projects) != 1 || a.projects[0].ID != "abcdef02" {
		t.Fatalf("projects after delete %+v", a.projects)
	}
}

func TestBotRowRenameChangesOnlyItsTarget(t *testing.T) {
	englishUI(t)
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "PM"
	second := secondBotRecord()
	chats := []Chat{
		{ID: "bbbb0001", Title: "PM", ProjectID: "p1", Role: ChatRoleBot, BotID: primary.Key()},
		{ID: "bbbb0002", Title: "Bot 2", ProjectID: "p1", Role: ChatRoleBot, BotID: second.Key()},
	}
	f := newBotLifecycleFixture(t, []Bot{primary, second}, chats)
	a := f.app
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	expandBotsForTest(t, tt)

	if err := tt.RightClick("bot row Bot 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Rename…"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || a.renameDialog.kind != renameBotKind {
		t.Fatalf("the card menu did not open the bot rename form: %+v", a.renameDialog)
	}
	if err := tt.Click("rename name"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("Relay")
	if err := tt.Click("confirm rename"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	bots, err := ListBots(f.ctx(), f.store, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 2 || bots[0].Name != "PM" || bots[1].Name != "Relay" {
		t.Fatalf("bot records after rename = %+v", bots)
	}
	if a.chatByID("bbbb0001").meta.Title != "PM" {
		t.Fatalf("renaming the second bot changed the primary chat: %q",
			a.chatByID("bbbb0001").meta.Title)
	}
	if a.chatByID("bbbb0002").meta.Title != "Relay" {
		t.Fatalf("the renamed bot's chat title = %q", a.chatByID("bbbb0002").meta.Title)
	}
	if !tt.HasText("Relay") {
		t.Fatalf("the Bot card did not adopt the new name: %q", tt.Texts())
	}
}

func TestBotRowDeleteDisablesPrimaryAndArchivesSecond(t *testing.T) {
	englishUI(t)
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "PM"
	second := secondBotRecord()
	chats := []Chat{
		{ID: "bbbb0001", Title: "PM", ProjectID: "p1", Role: ChatRoleBot, BotID: primary.Key(), Updated: 1_000},
		{ID: "bbbb0002", Title: "Bot 2", ProjectID: "p1", Role: ChatRoleBot, BotID: second.Key(), Updated: 5_000},
		{ID: "cccc0001", Title: "primary work", ProjectID: "p1", Role: ChatRoleWork,
			BotID: primary.Key(), ParentChat: "bbbb0001", Updated: 2_000},
		{ID: "cccc0002", Title: "second work", ProjectID: "p1", Role: ChatRoleWork,
			BotID: second.Key(), ParentChat: "bbbb0002", Updated: 6_000},
		{ID: "dddd0001", Title: "my chat", ProjectID: "p1", Role: ChatRoleUser, Updated: 4_000},
	}
	f := newBotLifecycleFixture(t, []Bot{primary, second}, chats)
	a := f.app
	a.selectedProjectID = "p1"
	a.activeChatID = "bbbb0002"
	a.loadActiveMirror(a.chatByID("bbbb0002"))
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	expandBotsForTest(t, tt)

	if err := tt.RightClick("bot row PM"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if info, ok := tt.AccessNamed("Delete Bot"); !ok || !info.Disabled {
		t.Fatalf("deleting the primary bot was not disabled: %+v %v", info, ok)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	expandBotsForTest(t, tt)

	if err := tt.RightClick("bot row Bot 2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Delete Bot"); err != nil {
		t.Fatal(err)
	}
	if !a.confirmDialog.open || a.confirmDialog.kind != deleteBotKind {
		t.Fatalf("the bot delete did not ask first: %+v", a.confirmDialog)
	}
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"归档", "Goals", "记忆", "不会删除聊天记录"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("bot delete confirmation is missing %q: %q", want, texts)
		}
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	project, ok := a.projectByID("p1")
	if !ok || len(ProjectBots(project)) != 1 || ProjectBots(project)[0].Key() != "p1" {
		t.Fatalf("bots after delete = %+v", ProjectBots(project))
	}
	for _, id := range []string{"bbbb0002", "cccc0002"} {
		if c := a.chatByID(id); c == nil || !chatArchived(c) {
			t.Fatalf("chat %q was not archived: %+v", id, c)
		}
	}
	for _, id := range []string{"bbbb0001", "cccc0001", "dddd0001"} {
		if c := a.chatByID(id); c == nil || chatArchived(c) {
			t.Fatalf("chat %q was archived: %+v", id, c)
		}
	}
	if a.activeChatID != "dddd0001" {
		t.Fatalf("after deleting the open bot, active chat = %q, want the project's most recent session",
			a.activeChatID)
	}
	if tt.HasText("Bot 2") {
		t.Fatalf("the deleted bot is still drawn: %q", tt.Texts())
	}
}

func TestDeleteDialogOpensWithoutCancelTooltip(t *testing.T) {
	a := New("")
	c := a.active()
	c.meta.Title = "新会话"
	a.confirmDialog.open = true
	a.confirmDialog.kind = deleteChatKind
	a.confirmDialog.id = c.meta.ID
	a.confirmDialog.name = c.meta.Title
	tt := ui.NewTester(a.View, float32(1000), float32(700))
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("取消") || !tt.HasText("删除") {
		t.Fatalf("delete dialog buttons missing: %q", tt.Texts())
	}
	if tt.HasText("取消并关闭") {
		t.Fatalf("auto-focused cancel button popped a redundant tooltip: %q", tt.Texts())
	}
}
