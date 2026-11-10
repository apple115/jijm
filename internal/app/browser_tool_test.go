package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"jijm/internal/claude"
)

type browserToolResultCall struct {
	requestID int
	ok        bool
	payload   json.RawMessage
	errText   string
}

// browserSession is a sidecar that records the browser bridge's answers.
type browserSession struct {
	fakeOrch
	results chan browserToolResultCall
}

func (s *browserSession) BrowserResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	s.results <- browserToolResultCall{requestID, ok, payload, errText}
	return nil
}

// newBrowserToolApp builds an App whose active tab holds pane, running
// posted UI work inline so the tool can be called without a window.
func newBrowserToolApp(t *testing.T, pane browserPane) *App {
	t.Helper()
	a := New("")
	a.browser.post = func(fn func()) { fn() }
	if pane != nil {
		a.setBrowserPane(pane)
	}
	t.Cleanup(a.stopBrowser)
	return a
}

func TestBrowserToolHookDefaultsToNil(t *testing.T) {
	if BrowserToolHook != nil {
		t.Fatalf("default BrowserToolHook is set, want nil so the built-in tool runs")
	}
}

func TestBrowserRequestAnswersWithTheHookError(t *testing.T) {
	oldHook := BrowserToolHook
	BrowserToolHook = func(context.Context, string, map[string]any) (map[string]any, error) {
		return nil, errors.New("hook failed")
	}
	t.Cleanup(func() { BrowserToolHook = oldHook })

	a := newBrowserToolApp(t, nil)
	session := &browserSession{results: make(chan browserToolResultCall, 1)}
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	c.orch = session

	a.onClaudeFor(c, claude.Message{
		Type:      "browser_request",
		RequestID: 9,
		Op:        "read",
		Args:      json.RawMessage(`{}`),
	})

	select {
	case call := <-session.results:
		if call.requestID != 9 || call.ok || call.payload != nil {
			t.Fatalf("answer %+v", call)
		}
		if !strings.Contains(call.errText, "hook failed") {
			t.Fatalf("answer error %q", call.errText)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("browser_request was never answered")
	}
}

func TestBrowserRequestWithBadArgumentsAnswersAnError(t *testing.T) {
	a := newBrowserToolApp(t, nil)
	session := &browserSession{results: make(chan browserToolResultCall, 1)}
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	c.orch = session

	a.onClaudeFor(c, claude.Message{
		Type:      "browser_request",
		RequestID: 10,
		Op:        "click",
		Args:      json.RawMessage(`{"selector":`),
	})

	select {
	case call := <-session.results:
		if call.requestID != 10 || call.ok || call.payload != nil || call.errText == "" {
			t.Fatalf("answer %+v", call)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bad browser_request arguments were never answered")
	}
}

func TestBrowserRequestAnswersThroughTheBuiltInTool(t *testing.T) {
	pane := &fakeBrowserPane{url: "https://correlate.test/"}
	pane.evalFn = func(string) (any, error) {
		return map[string]any{"title": "Correlated", "text": "body"}, nil
	}
	a := newBrowserToolApp(t, nil)
	session := &browserSession{results: make(chan browserToolResultCall, 1)}
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.setBrowserPane(pane)
	c.orch = session

	a.onClaudeFor(c, claude.Message{
		Type:      "browser_request",
		RequestID: 21,
		Op:        "read",
		Args:      json.RawMessage(`{}`),
	})

	select {
	case call := <-session.results:
		if call.requestID != 21 || !call.ok || call.errText != "" {
			t.Fatalf("answer %+v", call)
		}
		var payload map[string]any
		if err := json.Unmarshal(call.payload, &payload); err != nil {
			t.Fatalf("payload %s: %v", call.payload, err)
		}
		if payload["url"] != "https://correlate.test/" || payload["title"] != "Correlated" || payload["text"] != "body" {
			t.Fatalf("payload %+v", payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("browser_request was never answered")
	}
}

func TestBrowserToolWithoutAPage(t *testing.T) {
	a := newBrowserToolApp(t, nil)
	_, err := a.browserTool(context.Background(), "read", nil)
	if !errors.Is(err, errBrowserNoPage) {
		t.Fatalf("read without a page err = %v", err)
	}
}

func TestBrowserToolUnknownOp(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{})
	_, err := a.browserTool(context.Background(), "explode", nil)
	if err == nil || !strings.Contains(err.Error(), "explode") {
		t.Fatalf("unknown op err = %v", err)
	}
}

func TestBrowserReadTrimsAndTruncates(t *testing.T) {
	long := strings.Repeat("x", 21000)
	pane := &fakeBrowserPane{url: "https://read.test/page"}
	pane.evalFn = func(code string) (any, error) {
		if !strings.Contains(code, "document.title") || !strings.Contains(code, "innerText") {
			t.Fatalf("read script %s", code)
		}
		return map[string]any{"title": "Read me", "text": "  " + long + "  "}, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://read.test/page" || payload["title"] != "Read me" {
		t.Fatalf("payload %+v", payload)
	}
	text, _ := payload["text"].(string)
	if !strings.HasSuffix(text, "\n[truncated]") {
		t.Fatalf("text does not end with the truncation marker: %q", text[len(text)-20:])
	}
	body := strings.TrimSuffix(text, "\n[truncated]")
	if got := utf8.RuneCountInString(body); got != browserToolMaxText {
		t.Fatalf("kept %d chars, want %d", got, browserToolMaxText)
	}
	if !strings.HasPrefix(body, strings.Repeat("x", browserToolMaxText)) {
		t.Fatal("kept text is not the page text")
	}
}

func TestBrowserReadScopesToSelector(t *testing.T) {
	pane := &fakeBrowserPane{url: "https://read.test/"}
	var script string
	pane.evalFn = func(code string) (any, error) {
		script = code
		return map[string]any{"missing": true}, nil
	}
	a := newBrowserToolApp(t, pane)

	_, err := a.browserTool(context.Background(), "read", map[string]any{"selector": "#missing"})
	if err == nil || !strings.Contains(err.Error(), "#missing") {
		t.Fatalf("missing selector err = %v", err)
	}
	if !strings.Contains(script, `querySelector("#missing")`) {
		t.Fatalf("read script does not use the selector: %s", script)
	}
}

func TestBrowserScreenshotReturnsPNG(t *testing.T) {
	raw := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}
	pane := &fakeBrowserPane{capture: raw}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "screenshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["media_type"] != "image/png" {
		t.Fatalf("media type %v", payload["media_type"])
	}
	if payload["data"] != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("data %v", payload["data"])
	}
	if pane.captureCount() != 1 {
		t.Fatalf("captured %d times", pane.captureCount())
	}
}

