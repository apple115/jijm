package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jijm/internal/claude"
)

// BrowserToolHook overrides how a jijm_browser operation runs. It is the
// test and embedding seam; production leaves it nil, which selects the
// built-in implementation below.
var BrowserToolHook func(context.Context, string, map[string]any) (map[string]any, error)

// browserResultSession is the optional part of a sidecar session that
// answers a browser_request. A session without it (an old test fake) simply
// receives no answer.
type browserResultSession interface {
	BrowserResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

const (
	// browserToolTimeout leaves room under the sidecar's 30 second expiry,
	// so the agent always receives this bridge's clearer error instead of a
	// generic timeout.
	browserToolTimeout = 20 * time.Second
	// browserToolIdleTimeout bounds how long read, screenshot and navigate
	// wait for the page's current load to finish before acting anyway.
	browserToolIdleTimeout = 10 * time.Second
	// browserToolMaxText bounds one read result.
	browserToolMaxText = 20000
	// browserToolMaxImageBytes bounds one base64 screenshot payload.
	browserToolMaxImageBytes = 8 << 20
	// browserToolMaxEvalJSON bounds the serialized eval result.
	browserToolMaxEvalJSON = 64 << 10
	// browserToolPollEvery is the wait selector poll interval.
	browserToolPollEvery = 100 * time.Millisecond
	// browserToolWaitDefaultMS and browserToolWaitMaxMS bound wait selector
	// timeouts.
	browserToolWaitDefaultMS = 10000
	browserToolWaitMaxMS     = 20000
	// browserToolWaitMaxDelayMS bounds a plain ms wait.
	browserToolWaitMaxDelayMS = 10000
)

// errBrowserNoPage is the one error every operation shares when the active
// browser tab holds no page.
var errBrowserNoPage = errors.New("the Browser tab has no page open")

// onBrowserRequest runs one built-in browser tool call off the UI thread and
// writes the answer back. The sidecar expires an unanswered call after 30
// seconds, so every path answers: a bad argument frame and a failed hook both
// become an error result.
func (a *App) onBrowserRequest(c *chatState, m claude.Message) {
	session, ok := c.orch.(browserResultSession)
	if !ok {
		return
	}
	chatID := a.activeChatID
	if c != nil {
		chatID = c.meta.ID
	}
	args := map[string]any{}
	if len(m.Args) > 0 {
		if err := json.Unmarshal(m.Args, &args); err != nil {
			go answerBrowser(session, m.RequestID, nil, err)
			return
		}
	}
	go func() {
		var payload map[string]any
		var err error
		if BrowserToolHook != nil {
			payload, err = BrowserToolHook(context.Background(), m.Op, args)
		} else {
			payload, err = a.browserToolFor(context.Background(), chatID, m.Op, args)
		}
		answerBrowser(session, m.RequestID, payload, err)
	}()
}

// answerBrowser marshals one result and writes it. A payload that will not
// marshal becomes a failure, never an empty success.
func answerBrowser(session browserResultSession, requestID int, payload map[string]any, hookErr error) {
	var raw json.RawMessage
	errText := ""
	if hookErr != nil {
		errText = hookErr.Error()
	} else if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			errText = err.Error()
		} else {
			raw = encoded
		}
	}
	// A failed write means the sidecar is gone; its close path already tells
	// the person, and there is no session left to correct.
	_ = session.BrowserResult(requestID, errText == "", raw, errText)
}

// browserTool runs one jijm_browser operation against the active chat's
// Browser tab.
func (a *App) browserTool(ctx context.Context, op string, args map[string]any) (map[string]any, error) {
	return a.browserToolFor(ctx, a.activeChatID, op, args)
}

