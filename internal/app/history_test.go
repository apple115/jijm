package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/transcript"
)

func TestEncodeProjectDir(t *testing.T) {
	cases := map[string]string{
		"/Users/apple115/Develop/jijm": "-Users-apple115-Develop-jijm",
		"/tmp/proj/":                   "-tmp-proj",
		"/":                            "-",
		"":                             "",
		".":                            "",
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

// historyFixture writes one session file for cwd under config and returns
// a chat bound to a project at that path.
func historyFixture(t *testing.T, config, cwd, sessionID, body string) (*App, *chatState) {
	t.Helper()
	dir := filepath.Join(config, "projects", encodeProjectDir(cwd))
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
	cwd := t.TempDir()
	body := strings.Join([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	}, "\n")
	a, c := historyFixture(t, config, cwd, "sess-1", body)

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	if req.projectDir != filepath.Join(config, "projects", encodeProjectDir(cwd)) {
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

func TestReplaySkipsWhenATurnStartedMeanwhile(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	a, c := historyFixture(t, config, t.TempDir(), "sess-1", "")

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("an empty chat with a session must replay")
	}
	a.appendUserFor(c, "typed while loading")

	a.applyChatHistory(req, []ChatItem{{ID: "hist:as:1", Kind: ChatAssistant, Text: "old"}}, nil)

	if len(c.items) != 1 || c.items[0].Text != "typed while loading" {
		t.Fatalf("late history overwrote the chat: %+v", c.items)
	}
}

func TestReplayMissingTranscriptAddsOneNotice(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	a, c := historyFixture(t, config, t.TempDir(), "missing-session", "")

	req := a.beginChatHistory(c)
	if req == nil {
		t.Fatal("a session id needs one replay attempt")
	}
	items, err := loadChatHistory(req.projectDir, req.sessionID)
	if err == nil {
		t.Fatal("expected a missing transcript error")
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

func TestReplaySkipsRemoteProjects(t *testing.T) {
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

	if req := a.beginChatHistory(c); req != nil {
		t.Fatalf("remote replay started: %+v", req)
	}
	if a.historyTried[c.meta.ID] {
		t.Fatal("a remote skip must not mark the chat as attempted")
	}
}