func TestBrowserClickByText(t *testing.T) {
	pane := &fakeBrowserPane{}
	var script string
	pane.evalFn = func(code string) (any, error) {
		script = code
		return map[string]any{"clicked": "Send now"}, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "click", map[string]any{"text": "send"})
	if err != nil {
		t.Fatal(err)
	}
	if payload["clicked"] != "Send now" {
		t.Fatalf("clicked %v", payload["clicked"])
	}
	for _, want := range []string{
		"querySelectorAll", `"a, button, [role=button], input[type=submit], summary, label"`,
		"toLowerCase", "scrollIntoView", "setTimeout", "click()", `"send"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("click script lacks %q:\n%s", want, script)
		}
	}
}

func TestBrowserClickArguments(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{})
	for _, args := range []map[string]any{
		{},
		{"selector": "#go", "text": "Go"},
	} {
		if _, err := a.browserTool(context.Background(), "click", args); err == nil {
			t.Fatalf("click %v should need exactly one target", args)
		}
	}
}

func TestBrowserClickMissingTarget(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.evalFn = func(string) (any, error) { return map[string]any{"missing": true}, nil }
	a := newBrowserToolApp(t, pane)

	if _, err := a.browserTool(context.Background(), "click", map[string]any{"selector": ".none"}); err == nil ||
		!strings.Contains(err.Error(), ".none") {
		t.Fatalf("missing selector err = %v", err)
	}
	if _, err := a.browserTool(context.Background(), "click", map[string]any{"text": "Nope"}); err == nil ||
		!strings.Contains(err.Error(), "Nope") {
		t.Fatalf("missing text err = %v", err)
	}
}

func TestBrowserTypeSetsValueAndSubmits(t *testing.T) {
	pane := &fakeBrowserPane{}
	var script string
	pane.evalFn = func(code string) (any, error) {
		script = code
		return map[string]any{}, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "type", map[string]any{
		"selector": "input[name=q]",
		"text":     "héllo",
		"submit":   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if payload["typed"] != utf8.RuneCountInString("héllo") {
		t.Fatalf("typed %v", payload["typed"])
	}
	for _, want := range []string{
		`querySelector("input[name=q]")`, "HTMLInputElement.prototype",
		"HTMLTextAreaElement.prototype", "setter.call(el, text)", `new Event("input"`,
		`new Event("change"`, "requestSubmit", "keydown", `"héllo"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("type script lacks %q:\n%s", want, script)
		}
	}
}

func TestBrowserTypeRequiresASelector(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{})
	if _, err := a.browserTool(context.Background(), "type", map[string]any{"text": "x"}); err == nil {
		t.Fatal("type without a selector should fail")
	}
}