// browserToolFor runs one jijm_browser operation against the tab one chat
// owns, without moving the visible tab. Argument errors are reported before
// touching the page; every operation needs a page and shares
// errBrowserNoPage when that chat has no tab.
func (a *App) browserToolFor(ctx context.Context, chatID, op string, args map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, browserToolTimeout)
	defer cancel()
	if args == nil {
		args = map[string]any{}
	}
	switch op {
	case "read":
		selector, hasSelector, err := browserOptionalStringArg(args, "selector")
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolRead(ctx, pane, selector, hasSelector)
	case "screenshot":
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolScreenshot(ctx, pane)
	case "click":
		selector, hasSelector, err := browserOptionalStringArg(args, "selector")
		if err != nil {
			return nil, err
		}
		text, hasText, err := browserOptionalStringArg(args, "text")
		if err != nil {
			return nil, err
		}
		if hasSelector == hasText {
			return nil, errors.New("click needs exactly one of selector or text")
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolClick(ctx, pane, selector, hasSelector, text)
	case "type":
		selector, err := browserStringArg(args, "selector")
		if err != nil {
			return nil, err
		}
		text, err := browserTextArg(args)
		if err != nil {
			return nil, err
		}
		submit, err := browserBoolArg(args, "submit")
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolType(ctx, pane, selector, text, submit)
	case "keys":
		combination, err := browserStringArg(args, "keys")
		if err != nil {
			return nil, err
		}
		keys, err := parseBrowserKeys(combination)
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolKeys(ctx, pane, combination, keys)
	case "scroll":
		dy, err := browserNumberArg(args, "dy", 600)
		if err != nil {
			return nil, err
		}
		selector, hasSelector, err := browserOptionalStringArg(args, "selector")
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolScroll(ctx, pane, dy, selector, hasSelector)
	case "wait":
		selector, hasSelector, err := browserOptionalStringArg(args, "selector")
		if err != nil {
			return nil, err
		}
		timeoutMS, err := browserIntArg(args, "timeout_ms", browserToolWaitDefaultMS)
		if err != nil {
			return nil, err
		}
		timeoutMS = min(max(timeoutMS, 0), browserToolWaitMaxMS)
		delayMS, err := browserIntArg(args, "ms", 0)
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolWait(ctx, pane, selector, hasSelector, timeoutMS, delayMS, browserArgPresent(args, "ms"))
	case "navigate":
		action, err := browserStringArg(args, "action")
		if err != nil {
			return nil, err
		}
		switch action {
		case "back", "forward", "reload":
		default:
			return nil, fmt.Errorf("unknown browser navigation action %q", action)
		}
		return a.browserToolNavigate(ctx, chatID, action)
	case "eval":
		code, err := browserCodeArg(args)
		if err != nil {
			return nil, err
		}
		pane, err := a.browserToolPane(ctx, chatID)
		if err != nil {
			return nil, err
		}
		return a.browserToolEval(ctx, pane, code)
	default:
		return nil, fmt.Errorf("unknown browser operation %q", op)
	}
}

// browserToolPane asks the UI thread for one chat's active Browser tab's
// page. App browser state is only read there; the page itself is then called
// from this goroutine.
func (a *App) browserToolPane(ctx context.Context, chatID string) (browserPane, error) {
	answers := make(chan browserPane, 1)
	a.browserPost(func() {
		tab := a.browserActiveTabFor(chatID)
		if tab == nil {
			answers <- nil
			return
		}
		answers <- tab.pane
	})
	select {
	case pane := <-answers:
		if pane == nil {
			return nil, errBrowserNoPage
		}
		return pane, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *App) browserToolRead(ctx context.Context, pane browserPane, selector string, hasSelector bool) (map[string]any, error) {
	waitBrowserIdle(ctx, pane)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	elementJS := "document.body"
	if hasSelector {
		elementJS = "document.querySelector(" + browserJSString(selector) + ")"
	}
	value, err := pane.Eval(`(() => {
  const el = ` + elementJS + `;
  if (!el) return { missing: true };
  return { title: document.title, text: el.innerText || "" };
})()`)
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("the page returned no read result")
	}
	if missing, _ := result["missing"].(bool); missing {
		if hasSelector {
			return nil, fmt.Errorf("selector %q matches no element", selector)
		}
		return map[string]any{"url": pane.URL(), "title": "", "text": ""}, nil
	}
	title, _ := result["title"].(string)
	text, _ := result["text"].(string)
	return map[string]any{
		"url":   pane.URL(),
		"title": title,
		"text":  browserCapText(text),
	}, nil
}

// browserCapText trims one page text and caps it at browserToolMaxText runes,
// marking a cut result with a trailing [truncated] line.
func browserCapText(text string) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= browserToolMaxText {
		return text
	}
	runes := []rune(text)
	return string(runes[:browserToolMaxText]) + "\n[truncated]"
}

