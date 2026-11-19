package app

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/computer"
)

type computerClick struct {
	id     uint32
	x, y   float64
	button string
	clicks int
}

type computerScroll struct {
	id           uint32
	x, y, dx, dy float64
}

type computerKey struct {
	id      uint32
	keyCode int
	mods    []string
	text    string
}

type computerType struct {
	id    uint32
	text  string
	enter bool
}

// fakeComputerBackend stands in for the native capture backend, so the
// panel can be driven without a window, a display or permissions.
type fakeComputerBackend struct {
	mu sync.Mutex

	perms   computer.Permissions
	windows []computer.Window

	captureID  uint32
	captureFPS int
	captureMax int
	onFrame    func(computer.Frame)
	stopCalls  int

	focusIDs  []uint32
	clicks    []computerClick
	scrolls   []computerScroll
	types     []string
	typeCalls []computerType
	keys      []computerKey
}

func (f *fakeComputerBackend) Permissions() computer.Permissions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.perms
}

func (f *fakeComputerBackend) RequestScreenCapture() bool { return true }

func (f *fakeComputerBackend) List() ([]computer.Window, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]computer.Window(nil), f.windows...), nil
}

func (f *fakeComputerBackend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(computer.Frame)) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captureID, f.captureFPS, f.captureMax, f.onFrame = windowID, fps, maxWidth, onFrame
	return func() {
		f.mu.Lock()
		f.stopCalls++
		f.mu.Unlock()
	}, nil
}

func (f *fakeComputerBackend) Focus(windowID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.focusIDs = append(f.focusIDs, windowID)
	return nil
}

func (f *fakeComputerBackend) Click(windowID uint32, x, y float64, button string, clicks int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clicks = append(f.clicks, computerClick{id: windowID, x: x, y: y, button: button, clicks: clicks})
	return nil
}

func (f *fakeComputerBackend) Scroll(windowID uint32, x, y, dx, dy float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scrolls = append(f.scrolls, computerScroll{id: windowID, x: x, y: y, dx: dx, dy: dy})
	return nil
}

func (f *fakeComputerBackend) Type(windowID uint32, text string, enter bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.types = append(f.types, text)
	f.typeCalls = append(f.typeCalls, computerType{id: windowID, text: text, enter: enter})
	return nil
}

func (f *fakeComputerBackend) typeInputs() []computerType {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]computerType(nil), f.typeCalls...)
}

func (f *fakeComputerBackend) Key(windowID uint32, keyCode int, mods []string, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, computerKey{id: windowID, keyCode: keyCode, mods: append([]string(nil), mods...), text: text})
	return nil
}

func (f *fakeComputerBackend) emit(frame computer.Frame) {
	f.mu.Lock()
	onFrame := f.onFrame
	f.mu.Unlock()
	if onFrame != nil {
		onFrame(frame)
	}
}

// computerTestFrame returns an NV12 frame of one picture, video black until
// a test fills its planes.
func computerTestFrame(w, h int, seq uint64) computer.Frame {
	cw, ch := (w+1)/2, (h+1)/2
	frame := computer.Frame{
		Y: make([]byte, w*h), UV: make([]byte, 2*cw*ch),
		YStride: w, UVStride: 2 * cw, W: w, H: h, Seq: seq,
	}
	for i := range frame.Y {
		frame.Y[i] = 16
	}
	for i := range frame.UV {
		frame.UV[i] = 128
	}
	return frame
}

func (f *fakeComputerBackend) capture() (id uint32, fps, maxWidth int, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captureID, f.captureFPS, f.captureMax, f.stopCalls
}

func (f *fakeComputerBackend) inputs() ([]computerClick, []computerScroll, []string, []computerKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]computerClick(nil), f.clicks...), append([]computerScroll(nil), f.scrolls...),
		append([]string(nil), f.types...), append([]computerKey(nil), f.keys...)
}

