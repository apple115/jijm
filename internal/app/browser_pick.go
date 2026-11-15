package app

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

//go:embed browser_pick.js
var browserPickPreload string

const (
	browserPickMarker     = "jijm.browser-pick.v1"
	browserPickMaxMessage = 16 << 10
	browserPickTimeout    = 125 * time.Second // the page cleans up at 120 seconds
)

// EvalContext returns through the native WebView's callback, not a global
// message listener or a Go method exposed to the page. mygo 0.7.4 awaits JS
// promises; only this pane's top document can answer this invocation.
type browserPicker interface {
	EvalContext(context.Context, string) (any, error)
	OnWillNavigate(func(*mygo.NavigateEvent)) func()
	Focus()
}

func (v browserView) EvalContext(ctx context.Context, script string) (any, error) {
	return v.Page().EvalContext(ctx, script)
}
func (v browserView) OnWillNavigate(fn func(*mygo.NavigateEvent)) func() {
	return v.Page().OnWillNavigate(fn)
}

var _ browserPicker = browserView{}

// Requests are immutable after dispatch. The UI owns the current pointer;
// cancellation invalidates it before asynchronous cleanup can answer.
type browserPickRequest struct {
	token, chatID, url string
	pane               browserPane
	// tab is the tab the request was made in; generation is its navigation
	// counter then, which native navigation bumps before the UI queue drains.
	tab        *browserTab
	generation uint64
	bridge     browserPicker
	cancel     context.CancelFunc
}

type browserPickState struct {
	request    *browserPickRequest
	last       *browserPickedElement
	lastChatID string
	selection  browserPickSelection
}

type browserPickedElement struct {
	URL        string            `json:"url"`
	Title      string            `json:"title"`
	Tag        string            `json:"tag"`
	Selector   string            `json:"selector"`
	Text       string            `json:"text"`
	Attributes map[string]string `json:"attributes"`
	// Generated from the allowlisted fields, never raw page outerHTML.
	HTML string `json:"html,omitempty"`
}

type browserPickMessage struct {
	Marker  string                `json:"marker"`
	Token   string                `json:"token"`
	URL     string                `json:"url"`
	Status  string                `json:"status"`
	Element *browserPickedElement `json:"element,omitempty"`
}

func (a *App) browserPickAvailable() bool {
	tab := a.browserActiveTab()
	if tab == nil {
		return false
	}
	_, ok := tab.pane.(browserPicker)
	return ok && !tab.loading && tab.err == "" && tab.url != "" && a.chatByID(a.activeChatID) != nil
}

func (a *App) toggleBrowserPick() {
	if a.browser.pick.request != nil {
		a.cancelBrowserPick()
		return
	}
	if !a.browserPickAvailable() {
		return
	}
	pageURL := a.browserPageURL()
	if pageURL == "" || len(pageURL) > 4096 || browserPickURL(pageURL) == "" {
		a.notify("此页面不支持选取元素", true)
		return
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		a.notify("无法启动元素选取", true)
		return
	}
	tab := a.browserActiveTab()
	if tab == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserPickTimeout)
	r := &browserPickRequest{
		token: hex.EncodeToString(token[:]), chatID: a.activeChatID, url: pageURL,
		pane: tab.pane, tab: tab, generation: tab.navigation.Load(),
		bridge: tab.pane.(browserPicker), cancel: cancel,
	}
	a.browser.pick.request = r
	a.browser.pick.last = nil
	r.bridge.Focus()
	// All interpolated values are Go JSON literals. No page data is code.
	tokenJSON, _ := json.Marshal(r.token)
	urlJSON, _ := json.Marshal(r.url)
	script := fmt.Sprintf(`(() => {
		const picker = window.__jijmElementPickerV1;
		if (!picker) throw new Error("picker unavailable");
		return picker.begin(%s, %s);
	})()`, tokenJSON, urlJSON)
	go func() {
		value, err := r.bridge.EvalContext(ctx, script)
		cancel()
		a.browserPost(func() { a.finishBrowserPick(r, value, err) })
	}()
}

func (a *App) cancelBrowserPick() {
	r := a.browser.pick.request
	if r == nil {
		return
	}
	a.browser.pick.request = nil
	r.cancel()
	cleanupBrowserPick(r)
}

func cleanupBrowserPick(r *browserPickRequest) {
	// Cancellation of EvalContext aborts Go's wait, not JavaScript. Explicitly
	// resolve/remove the page session too. A token tombstone covers a cancel
	// that overtakes begin on the native queue; the page also has a deadline.
	token, _ := json.Marshal(r.token)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = r.bridge.EvalContext(ctx, `window.__jijmElementPickerV1?.cancel(`+string(token)+`)`)
	}()
}

func (a *App) finishBrowserPick(r *browserPickRequest, value any, err error) {
	if a.browser.pick.request != r {
		return
	}
	a.browser.pick.request = nil
	r.cancel()
	cleanupBrowserPick(r)
	if r.tab == nil || r.tab.ownerChatID != r.chatID ||
		a.browserActivePane() != r.pane || r.tab.navigation.Load() != r.generation ||
		a.activeChatID != r.chatID || a.chatByID(r.chatID) == nil ||
		!a.git.open || a.inspector.tab != inspectorBrowser || a.browserPageURL() != r.url {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			a.notify("元素选取已超时", true)
		} else {
			a.notify("此页面或原生 WebView 不支持元素选取", true)
		}
		return
	}
	message, err := parseBrowserPick(value, r)
	if err != nil {
		a.notify("已忽略无效的元素选取结果", true)
		return
	}
	switch message.Status {
	case "selected":
		if a.appendBrowserPickDraft(r.chatID, *message.Element) {
			a.browser.pick.last = message.Element
			a.browser.pick.lastChatID = r.chatID
		}
	case "frame":
		a.notify("仅支持顶层页面元素；不读取 iframe、跨域框架或嵌入文档内部", true)
	case "timeout":
		a.notify("元素选取已超时", true)
	case "unsupported", "oversize":
		a.notify("此元素无法安全提取上下文", true)
	}
}

