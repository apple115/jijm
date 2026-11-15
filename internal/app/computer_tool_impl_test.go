package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/computer"
)

// newComputerToolHarness installs a fake backend and runs the panel's
// background work in place, so a tool call completes before it returns.
func newComputerToolHarness(t *testing.T) (*App, *fakeComputerBackend) {
	t.Helper()
	fake := &fakeComputerBackend{
		perms: computer.Permissions{ScreenCapture: true, Accessibility: true, PostEvent: true},
		windows: []computer.Window{
			{ID: 42, PID: 7, Owner: "Safari", Name: "Docs", X: 10, Y: 20, W: 1280, H: 720, OnScreen: true},
			{ID: 43, PID: 8, Owner: "Terminal", Name: "shell", X: 40, Y: 40, W: 800, H: 600, OnScreen: true},
		},
	}
	oldFactory := computerBackendFactory
	computerBackendFactory = func() computer.Backend { return fake }
	t.Cleanup(func() { computerBackendFactory = oldFactory })

	a := New("")
	a.computer.goAsync = func(fn func()) { fn() }
	a.computer.post = func(fn func()) { fn() }
	return a, fake
}

func mirrorComputerTool(t *testing.T, a *App, window string) map[string]any {
	t.Helper()
	payload, err := a.computerTool(context.Background(), "mirror", map[string]any{"window": window})
	if err != nil {
		t.Fatalf("mirror %q: %v", window, err)
	}
	return payload
}

