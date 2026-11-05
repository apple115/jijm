package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/hc"
	"jijm/internal/transcript"
)

// fixtureCWD and fixtureDirName are the cwd and the directory Claude Code
// creates for it. The name is written out rather than computed so a change
// in the encoding rule cannot make a replay test pass by encoding its own
// fixture the same wrong way. The expected names below come from real
// ~/.claude/projects entries and from Claude Code 2.1.308 itself.
const (
	fixtureCWD     = "/Users/example/My Project.v1_中文"
	fixtureDirName = "-Users-example-My-Project-v1---"
	// Two astral characters are four UTF-16 code units, so Claude Code turns
	// them into four dashes, not two.
	emojiCWD     = "/Users/apple115/jijm-enc-probe/🚀🎉"
	emojiDirName = "-Users-apple115-jijm-enc-probe-----"
)

func TestEncodeProjectDir(t *testing.T) {
	longPath := "/Users/example/" + strings.Repeat("a", 190)
	longName := "-Users-example-" + strings.Repeat("a", 185) + "-fjzc4l"
	// The 200-character limit also counts UTF-16 code units, so the emoji
	// cost four units in the cut and in the hash. This name is the directory
	// Claude Code 2.1.308 actually created for the path.
	emojiLongPath := "/Users/apple115/jijm-enc-probe-long/" + strings.Repeat("a", 190) + "/🚀🎉"
	emojiLongName := "-Users-apple115-jijm-enc-probe-long-" + strings.Repeat("a", 164) + "-70fson"
	cases := map[string]string{
		// Real entries in ~/.claude/projects.
		"/Users/apple115/Develop/jijm":                                                 "-Users-apple115-Develop-jijm",
		"/Users/apple115/Learn/codecrafters-shell-rust/src":                            "-Users-apple115-Learn-codecrafters-shell-rust-src",
		"/Users/apple115/.lody/chats/02d6be10-486e-4a51-8230-88e65e46b1ef/quick-shell": "-Users-apple115--lody-chats-02d6be10-486e-4a51-8230-88e65e46b1ef-quick-shell",
		// A dot, an underscore, a space and non-ASCII text each become "-".
		fixtureCWD:   fixtureDirName,
		"/tmp/proj/": "-tmp-proj",
		"/":          "-",
		"":           "",
		".":          "",
		// Real emoji directories created by Claude Code 2.1.308.
		emojiCWD:      emojiDirName,
		emojiLongPath: emojiLongName,
		// Over 200 characters: first 200 of the sanitized path, then "-" and
		// the base36 path hash (verified against the CLI).
		longPath: longName,
	}
	for path, want := range cases {
		if got := encodeProjectDir(path); got != want {
			t.Errorf("encodeProjectDir(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestHistoryItemsMapTranscriptRows(t *testing.T) {
	items := []transcript.Item{
		{UUID: "u1", Role: "user", Text: "hello"},
		{UUID: "a1", Role: "assistant", Text: "one"},
		{UUID: "a1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"ls -la"}`},
		{UUID: "a1", Role: "assistant", ToolName: "Read", ToolInput: `{"file_path":"/tmp/x"}`},
		{UUID: "u2", Role: "user", ToolResult: "a\nb", ToolOK: true},
		{UUID: "u2", Role: "user", ToolResult: "boom", ToolOK: false},
		{UUID: "s1", Role: "system", Text: "ignored"},
	}

	got := historyItems(items)
	if len(got) != 4 {
		t.Fatalf("items %+v", got)
	}
	if got[0].Kind != ChatUser || got[0].Text != "hello" {
		t.Fatalf("user row %+v", got[0])
	}
	if got[1].Kind != ChatAssistant || got[1].Text != "one" {
		t.Fatalf("assistant row %+v", got[1])
	}
	if got[2].Kind != ChatTool || got[2].ToolName != "Bash" || got[2].ToolDetail != "ls -la" {
		t.Fatalf("first tool %+v", got[2])
	}
	if got[3].Kind != ChatTool || got[3].ToolName != "Read" ||
		!strings.Contains(got[3].ToolDetail, "file_path") {
		t.Fatalf("second tool %+v", got[3])
	}
	if !got[2].ToolDone || !got[2].ToolOK || got[2].ToolSummary != "a\nb" {
		t.Fatalf("first result %+v", got[2])
	}
	if !got[3].ToolDone || got[3].ToolOK || got[3].ToolSummary != "boom" {
		t.Fatalf("second result %+v", got[3])
	}

	// The ids carry the source UUID and do not change between runs.
	if !strings.HasPrefix(got[0].ID, historyUserPrefix) ||
		!strings.Contains(got[0].ID, "u1") ||
		!strings.HasPrefix(got[2].ID, historyToolPrefix) ||
		!strings.Contains(got[2].ID, "a1") {
		t.Fatalf("ids %q %q", got[0].ID, got[2].ID)
	}
	if got[2].ID == got[3].ID {
		t.Fatalf("two tool calls share id %q", got[2].ID)
	}
	again := historyItems(items)
	for i := range got {
		if got[i].ID != again[i].ID {
			t.Fatalf("id %d not stable: %q then %q", i, got[i].ID, again[i].ID)
		}
	}
}

// TestHistoryItemsPairsToolResultsByID replays two parallel Task calls whose
// results arrive out of order. FIFO pairing would give each row the other
// call's output, so the summaries must follow the tool_use ids.
func TestHistoryItemsPairsToolResultsByID(t *testing.T) {
	body := `{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Task","input":{"description":"first"}},{"type":"tool_use","id":"tu2","name":"Task","input":{"description":"second"}}]}}
{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu2","content":"second done"}]}}
{"type":"user","uuid":"r2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"first failed","is_error":true}]}}
`
	items, err := transcript.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := historyItems(items)
	if len(got) != 2 {
		t.Fatalf("items %+v", got)
	}
	if got[0].ToolName != "Task" || got[1].ToolName != "Task" {
		t.Fatalf("tool rows %+v", got)
	}
	if !got[0].ToolDone || got[0].ToolOK || got[0].ToolSummary != "first failed" {
		t.Fatalf("first call got %+v", got[0])
	}
	if !got[1].ToolDone || !got[1].ToolOK || got[1].ToolSummary != "second done" {
		t.Fatalf("second call got %+v", got[1])
	}
	if got[0].ToolDetail == got[1].ToolDetail {
		t.Fatalf("calls are indistinguishable: %q", got[0].ToolDetail)
	}
}

// historyFixture writes one session file for cwd under config and returns
// a chat bound to a project at that path. dirName is the directory Claude
// Code uses for cwd; tests pass it explicitly so the fixture cannot inherit
// a bug in encodeProjectDir.
func historyFixture(t *testing.T, config, cwd, dirName, sessionID, body string) (*App, *chatState) {
	t.Helper()
	dir := filepath.Join(config, "projects", dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, sessionID+".jsonl"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: cwd}}
	a.projectsLoaded = true
	a.chatsLoaded = true
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = sessionID
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	return a, c
}

func TestReplayLoadsHistoryOnlyWhenEmpty(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "sess-1", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	if req.projectDir != filepath.Join(config, "projects", fixtureDirName) {
		t.Fatalf("project dir %q", req.projectDir)
	}
	// A second selection must not read the file again.
	if again := a.beginChatHistory(c); again != nil {
		t.Fatal("history was started twice")
	}

	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a.applyChatHistory(req, items, nil)

	if len(c.items) != 2 || c.items[0].Kind != ChatUser || c.items[1].Kind != ChatAssistant {
		t.Fatalf("replayed items %+v", c.items)
	}
	if len(a.chat) != 2 || a.chat[0].Text != "hello" || a.chat[1].Text != "hi" {
		t.Fatalf("mirror %+v", a.chat)
	}

	// A chat that already shows rows is not a replay candidate.
	other := newChatState("chat 2", "p1")
	other.meta.SessionID = "sess-1"
	other.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "typed"}}
	a.chats = append(a.chats, other)
	if req := a.beginChatHistory(other); req != nil {
		t.Fatal("a chat with visible rows must not replay")
	}
}

// A project path containing an emoji must find the directory Claude Code
// named after the emoji's UTF-16 code units.
func TestReplayFromEmojiProjectPath(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := `{"type":"user","uuid":"u1","message":{"role":"user","content":"hi from emoji"}}`
	a, c := historyFixture(t, config, emojiCWD, emojiDirName, "sess-emoji", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	if req.projectDir != filepath.Join(config, "projects", emojiDirName) {
		t.Fatalf("project dir %q", req.projectDir)
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "hi from emoji" {
		t.Fatalf("items %+v", items)
	}
}

// The CLI encodes the physical cwd, so a project reached through a symlink
// must be resolved before its directory name is built.
func TestReplayResolvesSymlinkedProjectPath(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(realDir, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	linkCWD := filepath.Join(linkDir, "project")
	physical, err := filepath.EvalSymlinks(linkCWD)
	if err != nil {
		t.Fatal(err)
	}
	dirName := encodeProjectDir(physical)
	if filepath.Join(config, "projects", encodeProjectDir(linkCWD)) ==
		filepath.Join(config, "projects", dirName) {
		t.Fatal("the fixture cwd does not exercise symlink resolution")
	}

	body := `{"type":"user","uuid":"u1","message":{"role":"user","content":"via link"}}`
	a, c := historyFixture(t, config, linkCWD, dirName, "sess-link", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	want := filepath.Join(config, "projects", dirName)
	if req.projectDir != want {
		t.Fatalf("project dir %q, want the physical path's directory %q", req.projectDir, want)
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "via link" {
		t.Fatalf("items %+v", items)
	}
}

// A live worker puts a run card into the chat before the replay starts; the
// card is rebuilt from the run list, so it must neither block the replay nor
// be lost when the history replaces the rows.
func TestReplayKeepsALiveWorkerCard(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "sess-live", body)
	a.runs = []Run{{ID: "r1", ChatID: c.meta.ID}}
	a.syncChats()
	if len(c.items) != 1 || c.items[0].Kind != ChatRun || c.items[0].RunID != "r1" {
		t.Fatalf("run card before the replay: %+v", c.items)
	}

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("a live worker's run card must not block the replay")
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a.applyChatHistory(req, items, nil)

	if len(c.items) != 3 {
		t.Fatalf("items after the replay: %+v", c.items)
	}
	if c.items[0].Kind != ChatUser || c.items[0].Text != "hello" ||
		c.items[1].Kind != ChatAssistant || c.items[1].Text != "hi" {
		t.Fatalf("history rows: %+v", c.items[:2])
	}
	if c.items[2].Kind != ChatRun || c.items[2].RunID != "r1" {
		t.Fatalf("the run card was not restored: %+v", c.items[2])
	}
}

// A replay that was already reading when the person typed must still land.
// Its rows belong before the live message, and the still-default title is
// taken from the transcript's first person message.
func TestLateReplayKeepsHistoryBeforeATypedMessage(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"the true first message"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"first answer"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "sess-late", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	// The person types while the read is in flight.
	a.appendUserFor(c, "typed while loading", nil)
	if c.meta.Title != "chat 1" {
		t.Fatalf("fixture title %q", c.meta.Title)
	}

	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a.applyChatHistory(req, items, nil)

	if len(c.items) != 3 {
		t.Fatalf("items after a late replay: %+v", c.items)
	}
	if c.items[0].Kind != ChatUser || c.items[0].Text != "the true first message" ||
		c.items[1].Kind != ChatAssistant || c.items[1].Text != "first answer" {
		t.Fatalf("history rows are not first: %+v", c.items)
	}
	if c.items[2].Kind != ChatUser || c.items[2].Text != "typed while loading" {
		t.Fatalf("the live message was not kept last: %+v", c.items)
	}
	if c.meta.Title != "the true first message" {
		t.Fatalf("title %q, want the transcript's first message", c.meta.Title)
	}
	if !a.historyTried[c.meta.ID] {
		t.Fatal("a successful replay must stay marked as tried")
	}
	if len(a.chat) != 3 || a.chat[2].Text != "typed while loading" {
		t.Fatalf("mirror %+v", a.chat)
	}
}

// The transcript may already contain the message that was typed before the
// replay landed. It must be drawn once, at its transcript position, keeping
// the live row's id and state.
func TestLateReplayDropsATypedMessageTheTranscriptAlreadyHas(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"first"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"answer"}]}}`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":"typed while loading"}}`,
		`{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"text","text":"reply"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "sess-dup", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	liveID := a.appendUserFor(c, "typed while loading", nil)

	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a.applyChatHistory(req, items, nil)

	if len(c.items) != 4 {
		t.Fatalf("duplicate or missing rows: %+v", c.items)
	}
	seen := 0
	for i, it := range c.items {
		if it.Text == "typed while loading" {
			seen++
			if i != 2 || it.ID != liveID {
				t.Fatalf("the typed message is not the kept live row at 2: %+v", it)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("the typed message was drawn %d times: %+v", seen, c.items)
	}
	if c.items[3].Kind != ChatAssistant || c.items[3].Text != "reply" {
		t.Fatalf("the reply after the typed message was lost: %+v", c.items)
	}
	if c.meta.Title != "first" {
		t.Fatalf("title %q, want the transcript's first message", c.meta.Title)
	}
}

// A read that finishes after the chat moved to another session belongs to
// the old session and must not be installed, but it must not block the new
// session's replay either.
func TestLateReplayDiscardedWhenSessionChanged(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: fixtureCWD}}
	a.projectsLoaded = true
	a.chatsLoaded = true
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = "old-session"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("the first attempt did not start")
	}
	c.meta.SessionID = "new-session"
	a.applyChatHistory(req, []ChatItem{{ID: historyUserPrefix + "u1:0", Kind: ChatUser, Text: "old"}}, nil)

	if len(c.items) != 0 {
		t.Fatalf("the old session's replay was installed: %+v", c.items)
	}
	if a.historyTried[c.meta.ID] {
		t.Fatal("the discarded read must not block the new session's replay")
	}
	if next := a.beginChatHistory(c); next == nil || next.sessionID != "new-session" {
		t.Fatalf("the new session did not replay: %+v", next)
	}
}

// A chat whose project document had not arrived must replay once it does,
// even if the person typed while waiting. The retry must not be stopped by
// historyTried or by the live rows that now exist.
func TestPendingReplayRetriedWhenProjectsArrive(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"before the restart"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"old answer"}]}}`,
	}, "\n")
	dir := filepath.Join(config, "projects", fixtureDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess-pending.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.chatsLoaded = true
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = "sess-pending"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	// The project list has not arrived: the replay is skipped but remembered.
	a.replayChatHistory(c)
	if !c.historyPending {
		t.Fatal("the skipped replay was not remembered")
	}
	if a.historyTried[c.meta.ID] {
		t.Fatal("a skipped replay must not be marked as tried")
	}
	// The person types while waiting.
	a.appendUserFor(c, "typed while waiting", nil)

	// jijm.projects arrives.
	a.projectsLoaded = true
	a.applyProjects([]Project{{ID: "p1", Name: "app", Path: fixtureCWD}}, 1)
	if !a.historyTried[c.meta.ID] {
		t.Fatal("the arriving project did not retry the replay")
	}

	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the retried replay never finished")
	}

	if len(c.items) != 3 {
		t.Fatalf("items after the retry: %+v", c.items)
	}
	if c.items[0].Text != "before the restart" || c.items[1].Text != "old answer" ||
		c.items[2].Text != "typed while waiting" {
		t.Fatalf("history must precede the live row: %+v", c.items)
	}
	if c.historyPending {
		t.Fatal("a successful retry must clear the pending mark")
	}
	// A later project sync must not replay over the installed history.
	a.syncOrchestratorProject()
	if len(c.items) != 3 {
		t.Fatalf("a second sync changed the rows: %+v", c.items)
	}
}