func (a *App) browserToolScreenshot(ctx context.Context, pane browserPane) (map[string]any, error) {
	waitBrowserIdle(ctx, pane)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := pane.CapturePage()
	if err != nil {
		return nil, fmt.Errorf("capture the page: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("the page captured no image")
	}
	data := base64.StdEncoding.EncodeToString(raw)
	if len(data) > browserToolMaxImageBytes {
		return nil, fmt.Errorf("screenshot is too large: %d encoded bytes, limit %d", len(data), browserToolMaxImageBytes)
	}
	return map[string]any{"media_type": "image/png", "data": data}, nil
}

func (a *App) browserToolClick(ctx context.Context, pane browserPane, selector string, hasSelector bool, text string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetJS := "null"
	textJS := "null"
	if hasSelector {
		targetJS = browserJSString(selector)
	} else {
		textJS = browserJSString(text)
	}
	value, err := pane.Eval(`(() => {
  const selector = ` + targetJS + `;
  const text = ` + textJS + `;
  const label = n => ((n.innerText || n.value || n.getAttribute("aria-label") || "") + "").trim();
  let el = null;
  if (selector !== null) {
    el = document.querySelector(selector);
  } else {
    const candidates = Array.from(document.querySelectorAll("a, button, [role=button], input[type=submit], summary, label"));
    const wanted = text.trim().toLowerCase();
    el = candidates.find(n => label(n).toLowerCase() === wanted) ||
      candidates.find(n => label(n).toLowerCase().includes(wanted)) || null;
  }
  if (!el) return { missing: true };
  el.scrollIntoView({ block: "center" });
  const clicked = label(el);
  setTimeout(() => el.click(), 0);
  return { clicked: clicked };
})()`)
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("the page returned no click result")
	}
	if missing, _ := result["missing"].(bool); missing {
		if hasSelector {
			return nil, fmt.Errorf("selector %q matches no element", selector)
		}
		return nil, fmt.Errorf("no element matches the text %q", text)
	}
	clicked, _ := result["clicked"].(string)
	return map[string]any{"clicked": clicked}, nil
}

func (a *App) browserToolType(ctx context.Context, pane browserPane, selector, text string, submit bool) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, err := pane.Eval(`(() => {
  const el = document.querySelector(` + browserJSString(selector) + `);
  if (!el) return { missing: true };
  const text = ` + browserJSString(text) + `;
  const textarea = el.tagName === "TEXTAREA";
  const proto = textarea ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value").set;
  el.focus();
  if (setter) setter.call(el, text); else el.value = text;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
  if (` + strconv.FormatBool(submit) + `) {
    const form = el.form || el.closest("form");
    if (form && typeof form.requestSubmit === "function") {
      form.requestSubmit();
    } else {
      setTimeout(() => {
        const options = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
        el.dispatchEvent(new KeyboardEvent("keydown", options));
        el.dispatchEvent(new KeyboardEvent("keypress", options));
        el.dispatchEvent(new KeyboardEvent("keyup", options));
      }, 0);
    }
  }
  return { typed: [...text].length };
})()`)
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("the page returned no type result")
	}
	if missing, _ := result["missing"].(bool); missing {
		return nil, fmt.Errorf("selector %q matches no element", selector)
	}
	return map[string]any{"typed": utf8.RuneCountInString(text)}, nil
}

// browserKeyCombo is one parsed key combination, ready to serialize into a
// KeyboardEvent.
type browserKeyCombo struct {
	key     string
	code    string
	keyCode int
	ctrl    bool
	shift   bool
	alt     bool
	meta    bool
}