func TestComputerToolList(t *testing.T) {
	a, _ := newComputerToolHarness(t)
	payload, err := a.computerTool(context.Background(), "list", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := payload["text"].(string)
	for _, want := range []string{
		`id=42`, `owner="Safari"`, `name="Docs"`, `bounds=10,20 1280x720`, `on_screen=true`,
		`id=43`, `owner="Terminal"`, `name="shell"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("list text %q lacks %q", text, want)
		}
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 3 {
		t.Fatalf("list has %d lines, want a header and two windows: %q", len(lines), text)
	}
}

func TestComputerToolListHidesHelpersButStillResolvesThemByID(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	fake.windows = []computer.Window{
		{ID: 124327, PID: 4000, Owner: "jijm", Name: "jijm", X: 0, Y: 30, W: 2560, H: 1410, OnScreen: true},
		{ID: 124328, PID: 4000, Owner: "jijm", X: 545, Y: 701, W: 1470, H: 33},
		{ID: 124336, PID: 4000, Owner: "jijm", X: 1000, Y: 900, W: 500, H: 500},
	}
	payload, err := a.computerTool(context.Background(), "list", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := payload["text"].(string)
	if !strings.HasPrefix(text, "1 window(s):") || !strings.Contains(text, "id=124327") {
		t.Fatalf("list text %q does not name only the real window", text)
	}
	for _, hidden := range []string{"id=124328", "id=124336"} {
		if strings.Contains(text, hidden) {
			t.Fatalf("list text %q kept helper %s", text, hidden)
		}
	}

	// The agent may still address a window the picker hides by its id.
	mirrorComputerTool(t, a, "124336")
	if id, _, _, _ := fake.capture(); id != 124336 {
		t.Fatalf("capture window = %d, want the hidden helper 124336", id)
	}
}

func TestComputerToolMirrorResolvesWindows(t *testing.T) {
	tests := []struct {
		query string
		id    uint32
		name  string
	}{
		{"42", 42, "Safari · Docs"},
		{"43", 43, "Terminal · shell"},
		{"Docs", 42, "Safari · Docs"},
		{"safari", 42, "Safari · Docs"},
		{"doc", 42, "Safari · Docs"},
		{"shel", 43, "Terminal · shell"},
	}
	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			a, fake := newComputerToolHarness(t)
			payload := mirrorComputerTool(t, a, tc.query)
			if id, fps, maxWidth, _ := fake.capture(); id != tc.id || fps != 10 || maxWidth != computer.MaxCaptureWidth {
				t.Fatalf("capture = %d, %d fps, max %d", id, fps, maxWidth)
			}
			if !a.git.open || a.inspector.tab != inspectorComputer || !a.computer.mirroring {
				t.Fatalf("panel did not follow the mirror: open=%v tab=%d mirroring=%v",
					a.git.open, a.inspector.tab, a.computer.mirroring)
			}
			text, _ := payload["text"].(string)
			if !strings.Contains(text, tc.name) {
				t.Fatalf("mirror text %q does not name %q", text, tc.name)
			}
		})
	}
}

func TestComputerToolMirrorAmbiguityAndMissing(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	fake.windows = []computer.Window{
		{ID: 1, Owner: "Safari", Name: "Docs"},
		{ID: 2, Owner: "Safari", Name: "docs"},
		{ID: 3, Owner: "Notes", Name: "Other"},
	}
	for _, query := range []string{"docs", "safari"} {
		_, err := a.computerTool(context.Background(), "mirror", map[string]any{"window": query})
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("%q: err = %v, want an ambiguous error", query, err)
		}
		if !strings.Contains(err.Error(), "id=1") || !strings.Contains(err.Error(), "id=2") {
			t.Fatalf("%q: error does not list the candidates: %v", query, err)
		}
	}
	if _, err := a.computerTool(context.Background(), "mirror", map[string]any{"window": "do"}); err == nil ||
		!strings.Contains(err.Error(), "matches more than one") {
		t.Fatalf("substring collision err = %v", err)
	}
	if _, err := a.computerTool(context.Background(), "mirror", map[string]any{"window": "zzz"}); err == nil ||
		!strings.Contains(err.Error(), "no window matches") || !strings.Contains(err.Error(), "id=3") {
		t.Fatalf("missing window err = %v", err)
	}
	if _, err := a.computerTool(context.Background(), "mirror", map[string]any{"window": "  "}); err == nil ||
		!strings.Contains(err.Error(), "window is required") {
		t.Fatalf("empty window err = %v", err)
	}
	if id, _, _, _ := fake.capture(); id != 0 {
		t.Fatalf("a failed resolution started capture %d", id)
	}
}

func TestComputerToolClick(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	ctx := context.Background()

	if _, err := a.computerTool(ctx, "click", map[string]any{"x": 0.25, "y": 0.75, "button": "right", "clicks": 2.0}); err != nil {
		t.Fatal(err)
	}
	clicks, _, _, _ := fake.inputs()
	if len(clicks) != 1 {
		t.Fatalf("clicks = %+v", clicks)
	}
	if c := clicks[0]; c.id != 42 || c.button != "right" || c.clicks != 2 ||
		absFloat(c.x-0.25) > 1e-9 || absFloat(c.y-0.75) > 1e-9 {
		t.Fatalf("click = %+v", c)
	}

	if _, err := a.computerTool(ctx, "click", map[string]any{"x": 0.5, "y": 0.5}); err != nil {
		t.Fatal(err)
	}
	clicks, _, _, _ = fake.inputs()
	if c := clicks[1]; c.button != "left" || c.clicks != 1 {
		t.Fatalf("defaults = %+v", c)
	}

	for name, args := range map[string]map[string]any{
		"missing x":    {"y": 0.5},
		"missing y":    {"x": 0.5},
		"x out of 0-1": {"x": 1.5, "y": 0.5},
		"y not number": {"x": 0.5, "y": "0"},
		"fractional":   {"x": 0.5, "y": 0.5, "clicks": 1.5},
		"zero clicks":  {"x": 0.5, "y": 0.5, "clicks": 0.0},
		"bad button":   {"x": 0.5, "y": 0.5, "button": 3.0},
	} {
		if _, err := a.computerTool(ctx, "click", args); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}
}

func TestComputerToolTypeAndKeys(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	ctx := context.Background()

	if _, err := a.computerTool(ctx, "type", map[string]any{"text": "hi", "enter": true}); err != nil {
		t.Fatal(err)
	}
	typed := fake.typeInputs()
	if len(typed) != 1 || typed[0] != (computerType{id: 42, text: "hi", enter: true}) {
		t.Fatalf("types = %+v", typed)
	}
	if _, err := a.computerTool(ctx, "type", map[string]any{"text": ""}); err != nil {
		t.Fatalf("empty text with no Enter should be allowed: %v", err)
	}
	if typed := fake.typeInputs(); len(typed) != 2 || typed[1].text != "" || typed[1].enter {
		t.Fatalf("types = %+v", typed)
	}
	for name, args := range map[string]map[string]any{
		"missing text": {},
		"text number":  {"text": 3.0},
		"enter string": {"text": "x", "enter": "yes"},
	} {
		if _, err := a.computerTool(ctx, "type", args); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}

	for _, combo := range []string{"cmd+c", "enter", "ctrl+shift+t", "a"} {
		if _, err := a.computerTool(ctx, "keys", map[string]any{"keys": combo}); err != nil {
			t.Fatalf("%s: %v", combo, err)
		}
	}
	_, _, _, keys := fake.inputs()
	want := []computerKey{
		{id: 42, keyCode: 8, mods: []string{"command"}, text: ""},
		{id: 42, keyCode: 36},
		{id: 42, keyCode: 17, mods: []string{"control", "shift"}, text: ""},
		{id: 42, keyCode: 0, text: "a"},
	}
	if len(keys) != len(want) {
		t.Fatalf("keys = %+v", keys)
	}
	for i := range want {
		if keys[i].id != want[i].id || keys[i].keyCode != want[i].keyCode || keys[i].text != want[i].text ||
			strings.Join(keys[i].mods, ",") != strings.Join(want[i].mods, ",") {
			t.Fatalf("key %d = %+v, want %+v", i, keys[i], want[i])
		}
	}
	for name, args := range map[string]map[string]any{
		"missing keys": {},
		"unknown key":  {"keys": "media"},
	} {
		if _, err := a.computerTool(ctx, "keys", args); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}
}

func TestComputerToolScroll(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	ctx := context.Background()

	if _, err := a.computerTool(ctx, "scroll", map[string]any{"delta_x": 0.1, "delta_y": -0.2}); err != nil {
		t.Fatal(err)
	}
	_, scrolls, _, _ := fake.inputs()
	if len(scrolls) != 1 {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	scroll := scrolls[0]
	if scroll.id != 42 || absFloat(scroll.x-0.5) > 1e-9 || absFloat(scroll.y-0.5) > 1e-9 ||
		absFloat(scroll.dx-128) > 1e-6 || absFloat(scroll.dy+144) > 1e-6 {
		t.Fatalf("scroll = %+v, want dx=128 dy=-144 at the center", scroll)
	}
	if _, err := a.computerTool(ctx, "scroll", nil); err != nil {
		t.Fatalf("an empty scroll should still reach the manager: %v", err)
	}
	if _, scrolls, _, _ = fake.inputs(); len(scrolls) != 2 || scrolls[1].dx != 0 || scrolls[1].dy != 0 {
		t.Fatalf("empty scroll = %+v", scrolls)
	}
}

func TestComputerToolScreenshot(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	ctx := context.Background()

	if _, err := a.computerTool(ctx, "screenshot", nil); err == nil || !strings.Contains(err.Error(), "no frame") {
		t.Fatalf("screenshot before a frame err = %v", err)
	}

	// BT.709 video-range samples for pure red.
	frame := computerTestFrame(8, 8, 3)
	for i := range frame.Y {
		frame.Y[i] = 63
	}
	for i := 0; i < len(frame.UV); i += 2 {
		frame.UV[i], frame.UV[i+1] = 102, 240
	}
	fake.emit(frame)
	payload, err := a.computerTool(ctx, "screenshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["media_type"] != "image/png" {
		t.Fatalf("media type = %v", payload["media_type"])
	}
	data, _ := payload["data"].(string)
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("data is not base64: %v", err)
	}
	picture, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("data is not a PNG: %v", err)
	}
	if picture.Bounds() != image.Rect(0, 0, 8, 8) {
		t.Fatalf("PNG bounds = %v", picture.Bounds())
	}
	r, g, b, alpha := picture.At(0, 0).RGBA()
	if r>>8 < 253 || g>>8 > 2 || b>>8 > 2 || alpha != 0xffff {
		t.Fatalf("first pixel = %x %x %x %x, want red", r, g, b, alpha)
	}

	if _, err := computerScreenshotPayload(make([]byte, 8*8*4), 8, 8, 16); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized payload err = %v", err)
	}
}

func TestComputerScreenshotPayloadScalesDownToItsBudget(t *testing.T) {
	const width, height, limit = 256, 144, 16 << 10
	pix := make([]byte, 4*width*height)
	seed := uint32(0x9e3779b9)
	for i := range pix {
		// A deterministic xorshift keeps the picture noisy, so a full-size
		// PNG cannot compress under the budget.
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		pix[i] = byte(seed)
	}
	payload, err := computerScreenshotPayload(pix, width, height, limit)
	if err != nil {
		t.Fatalf("a large screenshot did not fit its budget: %v", err)
	}
	data, _ := payload["data"].(string)
	if len(data) > limit {
		t.Fatalf("payload = %d base64 bytes, over the %d-byte budget", len(data), limit)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("data is not base64: %v", err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("data is not a PNG: %v", err)
	}
	if config.Width >= width || config.Height >= height {
		t.Fatalf("picture = %dx%d, want a smaller one", config.Width, config.Height)
	}
	wantRatio := float64(width) / float64(height)
	gotRatio := float64(config.Width) / float64(config.Height)
	if ratioError := gotRatio/wantRatio - 1; ratioError < -0.02 || ratioError > 0.02 {
		t.Fatalf("aspect = %v, want %v", gotRatio, wantRatio)
	}
}

func TestComputerToolWindowInfo(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	if _, err := a.computerTool(context.Background(), "window_info", nil); !errors.Is(err, computer.ErrNoWindow) {
		t.Fatalf("window_info before mirror err = %v", err)
	}
	mirrorComputerTool(t, a, "42")
	ctx := context.Background()

	payload, err := a.computerTool(ctx, "window_info", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := payload["text"].(string)
	for _, want := range []string{
		"id: 42", "pid: 7", "owner: Safari", "name: Docs",
		"bounds: 10,20 1280x720", "on_screen: true", "frame: none",
		"screen_capture: true", "accessibility: true", "post_event: true",
		"status: mirroring Docs",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("window_info %q lacks %q", text, want)
		}
	}

	fake.emit(computerTestFrame(8, 9, 5))
	if _, err := a.computerTool(ctx, "zoom_in", map[string]any{"factor": 2.0}); err != nil {
		t.Fatal(err)
	}
	payload, err = a.computerTool(ctx, "window_info", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, _ = payload["text"].(string)
	for _, want := range []string{
		"frame: 8x9 seq 5", "zoom: 2.00", "pan: 0.000,0.000",
		"visible: 0.250,0.250 0.500x0.500",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("window_info %q lacks %q", text, want)
		}
	}
}

func TestComputerToolInputNeedsMirror(t *testing.T) {
	a, _ := newComputerToolHarness(t)
	ctx := context.Background()
	for op, args := range map[string]map[string]any{
		"window_info": nil,
		"zoom_in":     nil,
		"zoom_out":    nil,
		"move":        {"dx": 0.1, "dy": 0.0},
		"click":       {"x": 0.5, "y": 0.5},
		"type":        {"text": "hi"},
		"keys":        {"keys": "enter"},
		"scroll":      {"delta_y": 0.1},
	} {
		if _, err := a.computerTool(ctx, op, args); !errors.Is(err, computer.ErrNoWindow) {
			t.Fatalf("%s before mirror err = %v, want ErrNoWindow", op, err)
		}
	}
}

func TestComputerToolUnknownOperation(t *testing.T) {
	a, _ := newComputerToolHarness(t)
	if _, err := a.computerTool(context.Background(), "fly", nil); err == nil ||
		!strings.Contains(err.Error(), "unknown computer operation") {
		t.Fatalf("unknown op err = %v", err)
	}
}

func TestComputerManagerIsCreatedOnce(t *testing.T) {
	var created atomic.Int32
	oldFactory := computerBackendFactory
	computerBackendFactory = func() computer.Backend {
		created.Add(1)
		return &fakeComputerBackend{}
	}
	t.Cleanup(func() { computerBackendFactory = oldFactory })
	a := New("")

	const workers = 16
	managers := make(chan *computer.Manager, workers)
	var group sync.WaitGroup
	for i := 0; i < workers; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			managers <- a.computerManager()
		}()
	}
	group.Wait()
	close(managers)

	first := <-managers
	for manager := range managers {
		if manager != first {
			t.Fatal("computerManager returned two different managers")
		}
	}
	if got := created.Load(); got != 1 {
		t.Fatalf("factory was called %d times, want 1", got)
	}
}

func TestComputerToolUnavailableBackend(t *testing.T) {
	oldFactory := computerBackendFactory
	computerBackendFactory = func() computer.Backend { return computer.Unavailable{} }
	t.Cleanup(func() { computerBackendFactory = oldFactory })

	a := New("")
	if _, err := a.computerTool(context.Background(), "list", nil); !errors.Is(err, computer.ErrUnavailable) {
		t.Fatalf("unavailable list err = %v", err)
	}
}

// newComputerToolRequestHarness wires a chat to the fake backend, so the MCP
// request path can run without a window.
func newComputerToolRequestHarness(t *testing.T) (*App, *fakeComputerBackend, *chatState, *computerSession) {
	t.Helper()
	a, fake := newComputerToolHarness(t)
	session := &computerSession{results: make(chan computerResultCall, 1)}
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	c.orch = session
	return a, fake, c, session
}

func TestComputerRequestRunsTheBuiltInToolWithoutHook(t *testing.T) {
	a, _, c, session := newComputerToolRequestHarness(t)
	a.onComputerRequest(c, claude.Message{
		Type:      "computer_request",
		RequestID: 5,
		Op:        "list",
		Args:      json.RawMessage(`{}`),
	})
	select {
	case call := <-session.results:
		if call.requestID != 5 || !call.ok {
			t.Fatalf("answer %+v", call)
		}
		var payload map[string]any
		if err := json.Unmarshal(call.payload, &payload); err != nil {
			t.Fatalf("payload %s: %v", call.payload, err)
		}
		text, _ := payload["text"].(string)
		if !strings.Contains(text, "id=42") {
			t.Fatalf("payload text %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("computer_request was never answered")
	}
}