func TestBrowserKeysDispatch(t *testing.T) {
	pane := &fakeBrowserPane{}
	var script string
	pane.evalFn = func(code string) (any, error) {
		script = code
		return map[string]any{}, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "keys", map[string]any{"keys": "ctrl+shift+Enter"})
	if err != nil {
		t.Fatal(err)
	}
	if payload["pressed"] != "ctrl+shift+Enter" {
		t.Fatalf("pressed %v", payload["pressed"])
	}
	for _, want := range []string{
		`key: "Enter"`, `code: "Enter"`, "keyCode: 13", "ctrlKey: true",
		"shiftKey: true", "altKey: false", "metaKey: false", "keydown", "keypress", "keyup",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("keys script lacks %q:\n%s", want, script)
		}
	}

	if _, err := a.browserTool(context.Background(), "keys", map[string]any{"keys": "a"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, `key: "a"`) || !strings.Contains(script, `code: "KeyA"`) {
		t.Fatalf("single-key script:\n%s", script)
	}
}

func TestBrowserKeysRejectUnknownCombinations(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{})
	for _, keys := range []string{"hyper+x", "ctrl+nope"} {
		if _, err := a.browserTool(context.Background(), "keys", map[string]any{"keys": keys}); err == nil {
			t.Fatalf("keys %q should fail", keys)
		}
	}
}

func TestBrowserScroll(t *testing.T) {
	pane := &fakeBrowserPane{}
	var scripts []string
	pane.evalFn = func(code string) (any, error) {
		scripts = append(scripts, code)
		return map[string]any{"y": 640.0}, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "scroll", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["scroll_y"] != 640 {
		t.Fatalf("scroll_y %v (%T)", payload["scroll_y"], payload["scroll_y"])
	}
	if !strings.Contains(scripts[0], "scrollBy(0, 600)") {
		t.Fatalf("default scroll script:\n%s", scripts[0])
	}

	if _, err := a.browserTool(context.Background(), "scroll", map[string]any{"dy": -120.0}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scripts[1], "scrollBy(0, -120)") {
		t.Fatalf("dy scroll script:\n%s", scripts[1])
	}

	if _, err := a.browserTool(context.Background(), "scroll", map[string]any{"selector": "#bottom"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scripts[2], `querySelector("#bottom")`) || !strings.Contains(scripts[2], "scrollIntoView") {
		t.Fatalf("selector scroll script:\n%s", scripts[2])
	}
}

func TestBrowserScrollMissingSelector(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.evalFn = func(string) (any, error) { return map[string]any{"missing": true}, nil }
	a := newBrowserToolApp(t, pane)
	if _, err := a.browserTool(context.Background(), "scroll", map[string]any{"selector": "#gone"}); err == nil ||
		!strings.Contains(err.Error(), "#gone") {
		t.Fatalf("missing selector err = %v", err)
	}
}

func TestBrowserWaitForSelector(t *testing.T) {
	pane := &fakeBrowserPane{}
	calls := 0
	pane.evalFn = func(code string) (any, error) {
		if !strings.Contains(code, `querySelector("#ready")`) {
			t.Fatalf("wait script %s", code)
		}
		calls++
		return calls >= 2, nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "wait", map[string]any{"selector": "#ready"})
	if err != nil {
		t.Fatal(err)
	}
	if payload["ok"] != true {
		t.Fatalf("payload %+v", payload)
	}
	if calls < 2 {
		t.Fatalf("polled %d times, want at least 2", calls)
	}
}

func TestBrowserWaitSelectorTimeout(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.evalFn = func(string) (any, error) { return false, nil }
	a := newBrowserToolApp(t, pane)

	start := time.Now()
	_, err := a.browserTool(context.Background(), "wait", map[string]any{"selector": "#never", "timeout_ms": 150.0})
	if err == nil || !strings.Contains(err.Error(), "#never") || !strings.Contains(err.Error(), "150") {
		t.Fatalf("wait timeout err = %v", err)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("wait returned after %s, before the timeout", elapsed)
	}
}

func TestBrowserWaitDelay(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{})
	start := time.Now()
	payload, err := a.browserTool(context.Background(), "wait", map[string]any{"ms": 20.0})
	if err != nil {
		t.Fatal(err)
	}
	if payload["ok"] != true {
		t.Fatalf("payload %+v", payload)
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("wait returned after %s, before the delay", elapsed)
	}
}

func TestBrowserWaitForIdle(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.setLoading(true)
	go func() {
		time.Sleep(20 * time.Millisecond)
		pane.setLoading(false)
	}()
	a := newBrowserToolApp(t, pane)

	start := time.Now()
	if _, err := a.browserTool(context.Background(), "wait", nil); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("wait returned after %s, before the page went idle", elapsed)
	}
}

