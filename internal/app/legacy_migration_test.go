package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/migrate"
)

// legacyHCStore is the read-only stand-in for the hc document server the
// one-time migration reads. DocSet records a violation instead of writing:
// after the local service opens, hc must never be written again.
type legacyHCStore struct {
	mu     sync.Mutex
	docs   map[string]json.RawMessage
	getErr error
	gets   int
	sets   int
}

func newLegacyHCStore(t *testing.T) *legacyHCStore {
	t.Helper()
	return &legacyHCStore{docs: make(map[string]json.RawMessage)}
}

func (f *legacyHCStore) seed(t *testing.T, name string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[name] = raw
}

func (f *legacyHCStore) setGetErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getErr = err
}

func (f *legacyHCStore) getCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets
}

func (f *legacyHCStore) setCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sets
}

func (f *legacyHCStore) DocGet(_ context.Context, name string) (json.RawMessage, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.getErr != nil {
		return nil, 0, f.getErr
	}
	raw, ok := f.docs[name]
	if !ok {
		return nil, 0, &hc.RPCError{Code: -32000, Message: "not_found: " + name}
	}
	return append(json.RawMessage(nil), raw...), 1, nil
}

func (f *legacyHCStore) DocSet(context.Context, string, any, uint64) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets++
	return 0, errors.New("app: hc DocSet called after local docs opened")
}

// newMigrationHarness opens a local service and an App that posts every UI
// callback to the returned channel, so the test drives the migration and
// its reloads deterministically.
func newMigrationHarness(t *testing.T, dir string) (*App, *localDocsService, *legacyHCStore, chan func()) {
	t.Helper()
	svc := mustOpenLocalDocs(t, dir)
	legacy := newLegacyHCStore(t)
	posted := make(chan func(), 64)
	a := New("")
	a.localDocs = svc
	a.legacyDocs = legacy
	a.post = func(fn func()) { posted <- fn }
	return a, svc, legacy, posted
}

// waitMigrationSettled runs posted callbacks until the migration attempt is
// no longer in flight, then drains the reload/replay callbacks it started.
func waitMigrationSettled(t *testing.T, a *App, posted chan func()) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for a.legacyMigrationRunning {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the legacy migration did not finish")
		}
	}
	drainPosts(t, posted)
}

// drainUntil runs posted callbacks until done reports true, so a background
// document read can install its result before the test looks at it.
func drainUntil(t *testing.T, posted chan func(), timeout time.Duration, done func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if done() {
			return
		}
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the posted callback that installs the expected state never arrived")
		}
	}
}