// parseBrowserKeys parses one combination such as "ctrl+shift+Enter" or "a".
// Only the modifiers jijm accepts and the named keys the page bridge supports
// are recognized; anything else is an error, so a typo never becomes a no-op.
func parseBrowserKeys(combination string) (browserKeyCombo, error) {
	trimmed := strings.TrimSpace(combination)
	if trimmed == "" {
		return browserKeyCombo{}, errors.New("keys is required")
	}
	parts := strings.Split(trimmed, "+")
	var combo browserKeyCombo
	for _, part := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "cmd", "command", "meta":
			combo.meta = true
		case "ctrl", "control":
			combo.ctrl = true
		case "shift":
			combo.shift = true
		case "alt", "option", "opt":
			combo.alt = true
		default:
			return browserKeyCombo{}, fmt.Errorf("unknown modifier %q in keys %q", part, combination)
		}
	}
	base := strings.TrimSpace(parts[len(parts)-1])
	named := map[string]struct {
		key     string
		code    string
		keyCode int
	}{
		"enter":      {"Enter", "Enter", 13},
		"esc":        {"Escape", "Escape", 27},
		"escape":     {"Escape", "Escape", 27},
		"tab":        {"Tab", "Tab", 9},
		"space":      {" ", "Space", 32},
		"backspace":  {"Backspace", "Backspace", 8},
		"delete":     {"Delete", "Delete", 46},
		"home":       {"Home", "Home", 36},
		"end":        {"End", "End", 35},
		"pageup":     {"PageUp", "PageUp", 33},
		"pagedown":   {"PageDown", "PageDown", 34},
		"up":         {"ArrowUp", "ArrowUp", 38},
		"arrowup":    {"ArrowUp", "ArrowUp", 38},
		"down":       {"ArrowDown", "ArrowDown", 40},
		"arrowdown":  {"ArrowDown", "ArrowDown", 40},
		"left":       {"ArrowLeft", "ArrowLeft", 37},
		"arrowleft":  {"ArrowLeft", "ArrowLeft", 37},
		"right":      {"ArrowRight", "ArrowRight", 39},
		"arrowright": {"ArrowRight", "ArrowRight", 39},
	}
	if key, ok := named[strings.ToLower(base)]; ok {
		combo.key, combo.code, combo.keyCode = key.key, key.code, key.keyCode
		return combo, nil
	}
	runes := []rune(base)
	if len(runes) != 1 {
		return browserKeyCombo{}, fmt.Errorf("unknown key %q in keys %q", base, combination)
	}
	char := runes[0]
	combo.key = base
	combo.keyCode = int(unicode.ToUpper(char))
	switch {
	case char >= 'a' && char <= 'z':
		combo.code = "Key" + strings.ToUpper(string(char))
	case char >= 'A' && char <= 'Z':
		combo.code = "Key" + string(char)
	case char >= '0' && char <= '9':
		combo.code = "Digit" + string(char)
	}
	return combo, nil
}

func (a *App) browserToolKeys(ctx context.Context, pane browserPane, combination string, keys browserKeyCombo) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, err := pane.Eval(`(() => {
  const target = document.activeElement || document.body;
  if (!target) return { dispatched: false };
  const init = {
    key: ` + browserJSString(keys.key) + `, code: ` + browserJSString(keys.code) + `,
    keyCode: ` + strconv.Itoa(keys.keyCode) + `, which: ` + strconv.Itoa(keys.keyCode) + `,
    bubbles: true, cancelable: true,
    ctrlKey: ` + strconv.FormatBool(keys.ctrl) + `, shiftKey: ` + strconv.FormatBool(keys.shift) + `,
    altKey: ` + strconv.FormatBool(keys.alt) + `, metaKey: ` + strconv.FormatBool(keys.meta) + `,
  };
  target.dispatchEvent(new KeyboardEvent("keydown", init));
  target.dispatchEvent(new KeyboardEvent("keypress", init));
  target.dispatchEvent(new KeyboardEvent("keyup", init));
  return { dispatched: true };
})()`)
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("the page returned no keys result")
	}
	if dispatched, ok := result["dispatched"].(bool); ok && !dispatched {
		return nil, errors.New("the page has no element to receive keys")
	}
	return map[string]any{"pressed": combination}, nil
}

func (a *App) browserToolScroll(ctx context.Context, pane browserPane, dy float64, selector string, hasSelector bool) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetJS := "null"
	if hasSelector {
		targetJS = "document.querySelector(" + browserJSString(selector) + ")"
	}
	value, err := pane.Eval(`(() => {
  const target = ` + targetJS + `;
  if (` + strconv.FormatBool(hasSelector) + ` && !target) return { missing: true };
  if (target) target.scrollIntoView(); else window.scrollBy(0, ` + strconv.FormatFloat(dy, 'f', -1, 64) + `);
  return { y: window.scrollY };
})()`)
	if err != nil {
		return nil, err
	}
	result, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("the page returned no scroll result")
	}
	if missing, _ := result["missing"].(bool); missing {
		return nil, fmt.Errorf("selector %q matches no element", selector)
	}
	y, ok := result["y"].(float64)
	if !ok {
		return nil, errors.New("the page returned no scroll position")
	}
	return map[string]any{"scroll_y": int(math.Round(y))}, nil
}