// A sidecar that started before the project list arrived carries no project.
// When the list arrives it is restarted, which bumps the chat's generation.
// The replay must start after that bump, or its result would be discarded
// as belonging to the old sidecar.
func TestReplayStartsAfterTheProjectSidecarRestart(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("stub start")
	}

	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := `{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`
	dir := filepath.Join(config, "projects", fixtureDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess-race.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.runCtx = context.Background()
	a.chatsLoaded = true
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = "sess-race"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	// The sidecar is up but was started while the project was unknown.
	c.orch = &fakeOrch{}
	c.orchProjectID = ""

	// The project list has not arrived yet; the replay is remembered.
	a.replayChatHistory(c)
	if !c.historyPending {
		t.Fatal("the replay was not remembered")
	}

	a.projectsLoaded = true
	a.applyProjects([]Project{{ID: "p1", Name: "app", Path: fixtureCWD}}, 1)

	deadline := time.After(2 * time.Second)
	for !hasHistoryRows(c) {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatalf("the replay was lost across the sidecar restart: %+v", c.items)
		}
	}
	if c.items[0].Kind != ChatUser || c.items[0].Text != "hello" {
		t.Fatalf("history rows %+v", c.items)
	}
}

// The ordinary startup path is unchanged: an empty chat's replay replaces
// nothing, keeps the transcript order, and names the tab.
func TestReplayOnNormalStartupUnchanged(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "sess-normal", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	a.applyChatHistory(req, items, nil)

	if len(c.items) != 2 || c.items[0].Text != "hello" || c.items[1].Text != "hi" {
		t.Fatalf("rows %+v", c.items)
	}
	if c.meta.Title != "hello" {
		t.Fatalf("title %q", c.meta.Title)
	}
	if c.historyPending {
		t.Fatal("a successful replay must not stay pending")
	}
}