func TestBrowserNavigate(t *testing.T) {
	pane := &fakeBrowserPane{url: "https://nav.test/", canBack: true, canForward: true}
	a := newBrowserToolApp(t, pane)
	// Reload refuses a tab whose committed URL is still blank.
	a.browserActiveTab().url = "https://nav.test/"

	payload, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "back"})
	if err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://nav.test/" {
		t.Fatalf("url %v", payload["url"])
	}
	if _, backs := pane.counts(); backs != 1 {
		t.Fatalf("backs %d", backs)
	}

	if _, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "forward"}); err != nil {
		t.Fatal(err)
	}
	if pane.forwardedCount() != 1 {
		t.Fatalf("forwards %d", pane.forwardedCount())
	}

	if _, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "reload"}); err != nil {
		t.Fatal(err)
	}
	if reloads, _ := pane.counts(); reloads != 1 {
		t.Fatalf("reloads %d", reloads)
	}

	if _, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "sideways"}); err == nil {
		t.Fatal("unknown navigation action should fail")
	}
}

func TestBrowserNavigateUnavailableHistory(t *testing.T) {
	a := newBrowserToolApp(t, &fakeBrowserPane{url: "https://nav.test/"})
	if _, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "back"}); err == nil ||
		!strings.Contains(err.Error(), "back") {
		t.Fatalf("back without history err = %v", err)
	}
	if _, err := a.browserTool(context.Background(), "navigate", map[string]any{"action": "forward"}); err == nil ||
		!strings.Contains(err.Error(), "forward") {
		t.Fatalf("forward without history err = %v", err)
	}
}

func TestBrowserEvalResult(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.evalFn = func(code string) (any, error) {
		if code != "document.title" {
			t.Fatalf("eval script %q", code)
		}
		return "the title", nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "eval", map[string]any{"code": "document.title"})
	if err != nil {
		t.Fatal(err)
	}
	if payload["result"] != "the title" {
		t.Fatalf("result %v", payload["result"])
	}
}

func TestBrowserEvalTruncatesLargeResults(t *testing.T) {
	pane := &fakeBrowserPane{}
	pane.evalFn = func(string) (any, error) {
		return strings.Repeat("y", 70000), nil
	}
	a := newBrowserToolApp(t, pane)

	payload, err := a.browserTool(context.Background(), "eval", map[string]any{"code": "big()"})
	if err != nil {
		t.Fatal(err)
	}
	notice, ok := payload["result"].(map[string]any)
	if !ok || notice["truncated"] != true {
		t.Fatalf("result %+v", payload["result"])
	}
}
