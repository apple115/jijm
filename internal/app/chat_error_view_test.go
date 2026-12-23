package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestParseErrorNotice(t *testing.T) {
	const quota429 = "Pi 错误：error_during_execution\n" +
		`429: {"code":"insufficient_quota","message":"OpenCode Go: Free usage limit reached. This workspace has OpenCode Go: switch to an OpenCode Go model to keep going (in OpenCode, /connect -> OpenCode Go, then /models). Details: https://opencode.ai/console/wrk_01KZWGR867Z49CQ87PG7PZPMG7/go (HTTP 429, FreeLimitGoActiveError)","type":"FreeLimitGoActiveError"}`

	cases := []struct {
		name        string
		raw         string
		wantTitle   string
		wantSummary string
		wantDetail  bool
	}{
		{
			name:      "short interrupted",
			raw:       "Pi 错误：interrupted",
			wantTitle: "Pi Interrupted",
		},
		{
			name:        "connection lost EOF",
			raw:         "Pi 错误：error_during_execution\nOpenCode Go: connection lost mid-reply (unexpected EOF)",
			wantTitle:   "Pi Connection lost",
			wantSummary: "OpenCode Go: connection lost mid-reply (unexpected EOF)",
			wantDetail:  false,
		},
		{
			name:        "429 JSON quota extracts clean message and folds raw JSON",
			raw:         quota429,
			wantTitle:   "Pi Rate limited (429)",
			wantSummary: "OpenCode Go: Free usage limit reached. This workspace has OpenCode Go: switch to an OpenCode Go model to keep going (in OpenCode, /connect -> OpenCode Go, then /models). Details: https://opencode.ai/console/wrk_01KZWGR867Z49CQ87PG7PZPMG7/go (HTTP 429, FreeLimitGoActiveError)",
			wantDetail:  true,
		},
		{
			name:        "generic engine execution error",
			raw:         "Claude 错误：error_during_execution\nNo conversation found with session ID missing-session",
			wantTitle:   "Claude Execution failed",
			wantSummary: "No conversation found with session ID missing-session",
			wantDetail:  false,
		},
		{
			name:      "plain single-line error stays intact",
			raw:       "host 未连接，无法重试",
			wantTitle: "host 未连接，无法重试",
		},
		{
			name:        "api 429 without engine header",
			raw:         "magpie API error (429): usage limit reached",
			wantTitle:   "Rate limited (429)",
			wantSummary: "magpie API error (429): usage limit reached",
			wantDetail:  false,
		},
		{
			name:        "nested json error payload",
			raw:         `{"error":{"message":"invalid api key provided"}}`,
			wantTitle:   "Authentication failed",
			wantSummary: "invalid api key provided",
			wantDetail:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseErrorNotice(tc.raw)
			if got.title != tc.wantTitle {
				t.Errorf("title = %q, want %q", got.title, tc.wantTitle)
			}
			if got.summary != tc.wantSummary {
				t.Errorf("summary = %q, want %q", got.summary, tc.wantSummary)
			}
			if (got.detail != "") != tc.wantDetail {
				t.Errorf("hasDetail = %v (%q), want %v", got.detail != "", got.detail, tc.wantDetail)
			}
		})
	}
}