func (a *App) browserToolWait(ctx context.Context, pane browserPane, selector string, hasSelector bool, timeoutMS, delayMS int, hasDelay bool) (map[string]any, error) {
	if hasSelector {
		deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
		script := `!!document.querySelector(` + browserJSString(selector) + `)`
		for {
			value, err := pane.Eval(script)
			if err != nil {
				return nil, err
			}
			if present, _ := value.(bool); present {
				return map[string]any{"ok": true}, nil
			}
			if !time.Now().Before(deadline) {
				return nil, fmt.Errorf("selector %q did not appear within %d ms", selector, timeoutMS)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(browserToolPollEvery):
			}
		}
	}
	if hasDelay {
		delay := time.Duration(min(max(delayMS, 0), browserToolWaitMaxDelayMS)) * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		return map[string]any{"ok": true}, nil
	}
	waitBrowserIdle(ctx, pane)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// browserToolNavigate changes history or reloads through the App navigation
// helpers on the UI thread, so the tab's loading and error state update as a
// person's click would, then waits for the page to settle.
func (a *App) browserToolNavigate(ctx context.Context, chatID, action string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type outcome struct {
		pane browserPane
		err  error
	}
	answers := make(chan outcome, 1)
	a.browserPost(func() {
		tab := a.browserActiveTabFor(chatID)
		if tab == nil || tab.pane == nil {
			answers <- outcome{err: errBrowserNoPage}
			return
		}
		switch action {
		case "back":
			if !tab.pane.CanGoBack() {
				answers <- outcome{err: errors.New("the Browser tab cannot go back")}
				return
			}
			a.browserBackTab(tab)
		case "forward":
			if !tab.pane.CanGoForward() {
				answers <- outcome{err: errors.New("the Browser tab cannot go forward")}
				return
			}
			a.browserForwardTab(tab)
		case "reload":
			a.browserReloadTab(tab)
		}
		answers <- outcome{pane: tab.pane}
	})
	select {
	case answer := <-answers:
		if answer.err != nil {
			return nil, answer.err
		}
		waitBrowserIdle(ctx, answer.pane)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return map[string]any{"url": answer.pane.URL()}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *App) browserToolEval(ctx context.Context, pane browserPane, code string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, err := pane.Eval(code)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode the eval result: %w", err)
	}
	if len(encoded) > browserToolMaxEvalJSON {
		return map[string]any{"result": map[string]any{
			"truncated": true,
			"bytes":     len(encoded),
			"reason":    "the result exceeded 64 KiB",
		}}, nil
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return nil, err
	}
	return map[string]any{"result": decoded}, nil
}

// waitBrowserIdle polls until the page stops loading, at most
// browserToolIdleTimeout. It is best effort: a page that never settles is
// read and captured as it is, and ctx cancellation ends the wait early.
func waitBrowserIdle(ctx context.Context, pane browserPane) {
	deadline := time.Now().Add(browserToolIdleTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	for pane.Loading() {
		if !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// browserJSString renders one Go string as a JavaScript string literal.
func browserJSString(text string) string {
	raw, err := json.Marshal(text)
	if err != nil {
		return `""`
	}
	return string(raw)
}

func browserStringArg(args map[string]any, name string) (string, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return "", fmt.Errorf("%s is required", name)
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", name)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return text, nil
}

func browserOptionalStringArg(args map[string]any, name string) (string, bool, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return "", false, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("%s must be a string", name)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false, nil
	}
	return text, true, nil
}

// browserTextArg is the type tool's text: leading and trailing spaces are
// part of what the person wants typed, so it is not trimmed.
func browserTextArg(args map[string]any) (string, error) {
	raw, ok := args["text"]
	if !ok || raw == nil {
		return "", errors.New("text is required")
	}
	text, ok := raw.(string)
	if !ok {
		return "", errors.New("text must be a string")
	}
	return text, nil
}

func browserCodeArg(args map[string]any) (string, error) {
	raw, ok := args["code"]
	if !ok || raw == nil {
		return "", errors.New("code is required")
	}
	code, ok := raw.(string)
	if !ok {
		return "", errors.New("code must be a string")
	}
	if strings.TrimSpace(code) == "" {
		return "", errors.New("code is required")
	}
	return code, nil
}

func browserBoolArg(args map[string]any, name string) (bool, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", name)
	}
	return value, nil
}

func browserNumberArg(args map[string]any, name string, fallback float64) (float64, error) {
	raw, ok := args[name]
	if !ok || raw == nil {
		return fallback, nil
	}
	number, ok := computerNumber(raw)
	if !ok {
		return 0, fmt.Errorf("%s must be a number", name)
	}
	return number, nil
}

func browserIntArg(args map[string]any, name string, fallback int) (int, error) {
	value, err := browserNumberArg(args, name, float64(fallback))
	if err != nil {
		return 0, err
	}
	return int(math.Round(value)), nil
}

func browserArgPresent(args map[string]any, name string) bool {
	raw, ok := args[name]
	return ok && raw != nil
}