func TestReplayMissingTranscriptAddsOneNotice(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	a, c := historyFixture(t, config, fixtureCWD, fixtureDirName, "missing-session", "")

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("a session id needs one replay attempt")
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err == nil {
		t.Fatal("expected a missing transcript error")
	}
	if !errors.Is(err, errHistoryMissing) {
		t.Fatalf("a missing local transcript must be permanent: %v", err)
	}
	a.applyChatHistory(req, items, err)
	a.applyChatHistory(req, items, err)

	if len(c.items) != 1 || c.items[0].Kind != ChatNotice {
		t.Fatalf("items %+v", c.items)
	}
	if c.items[0].Text != "已恢复会话，历史未加载" {
		t.Fatalf("notice %q", c.items[0].Text)
	}
	if a.beginChatHistory(c) != nil {
		t.Fatal("a missing transcript must not retry on every selection")
	}
}

// A local transcript larger than the read window must be read from its end,
// not loaded whole. The newest rows are what a replay needs; the head is
// dropped and the line cut by the window is not parsed.
func TestReplayReadsOnlyTheTailOfALargeTranscript(t *testing.T) {
	const (
		session = "sess-big"
		lines   = 12000 // about 11 MB, above the 8 MiB window
	)
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "-Users-example-large-project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, session+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 64<<10)
	filler := strings.Repeat("x", 900)
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(w,
			`{"type":"user","uuid":"u%d","message":{"role":"user","content":"line %d %s"}}`+"\n",
			i, i, filler); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() <= remoteTailBytes {
		t.Fatalf("fixture is %d bytes, want more than the %d-byte window", info.Size(), remoteTailBytes)
	}

	start := time.Now()
	items, err := loadChatHistory(dir, session)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("replaying %d bytes took %v", info.Size(), elapsed)
	}
	if len(items) == 0 {
		t.Fatal("the tail produced no items")
	}
	last := items[len(items)-1]
	if last.Kind != ChatUser || !strings.Contains(last.Text, "line 11999 ") {
		t.Fatalf("the newest row is missing: %+v", last)
	}
	for _, it := range items {
		if strings.HasPrefix(it.Text, "line 0 ") {
			t.Fatalf("a row from the dropped head was parsed: %+v", it)
		}
	}

	// The window itself stays within the shared cap, and it starts on a
	// complete record because the cut line is dropped.
	f, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tail, err := readLocalTail(f, remoteTailBytes)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(tail)) > remoteTailBytes {
		t.Fatalf("tail is %d bytes, above the %d-byte cap", len(tail), remoteTailBytes)
	}
	first, _, ok := strings.Cut(string(tail), "\n")
	if !ok || !json.Valid([]byte(first)) {
		t.Fatalf("the first tail line is not a complete record: %.80q", first)
	}
}