// writeLegacyTranscript writes one Claude session under the project
// directory Claude Code would use, so the migration resolves it the same
// way the live replay does.
func writeLegacyTranscript(t *testing.T, projectDir, sessionID string) string {
	t.Helper()
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("mkdir transcript dir: %v", err)
	}
	path := filepath.Join(projectDir, sessionID+".jsonl")
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-11-04T08:22:56.087Z","message":{"role":"user","content":"hello"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-11-04T08:22:57Z","message":{"role":"assistant","content":[{"type":"text","text":"working"},{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/tmp/migrated.go","old_string":"a","new_string":"b"}}]}}`,
		`{"type":"user","uuid":"r1","timestamp":"2026-11-04T08:22:58Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok","is_error":false}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return path
}

func findChatItem(items []ChatItem, kind ChatKind) *ChatItem {
	for i := range items {
		if items[i].Kind == kind {
			return &items[i]
		}
	}
	return nil
}

// TestLegacyMigrationImportsAndRestarts is the task's failing test: the
// desktop imports the legacy hc documents and transcript once, writes the
// marker, projects the imported history, and a restart with no hc shows the
// same conversation from the chat document.
func TestLegacyMigrationImportsAndRestarts(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	projectDir := t.TempDir()
	const sessionID = "session-legacy-1"
	writeLegacyTranscript(t, localProjectDir(configDir, projectDir), sessionID)

	docsDir := t.TempDir()
	a, svc, legacy, posted := newMigrationHarness(t, docsDir)
	a.cwd = projectDir
	legacy.seed(t, ProjectsDoc, projectsDoc{Projects: []Project{{
		ID: "p1", Name: "legacy", Path: projectDir, Created: 1762300000,
	}}})
	legacy.seed(t, ChatsDoc, chatsDoc{Chats: []Chat{{
		ID: "c1c1c1c1", Title: "legacy chat", SessionID: sessionID, ProjectID: "p1",
		Created: 1762300000, Updated: 1762300000000,
	}}})

	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)

	if !svc.MigrationDone() {
		t.Fatal("the migration did not write its marker")
	}
	info, err := os.Stat(svc.migrationMarkerPath())
	if err != nil {
		t.Fatalf("stat marker: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("marker mode = %o, want 600", perm)
	}

	projects := svc.ProjectList()
	if len(projects) != 1 || projects[0].ID != "p1" || projects[0].Path != projectDir {
		t.Fatalf("migrated projects = %+v", projects)
	}
	chats := svc.ChatList()
	if len(chats) != 1 || chats[0].ID != "c1c1c1c1" || chats[0].SessionID != sessionID {
		t.Fatalf("migrated chats = %+v", chats)
	}

	c := a.chatByID("c1c1c1c1")
	if c == nil {
		t.Fatalf("the UI did not install the migrated chat: %+v", a.chats)
	}
	drainUntil(t, posted, 5*time.Second, func() bool { return len(c.items) >= 3 })
	if len(c.items) != 3 {
		t.Fatalf("migrated rows = %d, want 3: %+v", len(c.items), c.items)
	}
	if c.items[0].Kind != ChatUser || c.items[0].Text != "hello" {
		t.Fatalf("row 0 = %+v", c.items[0])
	}
	if c.items[1].Kind != ChatAssistant || c.items[1].Text != "working" {
		t.Fatalf("row 1 = %+v", c.items[1])
	}
	tool := findChatItem(c.items, ChatTool)
	if tool == nil {
		t.Fatalf("migrated tool row is missing: %+v", c.items)
	}
	if tool.ToolName != "Edit" {
		t.Fatalf("tool name = %q", tool.ToolName)
	}
	if tool.ToolDetail == "" {
		t.Fatalf("tool detail was not recomputed from tool_input: %+v", tool)
	}
	if !tool.ToolDone || !tool.ToolOK || tool.ToolUnknown {
		t.Fatalf("tool result fields = %+v", tool)
	}
	if tool.ToolSummary != "ok" {
		t.Fatalf("tool summary = %q", tool.ToolSummary)
	}
	var input map[string]string
	if err := json.Unmarshal(tool.ToolInput, &input); err != nil {
		t.Fatalf("tool input is not JSON bytes: %s (%v)", tool.ToolInput, err)
	}
	if input["file_path"] != "/tmp/migrated.go" {
		t.Fatalf("tool input = %s", tool.ToolInput)
	}
	if len(tool.Files) != 1 || tool.Files[0].path != "/tmp/migrated.go" {
		t.Fatalf("tool files were not recomputed from tool_input: %+v", tool.Files)
	}

	// The marker makes the migration one-shot: later hc documents must not
	// be read or imported again.
	gets := legacy.getCount()
	legacy.seed(t, ProjectsDoc, projectsDoc{Projects: []Project{
		{ID: "p1", Name: "legacy", Path: projectDir, Created: 1762300000},
		{ID: "p2", Name: "later", Path: projectDir, Created: 1762400000},
	}})
	a.maybeMigrateLegacy()
	drainPosts(t, posted)
	if legacy.getCount() != gets {
		t.Fatalf("a second migration read the hc documents")
	}
	if got := len(svc.ProjectList()); got != 1 {
		t.Fatalf("a second migration imported %d projects, want 1", got)
	}

	docIDs := make([]string, len(c.items))
	for i := range c.items {
		docIDs[i] = c.items[i].DocID
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close service: %v", err)
	}

	// A fresh App against the same directory with no hc at all still shows
	// the conversation, rebuilt from the chat document.
	reopened := mustOpenLocalDocs(t, docsDir)
	postedRestart := make(chan func(), 64)
	b := New("")
	b.localDocs = reopened
	b.post = func(fn func()) { postedRestart <- fn }
	b.loadProjects()
	b.loadChats()
	restarted := func() *chatState { return b.chatByID("c1c1c1c1") }
	drainUntil(t, postedRestart, 5*time.Second, func() bool {
		chat := restarted()
		return chat != nil && len(chat.items) >= 3
	})
	drainPosts(t, postedRestart)

	restartedChat := restarted()
	if restartedChat == nil {
		t.Fatalf("the restart did not load the chat document: %+v", b.chats)
	}
	if len(restartedChat.items) != 3 {
		t.Fatalf("restart rows = %d, want 3: %+v", len(restartedChat.items), restartedChat.items)
	}
	for i := range restartedChat.items {
		if restartedChat.items[i].DocID != docIDs[i] {
			t.Fatalf("restart row %d DocID = %q, want %q",
				i, restartedChat.items[i].DocID, docIDs[i])
		}
	}
	restartedTool := findChatItem(restartedChat.items, ChatTool)
	if restartedTool == nil || restartedTool.ToolDetail == "" || len(restartedTool.Files) != 1 {
		t.Fatalf("restart tool row = %+v", restartedTool)
	}
	if restartedTool.Files[0].path != "/tmp/migrated.go" {
		t.Fatalf("restart tool files = %+v", restartedTool.Files)
	}
	if legacy.setCount() != 0 {
		t.Fatalf("the app wrote %d hc documents", legacy.setCount())
	}
}

// TestLegacyMigrationMissingDocsWritesMarker covers an install that never
// used hc documents: the empty import is still a successful migration.
func TestLegacyMigrationMissingDocsWritesMarker(t *testing.T) {
	docsDir := t.TempDir()
	a, svc, legacy, posted := newMigrationHarness(t, docsDir)

	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)

	if !svc.MigrationDone() {
		t.Fatal("a missing hc document must still write the migration marker")
	}
	if len(svc.ProjectList()) != 0 {
		t.Fatalf("empty migration imported projects: %+v", svc.ProjectList())
	}
	// Once the marker exists the normal first-run behavior may save the
	// startup chat; no imported chat may appear beside it.
	for _, chat := range svc.ChatList() {
		if chat.ID != a.startupChatID {
			t.Fatalf("empty migration imported a chat: %+v", chat)
		}
	}
	if legacy.setCount() != 0 {
		t.Fatalf("the migration wrote hc documents")
	}
}

// TestLegacyMigrationTransportFailureRetries covers a connection that fails
// mid-read: the marker stays absent, so the next connection tries again.
func TestLegacyMigrationTransportFailureRetries(t *testing.T) {
	docsDir := t.TempDir()
	a, svc, legacy, posted := newMigrationHarness(t, docsDir)
	legacy.setGetErr(errors.New("connection reset"))

	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)
	if svc.MigrationDone() {
		t.Fatal("a transport failure wrote the migration marker")
	}
	if a.legacyMigrationRunning {
		t.Fatal("a failed attempt left the migration marked as running")
	}

	legacy.setGetErr(nil)
	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)
	if !svc.MigrationDone() {
		t.Fatal("the retry after a transport failure did not write the marker")
	}
}

// TestLegacyMigrationHoldsPlaceholderChat covers the startup ordering: the
// untouched placeholder chat must not be written before migration, and a
// message typed before migration must keep its chat and row.
func TestLegacyMigrationHoldsPlaceholderChat(t *testing.T) {
	docsDir := t.TempDir()
	t.Setenv("JIJM_DOCS", docsDir)
	legacy := newLegacyHCStore(t)
	posted := make(chan func(), 64)
	a := New("")
	a.legacyDocs = legacy
	a.post = func(fn func()) { posted <- fn }

	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("openLocalDocuments did not open the service")
	}
	a.loadProjects()
	a.loadChats()
	drainPosts(t, posted)
	if chats := a.localDocs.ChatList(); len(chats) != 0 {
		t.Fatalf("the startup placeholder reached the workspace before migration: %+v", chats)
	}

	// The person sends before the migration has run.
	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	a.sendTurn(c, "typed before migration", nil)
	drainPosts(t, posted)
	chats := a.localDocs.ChatList()
	if len(chats) != 1 || chats[0].ID != c.meta.ID {
		t.Fatalf("the chat typed into before migration was not saved: %+v", chats)
	}
	items, err := a.localDocs.LoadChatItems(c.meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 || items[0].Text != "typed before migration" {
		t.Fatalf("the pre-migration row was not persisted: %+v", items)
	}

	// The migration then imports a legacy chat; the person's chat and its
	// row survive beside it.
	legacy.seed(t, ChatsDoc, chatsDoc{Chats: []Chat{{
		ID: "c1c1c1c1", Title: "legacy chat", Created: 1762300000, Updated: 1762300000000,
	}}})
	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)

	if a.chatByID(c.meta.ID) == nil {
		t.Fatalf("migration lost the chat typed into before it: %+v", a.chats)
	}
	if a.chatByID("c1c1c1c1") == nil {
		t.Fatalf("migration did not install the legacy chat: %+v", a.chats)
	}
	if a.chatByID(c.meta.ID).items[0].Text != "typed before migration" {
		t.Fatalf("migration lost the pre-migration row: %+v", a.chatByID(c.meta.ID).items)
	}
	if legacy.setCount() != 0 {
		t.Fatalf("the app wrote hc documents")
	}
}

// TestLegacyMigrationHoldsPlaceholderWithRunningApp reproduces production
// startup ordering: the app has a run context and restores a session id, so
// the startup chat's sidecar starts before migration. Starting a sidecar is
// not the person using the chat, and must not let the placeholder into the
// workspace ahead of the import.
func TestLegacyMigrationHoldsPlaceholderWithRunningApp(t *testing.T) {
	docsDir := t.TempDir()
	t.Setenv("JIJM_DOCS", docsDir)
	posted := make(chan func(), 64)
	a := New("")
	a.post = func(fn func()) { posted <- fn }
	a.runCtx = context.Background()
	a.restoreSessionID = "sess-legacy-1"

	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("openLocalDocuments did not open the service")
	}
	a.loadProjects()
	a.loadChats()
	drainPosts(t, posted)
	// The save started by applyLoadedChats runs in a goroutine; wait for it
	// so a late write cannot make this assertion race.
	deadline := time.After(2 * time.Second)
	for a.chatsSaving {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the chat save did not settle")
		}
	}
	drainPosts(t, posted)

	if chats := a.localDocs.ChatList(); len(chats) != 0 {
		t.Fatalf("the startup placeholder reached the workspace before migration: %+v", chats)
	}
}

// TestLegacyMigrationHoldsStartupChatWithNotice covers a sidecar that failed
// to start before migration: the failure notice is not the person using the
// chat, so the startup chat must stay out of the workspace.
func TestLegacyMigrationHoldsStartupChatWithNotice(t *testing.T) {
	docsDir := t.TempDir()
	t.Setenv("JIJM_DOCS", docsDir)
	posted := make(chan func(), 64)
	a := New("")
	a.post = func(fn func()) { posted <- fn }

	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("openLocalDocuments did not open the service")
	}
	a.loadProjects()
	a.loadChats()
	drainPosts(t, posted)

	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	c.items = append(c.items, ChatItem{
		ID: "notice:startup", Kind: ChatNotice, Text: "sidecar failed", IsErr: true,
	})
	a.saveChats()
	deadline := time.After(2 * time.Second)
	for a.chatsSaving {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the chat save did not settle")
		}
	}
	drainPosts(t, posted)

	if chats := a.localDocs.ChatList(); len(chats) != 0 {
		t.Fatalf("a startup notice released the pre-migration hold: %+v", chats)
	}
}

// TestLegacyMigrationHoldsRenamedStartupChat covers a rename before the
// migration: a chosen name makes the chat real, so it is written even
// though it has no message, and a restart without hc still finds it.
func TestLegacyMigrationHoldsRenamedStartupChat(t *testing.T) {
	docsDir := t.TempDir()
	t.Setenv("JIJM_DOCS", docsDir)
	posted := make(chan func(), 64)
	a := New("")
	a.legacyDocs = newLegacyHCStore(t)
	a.post = func(fn func()) { posted <- fn }

	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("openLocalDocuments did not open the service")
	}
	a.loadProjects()
	a.loadChats()
	drainPosts(t, posted)
	if chats := a.localDocs.ChatList(); len(chats) != 0 {
		t.Fatalf("the startup placeholder reached the workspace before migration: %+v", chats)
	}

	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	if !a.renameChat(c.meta.ID, "kept across restart") {
		t.Fatal("renameChat refused the name")
	}
	drainPosts(t, posted)
	chats := a.localDocs.ChatList()
	if len(chats) != 1 || chats[0].ID != c.meta.ID || chats[0].Title != "kept across restart" {
		t.Fatalf("the renamed chat was not saved: %+v", chats)
	}

	if err := a.localDocs.Close(); err != nil {
		t.Fatalf("close service: %v", err)
	}
	reopened := mustOpenLocalDocs(t, docsDir)
	postedRestart := make(chan func(), 64)
	b := New("")
	b.localDocs = reopened
	b.post = func(fn func()) { postedRestart <- fn }
	b.loadProjects()
	b.loadChats()
	drainPosts(t, postedRestart)

	got := b.chatByID(c.meta.ID)
	if got == nil {
		t.Fatalf("the renamed chat did not survive a restart: %+v", b.chats)
	}
	if got.meta.Title != "kept across restart" {
		t.Fatalf("restored title = %q", got.meta.Title)
	}
}

// TestLegacyMigrationDeviceIsPerInstall keeps two desktops' migration ops in
// different sequence spaces. A fixed author would collide when their
// workspaces later sync, and one side's imported metadata would be dropped.
func TestLegacyMigrationDeviceIsPerInstall(t *testing.T) {
	first := legacyMigrationDeviceFor("1111111111111111")
	second := legacyMigrationDeviceFor("2222222222222222")
	if !isLowerHex(first, 16) || !isLowerHex(second, 16) {
		t.Fatalf("migration device ids = %q, %q; want 16 lowercase hex", first, second)
	}
	if first == second {
		t.Fatalf("two installs share migration device id %q", first)
	}
	if again := legacyMigrationDeviceFor("1111111111111111"); again != first {
		t.Fatalf("migration device id is not stable: %q then %q", first, again)
	}
}

// TestLegacyMigrationResumesAfterTailShift covers a failed import that is
// retried after the transcript grew past the cap: the tail window now starts
// later, so every old op's sequence shifts. Re-importing must add the new
// rows and must not append a second text chunk to rows already imported.
func TestLegacyMigrationResumesAfterTailShift(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const chatID = "c1c1c1c1"
	chat := migrate.Chat{ID: chatID, Title: "resume", SessionID: "sess-resume"}
	line := func(uuid, text string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":"2026-11-04T08:22:56Z","message":{"role":"user","content":%q}}`, uuid, text)
	}
	old := []string{line("u1", "one"), line("u2", "two"), line("u3", "three")}
	newLine := line("u4", "four")
	dir := t.TempDir()
	writeLines := func(name string, lines []string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatalf("write transcript: %v", err)
		}
		return path
	}
	build := func(path string, capBytes int64) migrate.Result {
		t.Helper()
		res, err := migrate.Build(migrate.Input{
			WorkspaceID:    svc.WorkspaceID(),
			DeviceID:       svc.DeviceID(),
			LegacyDeviceID: "aaaaaaaaaaaaaaaa",
			NowMS:          1762300000000,
			Chats:          []migrate.Chat{chat},
			TranscriptPath: map[string]string{chatID: path},
			CapBytes:       capBytes,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return res
	}

	firstPath := writeLines("first.jsonl", old)
	first := build(firstPath, 1<<20)
	if err := svc.ImportChatOps(chatID, first.ChatOps[chatID]); err != nil {
		t.Fatalf("first ImportChatOps: %v", err)
	}

	// The retry sees a new leading line and a new trailing line. With the
	// cap covering only the last three records, the window starts at "two"
	// and every op shifts.
	secondPath := writeLines("second.jsonl", append([]string{line("u0", "before")}, append(old, newLine)...))
	capBytes := int64(len(old[1]) + 1 + len(old[2]) + 1 + len(newLine) + 1)
	second := build(secondPath, capBytes)
	if err := svc.ImportChatOps(chatID, second.ChatOps[chatID]); err != nil {
		t.Fatalf("second ImportChatOps: %v", err)
	}

	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	texts := make(map[string]int)
	for _, item := range items {
		if item.Kind == ChatUser {
			texts[item.Text]++
		}
	}
	for _, want := range []string{"one", "two", "three", "four"} {
		if texts[want] != 1 {
			t.Fatalf("user text %q appears %d times, want once: %+v", want, texts[want], items)
		}
	}
	if texts[migrate.TruncatedNotice] != 0 {
		t.Fatalf("the truncation notice was counted as a user row: %+v", items)
	}
}

// TestLegacyMigrationResumesAfterWorkspaceListShift covers the workspace
// half of a retried build: a project inserted at the front shifts every op's
// sequence, and the retry must still import the new projects.
func TestLegacyMigrationResumesAfterWorkspaceListShift(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	project := func(id string) migrate.Project {
		return migrate.Project{ID: id, Name: id, Path: "/" + id, Created: 1762300000}
	}
	build := func(projects []migrate.Project) migrate.Result {
		t.Helper()
		res, err := migrate.Build(migrate.Input{
			WorkspaceID:    svc.WorkspaceID(),
			DeviceID:       svc.DeviceID(),
			LegacyDeviceID: "aaaaaaaaaaaaaaaa",
			NowMS:          1762300000000,
			Projects:       projects,
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return res
	}

	first := build([]migrate.Project{project("p1"), project("p2")})
	if err := svc.ImportWorkspaceOps(first.WorkspaceOps); err != nil {
		t.Fatalf("first ImportWorkspaceOps: %v", err)
	}
	second := build([]migrate.Project{project("p0"), project("p1"), project("p2"), project("p3")})
	if err := svc.ImportWorkspaceOps(second.WorkspaceOps); err != nil {
		t.Fatalf("second ImportWorkspaceOps: %v", err)
	}

	got := make(map[string]bool)
	for _, p := range svc.ProjectList() {
		got[p.ID] = true
	}
	for _, want := range []string{"p0", "p1", "p2", "p3"} {
		if !got[want] {
			t.Fatalf("project %q is missing after the shifted retry: %+v", want, svc.ProjectList())
		}
	}
	if len(got) != 4 {
		t.Fatalf("projects after the shifted retry = %+v", svc.ProjectList())
	}
}

// TestLocalDocsNeverWritesHCDocs proves that once the local service is open,
// every document write goes there. hc is read-only and used only by the
// migration.
func TestLocalDocsNeverWritesHCDocs(t *testing.T) {
	docsDir := t.TempDir()
	a, svc, legacy, posted := newMigrationHarness(t, docsDir)
	// A real hc client is present, as after a normal start, but the local
	// service must still win the document-store seam.
	a.hc = hc.New(hc.Options{Path: "/nonexistent/hc"})
	if got := a.docStore(); got != DocStore(svc) {
		t.Fatalf("docStore() = %T, want the local service", got)
	}

	a.projectsLoaded = true
	a.projectsVersion = localProjectsVersion(t, svc)
	a.projectsBaseline = nil
	a.saveProjectsList([]Project{{ID: "p1", Name: "one", Path: "/tmp/one"}}, nil)

	a.chatsLoaded = true
	a.chatsVersion = localChatsVersion(t, svc)
	a.chatsBaseline = nil
	a.chats = []*chatState{{meta: Chat{ID: "c1c1c1c1", Title: "one"}}}
	a.saveChats()
	drainPosts(t, posted)

	if legacy.setCount() != 0 {
		t.Fatalf("the app wrote %d hc documents after local docs opened", legacy.setCount())
	}
	if len(svc.ProjectList()) != 1 || len(svc.ChatList()) != 1 {
		t.Fatalf("local docs did not receive the writes: projects=%+v chats=%+v",
			svc.ProjectList(), svc.ChatList())
	}

	// The migration itself reads hc but never writes it.
	a.maybeMigrateLegacy()
	waitMigrationSettled(t, a, posted)
	if legacy.setCount() != 0 {
		t.Fatalf("the migration wrote %d hc documents", legacy.setCount())
	}
}