func TestErrorNoticeFoldsVerboseDetailAndCopiesRaw(t *testing.T) {
	const raw429 = "Pi 错误：error_during_execution\n" +
		`429: {"code":"insufficient_quota","message":"OpenCode Go: Free usage limit reached.","type":"FreeLimitGoActiveError"}`

	tt := renderNotice(t, ChatItem{ID: "err-429", Kind: ChatNotice, Text: raw429, IsErr: true})
	tt.Frame()

	if !tt.HasText("Pi Rate limited (429)") {
		t.Fatalf("missing parsed title: %q", tt.Texts())
	}
	if !tt.HasText("OpenCode Go: Free usage limit reached.") {
		t.Fatalf("missing extracted summary: %q", tt.Texts())
	}
	if tt.HasText(`"insufficient_quota"`) {
		t.Fatalf("raw JSON should be folded initially: %q", tt.Texts())
	}

	if err := tt.Click("error detail err-429"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(`"insufficient_quota"`) || !tt.HasText("Collapse") {
		t.Fatalf("expanding did not reveal raw detail: %q", tt.Texts())
	}

	if err := tt.Click("copy error err-429"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != raw429 {
		t.Fatalf("clipboard = %q, want %q", got, raw429)
	}

	if err := tt.Click("error detail err-429"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(`"insufficient_quota"`) {
		t.Fatalf("collapsing did not hide raw detail: %q", tt.Texts())
	}
}

func TestErrorNoticeShortInterruptedHasNoDetailToggle(t *testing.T) {
	tt := renderNotice(t, ChatItem{ID: "err-int", Kind: ChatNotice, Text: "Pi 错误：interrupted", IsErr: true})
	tt.Frame()
	if !tt.HasText("Pi Interrupted") {
		t.Fatalf("missing interrupted headline: %q", tt.Texts())
	}
	if _, ok := tt.Find("error detail err-int"); ok {
		t.Fatalf("short interrupted error should not show detail disclosure")
	}
}

func errorNoticeThreadFixture(t *testing.T, dark bool) (*App, *ui.Tester) {
	t.Helper()
	now := time.Now().Add(-15 * time.Minute)
	a := New("")
	if dark {
		a.cfg.Theme = "dark"
	} else {
		a.cfg.Theme = "light"
	}
	c := a.active()
	const raw429 = "Pi 错误：error_during_execution\n" +
		`429: {"code":"insufficient_quota","message":"OpenCode Go: Free usage limit reached. This workspace has OpenCode Go: switch to an OpenCode Go model to keep going (in OpenCode, /connect -> OpenCode Go, then /models). Details: https://opencode.ai/console/wrk_01KZWGR867Z49CQ87PG7PZPMG7/go (HTTP 429, FreeLimitGoActiveError)","type":"FreeLimitGoActiveError"}`

	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "继续啊", Time: now},
		{ID: "t1", Kind: ChatTool, ToolName: "Write", ToolDetail: "/Users/apple115/Develop/limn-view/src/editor-bundle.ts", ToolDone: true, ToolOK: true, Time: now.Add(time.Second)},
		{ID: "t2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "cd /Users/apple115/Develop/limn-view && bun test tests/server.test.ts", Time: now.Add(2 * time.Second)},
		{ID: "e1", Kind: ChatNotice, Text: "Pi 错误：error_during_execution\nOpenCode Go: connection lost mid-reply (unexpected EOF)", IsErr: true, Time: now.Add(3 * time.Second)},
		{ID: "u2", Kind: ChatUser, Text: "继续啊 怎么又结束了", Time: now.Add(4 * time.Minute)},
		{ID: "a0", Kind: ChatAssistant, Text: "前端页面和浏览器验收还没做完，我现在直接补齐并跑通。", Time: now.Add(5 * time.Minute)},
		{ID: "u2b", Kind: ChatUser, Text: "好，直接跑", Time: now.Add(5*time.Minute + 30*time.Second)},
		{ID: "t3", Kind: ChatTool, ToolName: "Bash", ToolDetail: "cd /Users/apple115/Develop/limn-view && find . -maxdepth 2 -type f", Time: now.Add(5*time.Minute + 31*time.Second)},
		{ID: "e2", Kind: ChatNotice, Text: raw429, IsErr: true, Time: now.Add(5*time.Minute + 32*time.Second)},
		{ID: "u3", Kind: ChatUser, Text: "继续吧", Time: now.Add(10 * time.Minute)},
		{ID: "t4", Kind: ChatTool, ToolName: "Bash", ToolDetail: "bun test", Time: now.Add(10*time.Minute + time.Second)},
		{ID: "e3", Kind: ChatNotice, Text: "Pi 错误：interrupted", IsErr: true, Time: now.Add(10*time.Minute + 2*time.Second)},
		{ID: "u4", Kind: ChatUser, Text: "继续吧", Time: time.Now()},
	}
	c.touchItems()
	a.mirrorActive(c)

	tt := ui.NewTester(a.View, float32(1080), float32(820))
	tt.SetDark(dark)
	tt.SetScale(shotScale)
	tt.Frame()
	return a, tt
}

func TestErrorNoticeAlignsWithReadingColumn(t *testing.T) {
	_, tt := errorNoticeThreadFixture(t, false)
	errBox, ok := tt.Find("error notice e3")
	if !ok {
		t.Fatalf("missing short error notice: %q", tt.Texts())
	}
	assist, ok := tt.Find("前端页面和浏览器验收还没做完，我现在直接补齐并跑通。")
	if !ok {
		t.Fatalf("missing assistant message: %q", tt.Texts())
	}
	// Error guide block starts flush with the transcript's left reading edge,
	// not floating in the middle of the pane.
	if diff := errBox.X - assist.X; diff < -2 || diff > 2 {
		t.Fatalf("error notice X = %.1f, assistant X = %.1f (want left-aligned within 2 DIP)", errBox.X, assist.X)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Pi Rate limited (429)") {
		t.Fatalf("expected structured 429 title in thread: %q", tt.Texts())
	}
}

func TestChatErrorShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write chat error screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), "build", "chat-error-shots")

	_, light := errorNoticeThreadFixture(t, false)
	saveShot(t, filepath.Join(dir, "light-collapsed.png"), light)

	if err := light.Click("error detail e2"); err != nil {
		t.Fatal(err)
	}
	light.Frame()
	saveShot(t, filepath.Join(dir, "light-expanded.png"), light)

	_, dark := errorNoticeThreadFixture(t, true)
	saveShot(t, filepath.Join(dir, "dark-collapsed.png"), dark)
}