func newComputerPanelHarness(t *testing.T) (*App, *fakeComputerBackend, *[]string) {
	t.Helper()
	fake := &fakeComputerBackend{
		perms: computer.Permissions{ScreenCapture: false, Accessibility: false},
		windows: []computer.Window{
			{ID: 42, PID: 7, Owner: "Safari", Name: "Docs", X: 0, Y: 0, W: 1280, H: 720, OnScreen: true},
			{ID: 43, PID: 8, Owner: "Terminal", Name: "shell", X: 40, Y: 40, W: 800, H: 600, OnScreen: true},
		},
	}
	oldFactory := computerBackendFactory
	computerBackendFactory = func() computer.Backend { return fake }
	t.Cleanup(func() { computerBackendFactory = oldFactory })

	panes := &[]string{}
	oldSettings := computerOpenSettings
	computerOpenSettings = func(pane string) error {
		*panes = append(*panes, pane)
		return nil
	}
	t.Cleanup(func() { computerOpenSettings = oldSettings })

	a := New("")
	a.computer.goAsync = func(fn func()) { fn() }
	a.computer.post = func(fn func()) { fn() }
	a.git.open = true
	a.inspector.tab = inspectorComputer
	a.computerRefresh()
	return a, fake, panes
}

func TestComputerFitRectAndNormalizedPoint(t *testing.T) {
	fit := computerFitRect(400, 300, 1280, 720)
	if fit != (ui.Rect{X: 0, Y: 37.5, W: 400, H: 225}) {
		t.Fatalf("fit = %+v", fit)
	}
	tests := []struct {
		x, y float32
		nx   float64
		ny   float64
		ok   bool
	}{
		{200, 150, 0.5, 0.5, true},
		{0, 37.5, 0, 0, true},
		{399.9, 262.4, 0.99975, 0.99955, true},
		{200, 10, 0, 0, false},  // letterbox above
		{420, 150, 0, 0, false}, // outside right
		{0, 300, 0, 0, false},   // below the picture
	}
	for _, tc := range tests {
		nx, ny, ok := computerNormalizedPoint(fit, tc.x, tc.y)
		if ok != tc.ok {
			t.Fatalf("point (%v, %v) ok = %v, want %v", tc.x, tc.y, ok, tc.ok)
		}
		if !tc.ok {
			continue
		}
		if absFloat(nx-tc.nx) > 1e-5 || absFloat(ny-tc.ny) > 1e-5 {
			t.Fatalf("point (%v, %v) = (%v, %v), want (%v, %v)", tc.x, tc.y, nx, ny, tc.nx, tc.ny)
		}
	}

	// A portrait frame is letterboxed on the sides instead.
	portrait := computerFitRect(400, 300, 720, 1280)
	if portrait.W != 168.75 || portrait.X != 115.625 || portrait.H != 300 {
		t.Fatalf("portrait fit = %+v", portrait)
	}
	if _, _, ok := computerNormalizedPoint(ui.Rect{}, 1, 1); ok {
		t.Fatal("an empty view accepted a point")
	}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestComputerKeyCodesAndModifiers(t *testing.T) {
	for key, want := range map[ui.Key]int{
		ui.KeyEnter: 36, ui.KeyEscape: 53, ui.KeyTab: 48, ui.KeyBackspace: 51,
		ui.KeyDelete: 117, ui.KeyLeft: 123, ui.KeyRight: 124, ui.KeyDown: 125, ui.KeyUp: 126,
	} {
		if got, ok := computerKeyCode(key); !ok || got != want {
			t.Fatalf("key %v = %d, %v; want %d", key, got, ok, want)
		}
	}
	if _, ok := computerKeyCode(ui.KeyA); ok {
		t.Fatal("a printable key was sent as a key code instead of text")
	}
	mods := computerModNames(ui.Ctrl | ui.Alt | ui.Shift | ui.Super)
	want := []string{"control", "option", "shift", "command"}
	if len(mods) != len(want) {
		t.Fatalf("mods = %v", mods)
	}
	for i := range want {
		if mods[i] != want[i] {
			t.Fatalf("mods = %v, want %v", mods, want)
		}
	}
	if got := computerModNames(0); got != nil {
		t.Fatalf("no modifiers = %v", got)
	}
}

func TestComputerPanelSmoke(t *testing.T) {
	a, fake, panes := newComputerPanelHarness(t)
	tt := ui.NewTester(a.View, 1600, 900)

	railTools(t, tt)
	tab, ok := tt.Find("rail tool computer")
	if !ok {
		t.Fatalf("computer tool missing: %v", tt.Texts())
	}
	tt.Move(tab.X+tab.W/2, tab.Y+tab.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("电脑") {
		t.Fatalf("computer tool tooltip missing: %v", tt.Texts())
	}
	// The shown tool folds the card; clicking it again reopens the panel.
	if err := tt.Click("rail tool computer"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("computer window picker"); ok {
		t.Fatalf("clicking the shown tool did not fold the card: %v", tt.Texts())
	}
	if err := tt.Click("rail tool computer"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if _, ok := tt.Find("computer window picker"); !ok {
		t.Fatalf("window picker missing: %v", tt.Texts())
	}
	if got := a.computer.windows; len(got) != 2 {
		t.Fatalf("windows = %+v", got)
	}

	// Choose Safari from the picker; Mirror starts in place.
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 42"); err != nil {
		t.Fatal(err)
	}
	if !a.computer.mirroring {
		t.Fatalf("not mirroring after choosing a window: %+v", &a.computer)
	}
	if id, fps, maxWidth, _ := fake.capture(); id != 42 || fps != 10 || maxWidth != computer.MaxCaptureWidth {
		t.Fatalf("capture = %d, %d fps, max %d", id, fps, maxWidth)
	}
	if !tt.HasText("等待画面") {
		t.Fatalf("waiting state missing: %v", tt.Texts())
	}

	fake.emit(computerTestFrame(8, 8, 1))
	tt.Frame()
	if a.computer.bitmap == nil {
		t.Fatal("the newest frame did not reach a bitmap")
	}
	mirror, ok := tt.Find("computer mirror")
	if !ok {
		t.Fatalf("mirror missing: %v", tt.Texts())
	}

	// A click maps through the letterbox to the captured window.
	tt.ClickAt(mirror.X+mirror.W/2, mirror.Y+mirror.H/2)
	clicks, scrolls, types, keys := fake.inputs()
	if len(clicks) != 1 {
		t.Fatalf("clicks = %+v", clicks)
	}
	if c := clicks[0]; c.id != 42 || c.button != "left" || c.clicks != 1 ||
		absFloat(c.x-0.5) > 1e-6 || absFloat(c.y-0.5) > 1e-6 {
		t.Fatalf("click = %+v", c)
	}

	// Scroll only counts inside the picture, and carries normalized deltas.
	tt.Scroll(mirror.X+mirror.W/2, mirror.Y+mirror.H/2, 20, 10)
	_, scrolls, _, _ = fake.inputs()
	if len(scrolls) != 1 || scrolls[0].id != 42 || scrolls[0].dx <= 0 || scrolls[0].dy <= 0 {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	tt.Scroll(mirror.X+mirror.W/2, mirror.Y+1, 20, 10) // the letterbox
	if _, scrolls, _, _ = fake.inputs(); len(scrolls) != 1 {
		t.Fatalf("letterbox scroll was forwarded: %+v", scrolls)
	}

	// Printable text is typed; Enter and arrows are sent as key codes.
	tt.Type("hi")
	tt.Key(0, ui.KeyEnter)
	_, _, types, keys = fake.inputs()
	if len(types) != 1 || types[0] != "hi" {
		t.Fatalf("types = %v", types)
	}
	if len(keys) != 1 || keys[0].id != 42 || keys[0].keyCode != 36 {
		t.Fatalf("keys = %+v", keys)
	}

	// A missing permission shows a warning that opens its System Settings
	// pane.
	if err := tt.Click("screen recording permission"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("accessibility permission"); err != nil {
		t.Fatal(err)
	}
	if len(*panes) != 2 || (*panes)[0] != "Privacy_ScreenCapture" || (*panes)[1] != "Privacy_Accessibility" {
		t.Fatalf("picked panes = %v", *panes)
	}

	// Stop drops the picture.
	if err := tt.Click("stop computer mirror"); err != nil {
		t.Fatal(err)
	}
	_, _, _, stops := fake.capture()
	if stops != 1 {
		t.Fatalf("stop calls = %d", stops)
	}
	if _, ok := tt.Find("computer mirror"); ok {
		t.Fatal("the mirror stayed after Stop")
	}
	if !tt.HasText("选择一个窗口开始镜像") {
		t.Fatalf("empty state missing: %v", tt.Texts())
	}
}

func TestComputerPickerListsOnlyMeaningfulWindows(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	fake.windows = append(jijmPickerWindows(),
		computer.Window{ID: 9001, PID: 777, Owner: "Emacs", Name: "scratch", X: 100, Y: 50, W: 1000, H: 700},
		computer.Window{ID: 9100, PID: 888, Owner: "CursorUIViewService", X: 0, Y: 0, W: 64, H: 64},
	)
	a.computerRefresh()

	tt := ui.NewTester(a.View, 1600, 900)
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("computer window 124327"); !ok {
		t.Fatalf("the real jijm window is missing: %v", tt.Texts())
	}
	for _, hidden := range []string{"computer window 124328", "computer window 124336", "computer window 9100"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("%s is a helper but the picker lists it", hidden)
		}
	}
	if _, ok := tt.Find("computer window 9001"); !ok {
		t.Fatalf("the off-screen named Emacs window is missing: %v", tt.Texts())
	}
	if !tt.HasText("Emacs · scratch") || !tt.HasText("· 不可见") {
		t.Fatalf("the off-screen label lacks its quiet suffix: %v", tt.Texts())
	}
}

func TestComputerPickerWithoutMeaningfulWindows(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	fake.windows = jijmPickerWindows()[1:]
	a.computerRefresh()

	tt := ui.NewTester(a.View, 1600, 900)
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("没有可镜像的窗口") {
		t.Fatalf("empty picker line missing: %v", tt.Texts())
	}
}

func TestComputerPanelLeavingTheTabStopsTheMirror(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	tt := ui.NewTester(a.View, 1600, 900)
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 42"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("rail files"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorFiles {
		t.Fatalf("tab = %d", a.inspector.tab)
	}
	if _, _, _, stops := fake.capture(); stops != 1 {
		t.Fatalf("leaving the tab left %d stop calls", stops)
	}
	if a.computer.mirroring {
		t.Fatal("leaving the tab kept the panel mirroring")
	}

	railTools(t, tt)
	if err := tt.Click("rail tool computer"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorComputer {
		t.Fatalf("tab = %d", a.inspector.tab)
	}
	if len(a.computer.windows) != 2 {
		t.Fatalf("windows = %+v", a.computer.windows)
	}
}

func TestComputerPanelUnavailable(t *testing.T) {
	oldFactory := computerBackendFactory
	computerBackendFactory = func() computer.Backend { return computer.Unavailable{} }
	t.Cleanup(func() { computerBackendFactory = oldFactory })

	a := New("")
	a.computer.goAsync = func(fn func()) { fn() }
	a.computer.post = func(fn func()) { fn() }
	a.git.open = true
	a.inspector.tab = inspectorComputer
	a.computerRefresh()
	if !a.computer.unavailable {
		t.Fatalf("unavailable = false: %+v", &a.computer)
	}
	tt := ui.NewTester(a.View, 1200, 800)
	if !tt.HasText("电脑控制不可用") {
		t.Fatalf("unavailable state missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("screen recording permission"); ok {
		t.Fatal("an unavailable backend showed permission warnings")
	}
}