func parseBrowserPick(value any, r *browserPickRequest) (browserPickMessage, error) {
	var m browserPickMessage
	raw, ok := value.(string)
	if !ok || len(raw) == 0 || len(raw) > browserPickMaxMessage || !utf8.ValidString(raw) {
		return m, errors.New("invalid message size or type")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return m, errors.New("trailing message")
	}
	if m.Marker != browserPickMarker || m.Token != r.token || m.URL != r.url {
		return m, errors.New("wrong picker session")
	}
	switch m.Status {
	case "cancelled", "navigated", "timeout", "frame", "unsupported", "oversize":
		if m.Element != nil {
			return m, errors.New("unexpected element")
		}
		return m, nil
	case "selected":
		if m.Element == nil {
			return m, errors.New("missing element")
		}
	default:
		return m, errors.New("unknown picker status")
	}
	e := m.Element
	if len(e.Tag) == 0 || len(e.Tag) > 48 || strings.ContainsAny(e.Tag, "<>\"' /\t\r\n") ||
		len(e.Selector) == 0 || len(e.Selector) > 2048 || len(e.Title) > 640 ||
		len(e.Text) > 1440 || len(e.URL) > 3072 || len(e.Attributes) > 7 || e.HTML != "" {
		return m, errors.New("invalid element fields")
	}
	for _, ch := range e.Tag {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
			return m, errors.New("invalid tag")
		}
	}
	// The URL comes from the captured native page, never an arbitrary payload.
	e.URL = browserPickURL(r.url)
	e.Title = browserPickText(e.Title, 160)
	e.Selector = browserPickText(e.Selector, 512)
	e.Text = browserPickText(e.Text, 360)
	attrs := make(map[string]string)
	for name, value := range e.Attributes {
		if len(value) > 512 {
			return m, errors.New("attribute too large")
		}
		switch name {
		case "id", "class", "role", "aria-label", "alt", "type":
			attrs[name] = browserPickText(value, 128)
		case "href":
			if e.Tag == "a" {
				attrs[name] = browserPickURL(value)
			}
		default:
			return m, errors.New("attribute not allowed")
		}
	}
	e.Attributes = attrs
	if e.Tag == "input" || e.Tag == "textarea" || e.Tag == "select" || e.Tag == "option" || attrs["role"] == "textbox" {
		e.Text = ""
		for name := range attrs {
			if name != "type" && name != "role" {
				delete(attrs, name)
			}
		}
	}
	switch e.Tag {
	case "html", "body", "script", "style", "noscript", "template", "iframe", "frame", "object", "embed":
		e.Text = ""
	}
	e.HTML = browserPickHTML(*e)
	return m, nil
}

func browserPickURL(raw string) string {
	if len(raw) > 4096 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
	case "file", "about":
	default:
		return ""
	}
	u.User, u.RawQuery, u.Fragment, u.RawFragment = nil, "", "", ""
	u.ForceQuery = false
	return browserPickText(u.String(), 768)
}

func browserPickText(s string, limit int) string {
	var out strings.Builder
	for _, r := range s {
		if limit == 0 {
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			r = ' '
		}
		out.WriteRune(r)
		limit--
	}
	return strings.TrimSpace(out.String())
}

func browserPickHTML(e browserPickedElement) string {
	var b strings.Builder
	b.WriteString("<" + e.Tag)
	keys := make([]string, 0, len(e.Attributes))
	for key := range e.Attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		attr := " " + key + `="` + html.EscapeString(e.Attributes[key]) + `"`
		if b.Len()+len(attr) < 900 {
			b.WriteString(attr)
		}
	}
	b.WriteString(">")
	b.WriteString(html.EscapeString(browserPickText(e.Text, 160)))
	b.WriteString("</" + e.Tag + ">")
	return b.String()
}

var iconBrowserPick = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 3H3v6M15 3h6v6M3 15v6h6M14 12l7 4-4 1-1 4z"/></svg>`)

func (a *App) browserPickButton(c *ui.Context) {
	t := c.Theme()
	color, tip := t.TextMuted, "选取元素（顶层页面；iframe 内部不支持）"
	if a.browser.pick.request != nil {
		color, tip = t.Accent, "取消选取元素（Esc）"
		c.OnShortcut(0, ui.KeyEscape, a.cancelBrowserPick)
	} else if pane := a.browserActivePane(); pane == nil {
		tip = "页面尚未打开"
	} else if _, ok := pane.(browserPicker); !ok {
		tip = "此 WebView 不支持元素选取"
	}
	iconButtonTinted(c, iconBrowserPick, "browser pick element", tip, color,
		a.browser.pick.request == nil && !a.browserPickAvailable(), a.toggleBrowserPick)
}

func (a *App) browserPickResult(c *ui.Context) {
	e := a.browser.pick.last
	if e == nil || a.browser.pick.lastChatID != a.activeChatID {
		return
	}
	t := c.Theme()
	ui.Row(c).Label("browser picked element").Gap(6).Padding(6, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Accent).Tooltip("已加入当前聊天草稿，尚未发送")
		ui.Text(c, e.Selector).SingleLine().Grow(1).Font("monospace").FontSize(textSize(textCode, 0)).
			Tooltip(e.Selector + "\n" + e.Text)
		iconButton(c, iconEsc, "dismiss browser picked element", "收起元素摘要", false, func() {
			a.browser.pick.last = nil
		})
	})
}