func TestReplayAcceptsRemoteProjects(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "remote", Machine: "box", Path: "/srv/app"}}
	a.projectsLoaded = true
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = "sess-1"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("a remote project with a session must replay")
	}
	if req.machine != "box" || req.projectPath != "/srv/app" {
		t.Fatalf("remote request = %+v", req)
	}
	if req.projectDir != "" {
		t.Fatalf("remote request used the local config dir %q", req.projectDir)
	}
	if !a.historyTried[c.meta.ID] {
		t.Fatal("the remote attempt was not marked")
	}
	if again := a.beginChatHistory(c); again != nil {
		t.Fatal("remote history was started twice")
	}
}

// historyExecStub is one fake hc client for the remote replay tests. Its
// function sees every machine.exec spec, so the home lookup and the tail
// read can answer differently without a connection.
type historyExecStub struct {
	calls []hc.ExecSpec
	fn    func(hc.ExecSpec) (hc.ExecResult, error)
}

func (s *historyExecStub) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	s.calls = append(s.calls, spec)
	return s.fn(spec)
}

func exitResult(code int32, stdout, stderr string) hc.ExecResult {
	return hc.ExecResult{Stdout: stdout, Stderr: stderr, Code: &code}
}

func TestRemoteReplayReadsTail(t *testing.T) {
	const (
		machine = "box"
		project = "/srv/app"
		session = "sess-1"
		config  = "/opt/claude" // CLAUDE_CONFIG_DIR on the remote
	)
	tail := `"role":"user","content":"cut mid-line"}}` + "\n" + // partial first line
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}` + "\n"

	stub := &historyExecStub{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line != "" {
			if spec.Line != remoteConfigLine || spec.On != machine {
				t.Errorf("home call = %+v", spec)
			}
			return exitResult(0, config, ""), nil
		}
		return exitResult(0, tail, ""), nil
	}}

	items, err := loadRemoteChatHistory(context.Background(), stub, machine, project, session)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(items) != 2 || items[0].Text != "hello" || items[1].Text != "hi" {
		t.Fatalf("items = %+v", items)
	}
	if len(stub.calls) != 2 {
		t.Fatalf("calls = %d, want home then tail", len(stub.calls))
	}

	home, read := stub.calls[0], stub.calls[1]
	if home.On != machine || home.Line != remoteConfigLine || home.Timeout != remoteHomeTimeout {
		t.Errorf("home call = %+v", home)
	}
	wantPath := filepath.Join(config, "projects", "-srv-app", session+".jsonl")
	wantArgv := []string{"tail", "-c", strconv.Itoa(remoteTailBytes), wantPath}
	if read.On != machine || !slices.Equal(read.Argv, wantArgv) ||
		read.Timeout != remoteReadTimeout || read.Line != "" {
		t.Errorf("tail call = %+v, want argv %q", read, wantArgv)
	}
}

func TestRemoteReplayHomeFailure(t *testing.T) {
	cases := []struct {
		name string
		res  hc.ExecResult
		err  error
	}{
		{name: "transport", err: errors.New("dial")},
		{name: "timeout", res: hc.ExecResult{TimedOut: true}},
		{name: "nonzero exit", res: exitResult(1, "", "no home")},
		{name: "relative path", res: exitResult(0, "home/user", "")},
		{name: "empty", res: exitResult(0, "", "")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &historyExecStub{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
				return tc.res, tc.err
			}}
			_, err := loadRemoteChatHistory(context.Background(), stub, "box", "/srv/app", "sess-1")
			if err == nil {
				t.Fatal("expected a home lookup failure")
			}
			if errors.Is(err, errHistoryMissing) {
				t.Fatalf("a home failure is retryable, not permanent: %v", err)
			}
			if len(stub.calls) != 1 {
				t.Fatalf("calls = %d, want only the home lookup", len(stub.calls))
			}
		})
	}
}

func TestRemoteReplayMissingFile(t *testing.T) {
	stub := &historyExecStub{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line != "" {
			return exitResult(0, "/home/box", ""), nil
		}
		return exitResult(1, "", "tail: No such file or directory"), nil
	}}

	_, err := loadRemoteChatHistory(context.Background(), stub, "box", "/srv/app", "missing")
	if err == nil || !strings.Contains(err.Error(), "No such file") {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(err, errHistoryMissing) {
		t.Fatalf("a missing transcript must be permanent: %v", err)
	}
	if len(stub.calls) != 2 {
		t.Fatalf("calls = %d, want home then tail", len(stub.calls))
	}
}

func TestRemoteReplayMissingTail(t *testing.T) {
	cases := []struct {
		name string
		res  hc.ExecResult
		err  error
	}{
		{name: "exit 127", res: exitResult(127, "", "tail: command not found")},
		{name: "spawn failure", err: &hc.RPCError{
			Code:    -32000,
			Message: "cannot start tail: No such file or directory (os error 2)",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &historyExecStub{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
				if spec.Line != "" {
					return exitResult(0, "/home/box", ""), nil
				}
				return tc.res, tc.err
			}}

			_, err := loadRemoteChatHistory(context.Background(), stub, "box", "/srv/app", "sess-1")
			if !errors.Is(err, errHistoryMissing) {
				t.Fatalf("a missing tail must be permanent: %v", err)
			}
		})
	}
}

func TestRemoteReplayTruncatedOutput(t *testing.T) {
	res := exitResult(0, "partial tail", "")
	res.Truncated = true
	stub := &historyExecStub{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line != "" {
			return exitResult(0, "/home/box", ""), nil
		}
		return res, nil
	}}

	_, err := loadRemoteChatHistory(context.Background(), stub, "box", "/srv/app", "sess-1")
	if err == nil {
		t.Fatal("truncated output must be an error")
	}
	if !strings.Contains(err.Error(), "truncated") || !strings.Contains(err.Error(), "newest") {
		t.Fatalf("err = %v, want it to name truncation and the newest history", err)
	}
	if errors.Is(err, errHistoryMissing) {
		t.Fatal("a truncated read is retryable, not permanent")
	}
}

// blockingHistoryExec simulates an hc call that ignores its own timeout and
// waits for the client context, as a half-open connection can.
type blockingHistoryExec struct {
	started chan struct{}
}

func (b *blockingHistoryExec) Exec(ctx context.Context, _ hc.ExecSpec) (hc.ExecResult, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return hc.ExecResult{}, ctx.Err()
}

func TestRemoteReplayDeadlineReleasesSlot(t *testing.T) {
	req := &historyItem{machine: "box", projectPath: "/srv/app", sessionID: "sess-1"}
	blocking := &blockingHistoryExec{started: make(chan struct{}, 1)}

	start := time.Now()
	_, err := loadRemoteWithSlot(context.Background(), 40*time.Millisecond, blocking, req)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("load took %v, want the 40ms budget", elapsed)
	}

	// If the timed-out load leaked the slot, this attempt would wait for its
	// own budget and fail instead of succeeding.
	stub := &historyExecStub{fn: func(spec hc.ExecSpec) (hc.ExecResult, error) {
		if spec.Line != "" {
			return exitResult(0, "/home/box", ""), nil
		}
		return exitResult(0, `{"type":"user","uuid":"u1","message":{"role":"user","content":"ok"}}`+"\n", ""), nil
	}}
	items, err := loadRemoteWithSlot(context.Background(), time.Second, stub, req)
	if err != nil {
		t.Fatalf("the slot was not released: %v", err)
	}
	if len(items) != 1 || items[0].Text != "ok" {
		t.Fatalf("items after the timed-out load = %+v", items)
	}
}

func TestTransientHistoryErrorAllowsRetry(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "remote", Machine: "box", Path: "/srv/app"}}
	a.projectsLoaded = true
	c := newChatState("chat 1", "p1")
	c.meta.SessionID = "sess-1"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("the first attempt did not start")
	}
	a.applyChatHistory(req, nil, errors.New("box: connection reset"))
	if a.historyTried[c.meta.ID] {
		t.Fatal("a transient failure must clear historyTried")
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatNotice || c.items[0].Text != historyNotice {
		t.Fatalf("items after a transient failure = %+v", c.items)
	}

	req = a.beginChatHistory(c)
	if req == nil {
		t.Fatal("the notice-only chat must be retryable")
	}
	a.applyChatHistory(req, nil, errors.New("box: still down"))
	if len(c.items) != 1 {
		t.Fatalf("retries stacked notices: %+v", c.items)
	}
	if a.historyTried[c.meta.ID] {
		t.Fatal("the second transient failure must clear historyTried too")
	}

	req = a.beginChatHistory(c)
	if req == nil {
		t.Fatal("the third attempt did not start")
	}
	items := []ChatItem{{ID: historyUserPrefix + "u1:0", Kind: ChatUser, Text: "hello"}}
	a.applyChatHistory(req, items, nil)
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "hello" {
		t.Fatalf("a successful retry must replace the notice: %+v", c.items)
	}
	if !a.historyTried[c.meta.ID] {
		t.Fatal("a successful replay must stay marked as tried")
	}
}

func TestRemoteReplayWithoutHC(t *testing.T) {
	if _, err := loadRemoteChatHistory(context.Background(), nil, "box", "/srv/app", "sess-1"); err == nil {
		t.Fatal("a nil client must fail instead of panicking")
	}
}

func TestWithRemoteSlotSerializes(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_, _ = withRemoteSlot(context.Background(), func() ([]ChatItem, error) {
			close(entered)
			<-release
			return nil, nil
		})
	}()
	<-entered

	second := make(chan struct{})
	go func() {
		_, _ = withRemoteSlot(context.Background(), func() ([]ChatItem, error) {
			close(second)
			return nil, nil
		})
	}()
	select {
	case <-second:
		t.Fatal("two remote loads entered at once")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting remote load never entered")
	}
}
