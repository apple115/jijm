package remote

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeComputerBackend is a remote.Backend that also implements
// ComputerBackend. It records the calls the server makes and serves a scripted
// list of frames.
type fakeComputerBackend struct {
	*fakeBackend

	mu sync.Mutex

	windows     []ComputerWindow
	windowsErr  error
	windowsDone int

	watchCalls []computerWatchCall
	watchErr   error
	watchGate  chan struct{}
	unwatches  int

	state ComputerStateResult

	frames     []ComputerFrame
	frameCalls int

	inputLog []string
	clicks   []computerClickCall
	scrolls  []computerScrollCall
	types    []computerTypeCall
	keySets  [][]string

	clickErr  error
	scrollErr error
	typeErr   error
	keysErr   error
}

type computerWatchCall struct {
	windowID uint32
	profile  string
}

type computerClickCall struct {
	x, y   float64
	button string
	clicks int
}

type computerScrollCall struct {
	x, y, dx, dy float64
}

type computerTypeCall struct {
	text  string
	enter bool
}

func newFakeComputerBackend() *fakeComputerBackend {
	return &fakeComputerBackend{
		fakeBackend: newFakeBackend(),
		windows: []ComputerWindow{
			{ID: 1, PID: 10, Owner: "Fixture", Name: "演示窗口", W: 900, H: 600, OnScreen: true},
			{ID: 2, PID: 11, Owner: "Fixture", Name: "测试画面", W: 900, H: 600, OnScreen: true},
		},
		state: ComputerStateResult{
			Permissions: ComputerPermissions{ScreenCapture: true, Accessibility: true, PostEvent: true},
			Status:      "没有镜像窗口",
		},
	}
}

func (b *fakeComputerBackend) ComputerWindows() (ComputerWindowsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.windowsDone++
	if b.windowsErr != nil {
		return ComputerWindowsResult{}, b.windowsErr
	}
	result := ComputerWindowsResult{
		Windows:     append([]ComputerWindow(nil), b.windows...),
		Permissions: b.state.Permissions,
		Status:      b.state.Status,
	}
	if b.state.Mirrored {
		result.Mirrored = b.state.Window
	}
	return result, nil
}

func (b *fakeComputerBackend) ComputerWatch(windowID uint32, profile string) (ComputerStateResult, error) {
	b.mu.Lock()
	b.watchCalls = append(b.watchCalls, computerWatchCall{windowID: windowID, profile: profile})
	err := b.watchErr
	state := b.state
	gate := b.watchGate
	b.mu.Unlock()
	// A gate makes the backend's watch outlive the connection, as a real
	// ScreenCaptureKit start can.
	if gate != nil {
		<-gate
	}
	if err != nil {
		return ComputerStateResult{}, err
	}
	return state, nil
}

func (b *fakeComputerBackend) ComputerUnwatch() {
	b.mu.Lock()
	b.unwatches++
	b.mu.Unlock()
}

func (b *fakeComputerBackend) ComputerState() ComputerStateResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

func (b *fakeComputerBackend) ComputerFrame() (ComputerFrame, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frameCalls++
	if len(b.frames) == 0 {
		return ComputerFrame{}, false
	}
	frame := b.frames[0]
	b.frames = b.frames[1:]
	return frame, true
}

func (b *fakeComputerBackend) ComputerClick(x, y float64, button string, clicks int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputLog = append(b.inputLog, "click")
	b.clicks = append(b.clicks, computerClickCall{x: x, y: y, button: button, clicks: clicks})
	return b.clickErr
}

func (b *fakeComputerBackend) ComputerScroll(x, y, dx, dy float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputLog = append(b.inputLog, "scroll")
	b.scrolls = append(b.scrolls, computerScrollCall{x: x, y: y, dx: dx, dy: dy})
	return b.scrollErr
}

func (b *fakeComputerBackend) ComputerType(text string, enter bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputLog = append(b.inputLog, "type")
	b.types = append(b.types, computerTypeCall{text: text, enter: enter})
	return b.typeErr
}

func (b *fakeComputerBackend) ComputerKeys(keys []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputLog = append(b.inputLog, "keys")
	b.keySets = append(b.keySets, append([]string(nil), keys...))
	return b.keysErr
}

func (b *fakeComputerBackend) setState(state ComputerStateResult) {
	b.mu.Lock()
	b.state = state
	b.mu.Unlock()
}

func (b *fakeComputerBackend) setWatchErr(err error) {
	b.mu.Lock()
	b.watchErr = err
	b.mu.Unlock()
}

func (b *fakeComputerBackend) setWindowsErr(err error) {
	b.mu.Lock()
	b.windowsErr = err
	b.mu.Unlock()
}

func (b *fakeComputerBackend) setFrames(frames ...ComputerFrame) {
	b.mu.Lock()
	b.frames = append([]ComputerFrame(nil), frames...)
	b.mu.Unlock()
}

func (b *fakeComputerBackend) counters() (watches, unwatches, frameCalls int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.watchCalls), b.unwatches, b.frameCalls
}

func (b *fakeComputerBackend) windowsCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowsDone
}

func (b *fakeComputerBackend) calls() (clicks []computerClickCall, scrolls []computerScrollCall,
	types []computerTypeCall, keys [][]string, log []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]computerClickCall(nil), b.clicks...),
		append([]computerScrollCall(nil), b.scrolls...),
		append([]computerTypeCall(nil), b.types...),
		append([][]string(nil), b.keySets...),
		append([]string(nil), b.inputLog...)
}

func newComputerTestServer(t *testing.T, backend Backend) (*Server, Device, []byte) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, device, certPEM
}

func watchComputer(t *testing.T, client *testClient, windowID uint32, profile string) ComputerStateResult {
	t.Helper()
	msg := client.request(t, "computer.watch", map[string]any{"window_id": windowID, "profile": profile})
	if !msg.OK {
		t.Fatalf("computer.watch error = %+v", msg.Error)
	}
	var state ComputerStateResult
	if err := json.Unmarshal(msg.Result, &state); err != nil {
		t.Fatalf("watch result: %v", err)
	}
	return state
}

func serverWatchers(srv *Server) int {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return srv.computerWatchers
}

// binaryComputerFrame is one decoded binary protocol frame.
type binaryComputerFrame struct {
	header  computerFrameHeader
	payload []byte
	raw     []byte
}

// readBinaryComputerFrame reads until a computer.frame binary frame arrives,
// skipping JSON events pushed by the same Publish tick. It returns an error
// when the deadline passes first.
func readBinaryComputerFrame(client *testClient, timeout time.Duration) (binaryComputerFrame, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return binaryComputerFrame{}, errors.New("timed out waiting for computer.frame")
		}
		raw, err := client.readFrame(remaining)
		if err != nil {
			return binaryComputerFrame{}, err
		}
		if len(raw) == 0 || raw[0] != 0 {
			// A JSON event in between; the phone simply ignores it until the
			// next frame.
			continue
		}
		if len(raw) < 5 {
			return binaryComputerFrame{}, errors.New("short binary frame")
		}
		size := int(binary.BigEndian.Uint32(raw[1:5]))
		if size < 0 || 5+size > len(raw) {
			return binaryComputerFrame{}, errors.New("binary header length out of range")
		}
		var envelope struct {
			Event string              `json:"event"`
			Data  computerFrameHeader `json:"data"`
		}
		if err := json.Unmarshal(raw[5:5+size], &envelope); err != nil {
			return binaryComputerFrame{}, err
		}
		if envelope.Event != "computer.frame" {
			continue
		}
		return binaryComputerFrame{header: envelope.Data, payload: raw[5+size:], raw: raw}, nil
	}
}

func expectComputerFrame(t *testing.T, client *testClient, timeout time.Duration) binaryComputerFrame {
	t.Helper()
	frame, err := readBinaryComputerFrame(client, timeout)
	if err != nil {
		t.Fatalf("computer.frame: %v", err)
	}
	return frame
}

func expectNoComputerFrame(t *testing.T, client *testClient, timeout time.Duration) {
	t.Helper()
	if frame, err := readBinaryComputerFrame(client, timeout); err == nil {
		t.Fatalf("unexpected computer.frame seq %d", frame.header.Seq)
	}
}

func TestComputerMethodsUnsupportedWithoutBackend(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	methods := []struct {
		name   string
		params any
	}{
		{"computer.windows", nil},
		{"computer.watch", map[string]any{"window_id": 1}},
		{"computer.unwatch", nil},
		{"computer.click", map[string]any{"x": 0.5, "y": 0.5}},
		{"computer.scroll", map[string]any{"x": 0.5, "y": 0.5, "dx": 0.1, "dy": 0.1}},
		{"computer.type", map[string]any{"text": "hi"}},
		{"computer.keys", map[string]any{"keys": []string{"enter"}}},
	}
	for _, method := range methods {
		t.Run(method.name, func(t *testing.T) {
			msg := client.request(t, method.name, method.params)
			if msg.OK || msg.Error == nil || msg.Error.Code != "unsupported" {
				t.Fatalf("%s = %+v, want unsupported", method.name, msg)
			}
		})
	}
}

func TestComputerWindowsListsAndSignalsMirror(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setState(ComputerStateResult{
		Mirrored: true,
		Window:   &ComputerWindow{ID: 2, Owner: "Fixture", Name: "测试画面", W: 900, H: 600},
		Permissions: ComputerPermissions{
			ScreenCapture: true, Accessibility: true, PostEvent: true,
		},
		Status: "正在镜像 Fixture · 测试画面",
	})
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	msg := client.request(t, "computer.windows", nil)
	if !msg.OK {
		t.Fatalf("computer.windows error = %+v", msg.Error)
	}
	var result ComputerWindowsResult
	if err := json.Unmarshal(msg.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Windows) != 2 || result.Windows[0].ID != 1 || result.Windows[1].Name != "测试画面" {
		t.Fatalf("windows = %+v", result.Windows)
	}
	if !result.Permissions.ScreenCapture || !result.Permissions.Accessibility || !result.Permissions.PostEvent {
		t.Fatalf("permissions = %+v", result.Permissions)
	}
	if result.Mirrored == nil || result.Mirrored.ID != 2 || result.Status == "" {
		t.Fatalf("mirrored = %+v status = %q", result.Mirrored, result.Status)
	}
	if got := backend.windowsCalls(); got != 1 {
		t.Fatalf("backend windows calls = %d, want 1", got)
	}
}

func TestComputerWindowsEmptyListIsNotNull(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.mu.Lock()
	backend.windows = nil
	backend.mu.Unlock()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	msg := client.request(t, "computer.windows", nil)
	if !msg.OK {
		t.Fatalf("computer.windows error = %+v", msg.Error)
	}
	if !strings.Contains(string(msg.Result), `"windows":[]`) {
		t.Fatalf("result = %s, want an empty array", msg.Result)
	}
}

func TestComputerWindowsErrorMapping(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	tests := []struct {
		err  error
		code string
	}{
		{ErrUnsupported, "unsupported"},
		{ErrPermission, "permission"},
		{errors.New("boom"), "internal"},
	}
	for _, test := range tests {
		backend.setWindowsErr(test.err)
		msg := client.request(t, "computer.windows", nil)
		if msg.OK || msg.Error == nil || msg.Error.Code != test.code {
			t.Fatalf("error %v mapped to %+v, want %s", test.err, msg.Error, test.code)
		}
	}
}

func TestComputerWatchValidation(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	tests := []struct {
		name   string
		params any
		code   string
	}{
		{"missing window", map[string]any{"profile": "auto"}, "bad_request"},
		{"zero window", map[string]any{"window_id": 0}, "bad_request"},
		{"unknown profile", map[string]any{"window_id": 1, "profile": "ultra"}, "bad_request"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			msg := client.request(t, "computer.watch", test.params)
			if msg.OK || msg.Error == nil || msg.Error.Code != test.code {
				t.Fatalf("watch = %+v, want %s", msg, test.code)
			}
		})
	}

	errorTests := []struct {
		err  error
		code string
	}{
		{ErrUnknownWindow, "bad_request"},
		{ErrNoWindow, "no_window"},
		{ErrPermission, "permission"},
		{ErrUnsupported, "unsupported"},
	}
	for _, test := range errorTests {
		backend.setWatchErr(test.err)
		msg := client.request(t, "computer.watch", map[string]any{"window_id": 1, "profile": "auto"})
		if msg.OK || msg.Error == nil || msg.Error.Code != test.code {
			t.Fatalf("%v mapped to %+v, want %s", test.err, msg.Error, test.code)
		}
	}

	backend.setWatchErr(nil)
	watchComputer(t, client, 1, "")
	backend.mu.Lock()
	calls := append([]computerWatchCall(nil), backend.watchCalls...)
	backend.mu.Unlock()
	if len(calls) == 0 {
		t.Fatal("backend never saw a watch")
	}
	if last := calls[len(calls)-1]; last.windowID != 1 || last.profile != "auto" {
		t.Fatalf("last watch = %+v, want window 1 with profile auto", last)
	}
	for _, call := range calls {
		if call.profile != "auto" {
			t.Fatalf("backend saw a profile the server did not normalize: %+v", call)
		}
	}
}

func TestComputerWatchRepeatedAndUnwatchIsIdempotent(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	state := watchComputer(t, client, 1, "auto")
	if !state.Watching {
		t.Fatal("watch response does not say Watching")
	}
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers = %d, want 1", got)
	}

	// A repeated watch retunes the same single watcher slot.
	watchComputer(t, client, 1, "sharp")
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers after second watch = %d, want 1", got)
	}

	msg := client.request(t, "computer.unwatch", nil)
	if !msg.OK {
		t.Fatalf("unwatch error = %+v", msg.Error)
	}
	if got := serverWatchers(srv); got != 0 {
		t.Fatalf("watchers after unwatch = %d, want 0", got)
	}
	msg = client.request(t, "computer.unwatch", nil)
	if !msg.OK {
		t.Fatalf("second unwatch error = %+v", msg.Error)
	}
	_, unwatches, _ := backend.counters()
	if unwatches != 1 {
		t.Fatalf("backend unwatch calls = %d, want 1", unwatches)
	}
}

// TestComputerWatchUnwatchWatchResumesFrames is the regression for leaving the
// computer tab and coming back on one connection: the second watch must claim
// the released slot and stream, not be mistaken for a watch that lost a race
// with connection teardown.
func TestComputerWatchUnwatchWatchResumesFrames(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	watchComputer(t, client, 1, "auto")
	if msg := client.request(t, "computer.unwatch", nil); !msg.OK {
		t.Fatalf("unwatch error = %+v", msg.Error)
	}
	_, unwatches, _ := backend.counters()
	if unwatches != 1 {
		t.Fatalf("backend unwatch calls after unwatch = %d, want 1", unwatches)
	}

	backend.setFrames(ComputerFrame{
		Seq: 1, Width: 900, Height: 600, MediaType: ComputerMediaH264,
		Keyframe: true, Data: []byte{1},
	})
	state := watchComputer(t, client, 1, "auto")
	if !state.Watching {
		t.Fatal("second watch response does not say Watching")
	}
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers after second watch = %d, want 1", got)
	}
	// The watch response must not have stopped the backend a second time.
	if _, unwatches, _ := backend.counters(); unwatches != 1 {
		t.Fatalf("backend unwatch calls after second watch = %d, want 1", unwatches)
	}
	srv.Publish()
	if frame := expectComputerFrame(t, client, 5*time.Second); frame.header.Seq != 1 || !frame.header.Keyframe {
		t.Fatalf("frame after second watch = %+v", frame.header)
	}
}

func TestMarkComputerWatcherReclaimsReleasedSlot(t *testing.T) {
	srv := &Server{}
	c := &conn{done: make(chan struct{})}
	if !srv.markComputerWatcher(c) {
		t.Fatal("first watch did not claim a slot")
	}
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers = %d, want 1", got)
	}

	srv.releaseComputerWatcher(c)
	if got := serverWatchers(srv); got != 0 {
		t.Fatalf("watchers after unwatch = %d, want 0", got)
	}
	// The connection is still open, so a later watch takes the slot again.
	if !srv.markComputerWatcher(c) {
		t.Fatal("watch after unwatch was refused")
	}
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers after second watch = %d, want 1", got)
	}
	// A repeated watch reuses the slot instead of counting it twice.
	if !srv.markComputerWatcher(c) {
		t.Fatal("repeated watch was refused")
	}
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers after repeated watch = %d, want 1", got)
	}
}

func TestMarkComputerWatcherRefusesClosedConnection(t *testing.T) {
	srv := &Server{}
	c := &conn{done: make(chan struct{})}
	c.close()
	if srv.markComputerWatcher(c) {
		t.Fatal("closed connection claimed a watcher slot")
	}
	if got := serverWatchers(srv); got != 0 {
		t.Fatalf("watchers = %d, want 0", got)
	}
}

func TestComputerLateWatchAfterCloseDoesNotReviveSlot(t *testing.T) {
	backend := newFakeComputerBackend()
	gate := make(chan struct{})
	backend.mu.Lock()
	backend.watchGate = gate
	backend.mu.Unlock()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// Send the watch without waiting for its response; the backend holds it
	// until the connection is gone.
	client.nextID++
	raw, err := json.Marshal(map[string]any{
		"id": client.nextID, "method": "computer.watch",
		"params": map[string]any{"window_id": 1, "profile": "auto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, raw)
	waitFor(t, 5*time.Second, func() bool {
		watches, _, _ := backend.counters()
		return watches == 1
	})

	client.close()
	waitFor(t, 5*time.Second, func() bool { return srv.Connected() == 0 })
	close(gate)

	// The late watch must not claim a slot, and it stops the backend watch it
	// just started because nobody else is watching.
	waitFor(t, 5*time.Second, func() bool {
		_, unwatches, _ := backend.counters()
		return unwatches == 1
	})
	if got := serverWatchers(srv); got != 0 {
		t.Fatalf("watchers after a late watch = %d, want 0", got)
	}
}

func TestComputerWatchersShareOneStreamAndReleaseLast(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setFrames(ComputerFrame{
		Seq: 1, Width: 900, Height: 600, AtMS: 10,
		MediaType: ComputerMediaH264, Keyframe: true, Data: []byte{0, 0, 0, 2, 0x65, 0x88},
	})
	srv, device, certPEM := newComputerTestServer(t, backend)
	first := dialTestClient(t, srv.Addr().String(), certPEM, device)
	second := dialTestClient(t, srv.Addr().String(), certPEM, device)

	watchComputer(t, first, 1, "auto")
	watchComputer(t, second, 1, "auto")
	if got := serverWatchers(srv); got != 2 {
		t.Fatalf("watchers = %d, want 2", got)
	}
	// Every valid watch reconciles the backend, even when someone is already
	// watching, so a joining phone gets its forced IDR.
	if watches, _, _ := backend.counters(); watches != 2 {
		t.Fatalf("backend watches = %d, want 2", watches)
	}

	srv.Publish()
	firstFrame := expectComputerFrame(t, first, 5*time.Second)
	secondFrame := expectComputerFrame(t, second, 5*time.Second)
	if firstFrame.header.Seq != 1 || secondFrame.header.Seq != 1 {
		t.Fatalf("frames = %+v / %+v, want the same seq", firstFrame.header, secondFrame.header)
	}

	first.request(t, "computer.unwatch", nil)
	if got := serverWatchers(srv); got != 1 {
		t.Fatalf("watchers after first unwatch = %d, want 1", got)
	}
	_, unwatches, _ := backend.counters()
	if unwatches != 0 {
		t.Fatalf("backend unwatch calls = %d, want 0 while a watcher remains", unwatches)
	}

	second.request(t, "computer.unwatch", nil)
	_, unwatches, _ = backend.counters()
	if unwatches != 1 {
		t.Fatalf("backend unwatch calls = %d, want 1", unwatches)
	}
}

func TestComputerConnectionCloseReleasesWatcher(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "auto")

	client.close()
	waitFor(t, 5*time.Second, func() bool { return serverWatchers(srv) == 0 })
	waitFor(t, 5*time.Second, func() bool {
		_, unwatches, _ := backend.counters()
		return unwatches == 1
	})
}

func TestComputerFrameBinaryLayout(t *testing.T) {
	h264 := []byte{
		0x00, 0x00, 0x00, 0x0b, 0x67, 0x42, 0x00, 0x1f, 0x8c, 0x8d, 0x40, 0x50, 0x1e, 0xd0,
		0x0f,
		0x00, 0x00, 0x00, 0x04, 0x68, 0xce, 0x3c, 0x80,
		0x00, 0x00, 0x00, 0x03, 0x65, 0x88, 0x84,
	}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xff, 0xd9}
	backend := newFakeComputerBackend()
	backend.setFrames(
		ComputerFrame{
			Seq: 1, Width: 1000, Height: 660, AtMS: 1700000000000,
			MediaType: ComputerMediaH264, Keyframe: true, Data: h264,
		},
		ComputerFrame{
			Seq: 2, Width: 720, Height: 480, AtMS: 1700000000123,
			MediaType: ComputerMediaJPEG, Keyframe: false, Data: jpeg,
		},
	)
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "sharp")

	srv.Publish()
	first := expectComputerFrame(t, client, 5*time.Second)
	srv.Publish()
	second := expectComputerFrame(t, client, 5*time.Second)

	for _, test := range []struct {
		frame binaryComputerFrame
		want  ComputerFrame
	}{
		{first, ComputerFrame{Seq: 1, Width: 1000, Height: 660, AtMS: 1700000000000, MediaType: ComputerMediaH264, Keyframe: true, Data: h264}},
		{second, ComputerFrame{Seq: 2, Width: 720, Height: 480, AtMS: 1700000000123, MediaType: ComputerMediaJPEG, Keyframe: false, Data: jpeg}},
	} {
		if test.frame.raw[0] != 0 {
			t.Fatalf("frame marker = %#x, want 0", test.frame.raw[0])
		}
		headerLength := int(binary.BigEndian.Uint32(test.frame.raw[1:5]))
		if want := len(test.frame.raw) - 5 - len(test.want.Data); headerLength != want {
			t.Fatalf("header length = %d, want %d", headerLength, want)
		}
		if !bytes.Equal(test.frame.payload, test.want.Data) {
			t.Fatalf("payload = %x, want %x", test.frame.payload, test.want.Data)
		}
		header := test.frame.header
		if header.Seq != test.want.Seq || header.Width != test.want.Width || header.Height != test.want.Height ||
			header.AtMS != test.want.AtMS || header.MediaType != test.want.MediaType || header.Keyframe != test.want.Keyframe {
			t.Fatalf("header = %+v, want %+v", header, test.want)
		}
	}
	if drops := srv.ComputerFrameDrops(); drops != 0 {
		t.Fatalf("frame drops = %d, want 0", drops)
	}
}

func TestComputerWatcherWaitsForKeyframe(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setFrames(
		ComputerFrame{Seq: 1, Width: 900, Height: 600, MediaType: ComputerMediaH264, Data: []byte{1}},
		ComputerFrame{Seq: 2, Width: 900, Height: 600, MediaType: ComputerMediaH264, Keyframe: true, Data: []byte{2}},
		ComputerFrame{Seq: 3, Width: 900, Height: 600, MediaType: ComputerMediaH264, Data: []byte{3}},
		ComputerFrame{Seq: 4, Width: 900, Height: 600, MediaType: ComputerMediaH264, Keyframe: true, Data: []byte{4}},
	)
	srv, device, certPEM := newComputerTestServer(t, backend)
	first := dialTestClient(t, srv.Addr().String(), certPEM, device)

	watchComputer(t, first, 1, "auto")
	srv.Publish() // P-frame: the new watcher must not start on it.
	expectNoComputerFrame(t, first, 250*time.Millisecond)
	srv.Publish() // IDR: decoding can start.
	if frame := expectComputerFrame(t, first, 5*time.Second); frame.header.Seq != 2 || !frame.header.Keyframe {
		t.Fatalf("first frame = %+v, want keyframe seq 2", frame.header)
	}

	// A second watcher joins mid-GOP. It skips seq 3 while the first watcher
	// receives it, then starts on the next IDR.
	second := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, second, 1, "auto")
	srv.Publish()
	if frame := expectComputerFrame(t, first, 5*time.Second); frame.header.Seq != 3 {
		t.Fatalf("existing watcher frame = %+v, want seq 3", frame.header)
	}
	expectNoComputerFrame(t, second, 250*time.Millisecond)

	srv.Publish()
	if frame := expectComputerFrame(t, second, 5*time.Second); frame.header.Seq != 4 || !frame.header.Keyframe {
		t.Fatalf("joining watcher frame = %+v, want keyframe seq 4", frame.header)
	}
}

func TestComputerWatcherStartsOnJPEG(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setFrames(ComputerFrame{
		Seq: 1, Width: 900, Height: 600, MediaType: ComputerMediaJPEG,
		Keyframe: false, Data: []byte{0xff, 0xd8, 0xff, 0xd9},
	})
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "auto")

	// Every JPEG is a complete picture, so a new watcher may start on one
	// even though its keyframe flag is false.
	srv.Publish()
	frame := expectComputerFrame(t, client, 5*time.Second)
	if frame.header.Seq != 1 || frame.header.MediaType != ComputerMediaJPEG || frame.header.Keyframe {
		t.Fatalf("frame = %+v", frame.header)
	}
}

func TestComputerOversizeFrameIsDropped(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setFrames(ComputerFrame{
		Seq: 1, Width: 900, Height: 600, MediaType: ComputerMediaJPEG, Keyframe: true,
		Data: make([]byte, MaxComputerFrameBytes+1),
	})
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "auto")

	srv.Publish()
	if drops := srv.ComputerFrameDrops(); drops != 1 {
		t.Fatalf("frame drops = %d, want 1", drops)
	}
	expectNoComputerFrame(t, client, 250*time.Millisecond)
	_, _, frameCalls := backend.counters()
	if frameCalls != 1 {
		t.Fatalf("ComputerFrame calls = %d, want 1", frameCalls)
	}
}

func TestPublishComputerFramesWaitsForEveryWatcher(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setFrames(ComputerFrame{
		Seq: 1, Width: 900, Height: 600, MediaType: ComputerMediaH264, Keyframe: true, Data: []byte{1},
	})
	srv := &Server{}
	roomy, _ := newUnitComputerConn(t, srv)
	full, _ := newUnitComputerConn(t, srv)
	for i := 0; i < computerQueueLimit; i++ {
		full.queue <- []byte("held")
	}

	// One backed-up watcher holds the frame for everyone; the backend is not
	// even asked for it.
	srv.publishComputerFrames([]*conn{roomy, full}, backend)
	if _, _, calls := backend.counters(); calls != 0 {
		t.Fatalf("ComputerFrame calls = %d, want 0", calls)
	}

	// Drain the queue and the same tick delivers to both watchers.
	for i := 0; i < computerQueueLimit; i++ {
		<-full.queue
	}
	srv.publishComputerFrames([]*conn{roomy, full}, backend)
	if _, _, calls := backend.counters(); calls != 1 {
		t.Fatalf("ComputerFrame calls = %d, want 1", calls)
	}
	for _, c := range []*conn{roomy, full} {
		if len(c.queue) != 1 {
			t.Fatalf("queued frames = %d, want 1", len(c.queue))
		}
	}
}

func newUnitComputerConn(t *testing.T, srv *Server) (*conn, *FrameCodec) {
	t.Helper()
	codec := NewFrameCodec(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	c := &conn{
		srv:            srv,
		done:           make(chan struct{}),
		queue:          make(chan []byte, 256),
		computerInputs: make(chan computerInput, computerInputQueueSize),
	}
	c.codec = codec
	c.mu.Lock()
	c.computerWatched = true
	c.mu.Unlock()
	return c, codec
}

func TestComputerStatePushedOnlyOnChange(t *testing.T) {
	backend := newFakeComputerBackend()
	backend.setState(ComputerStateResult{
		Permissions: ComputerPermissions{ScreenCapture: true, Accessibility: true, PostEvent: true},
		Status:      "没有镜像窗口",
	})
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// Flush the handshake resync and the initial list pushes, then consume
	// them while the watch request waits for its response.
	srv.Publish()
	watchComputer(t, client, 1, "auto")
	if msg, err := readMaybeMessage(client, 200*time.Millisecond); err == nil && msg.Event == "computer.state" {
		t.Fatalf("watch response was followed by a duplicate state event: %+v", msg)
	}

	// A real change is pushed with this connection's Watching flag.
	backend.setState(ComputerStateResult{
		Mirrored: true,
		Window:   &ComputerWindow{ID: 1, Owner: "Fixture", Name: "演示窗口", W: 900, H: 600},
		Permissions: ComputerPermissions{
			ScreenCapture: true, Accessibility: true, PostEvent: true,
		},
		Status: "正在镜像 Fixture · 演示窗口；已点击 0.500, 0.500",
	})
	srv.Publish()
	data := client.readEvent(t, "computer.state", 5*time.Second)
	var state ComputerStateResult
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Watching || !state.Mirrored || state.Window == nil || state.Window.ID != 1 {
		t.Fatalf("state = %+v", state)
	}
	if !strings.Contains(state.Status, "已点击") {
		t.Fatalf("status = %q", state.Status)
	}

	// An unchanged state is not repeated.
	srv.Publish()
	if msg, err := readMaybeMessage(client, 200*time.Millisecond); err == nil && msg.Event == "computer.state" {
		t.Fatalf("unchanged state was pushed again: %+v", msg)
	}
}

func readMaybeMessage(client *testClient, timeout time.Duration) (serverMessage, error) {
	raw, err := client.readFrame(timeout)
	if err != nil {
		return serverMessage{}, err
	}
	var msg serverMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return serverMessage{}, err
	}
	return msg, nil
}

func TestComputerInputValidationAndOrder(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "auto")

	bad := []struct {
		name   string
		params any
	}{
		{"click missing point", map[string]any{"x": 0.5}},
		{"click outside", map[string]any{"x": 1.5, "y": 0.5}},
		{"click NaN", map[string]any{"x": "NaN", "y": 0.5}},
		{"click bad button", map[string]any{"x": 0.5, "y": 0.5, "button": "middle"}},
		{"click three clicks", map[string]any{"x": 0.5, "y": 0.5, "clicks": 3}},
		{"scroll missing delta", map[string]any{"x": 0.5, "y": 0.5, "dx": 0.1}},
		{"scroll delta outside", map[string]any{"x": 0.5, "y": 0.5, "dx": 1.5, "dy": 0}},
		{"type too long", map[string]any{"text": strings.Repeat("x", MaxComputerTypeBytes+1)}},
		{"keys empty", map[string]any{"keys": []string{}}},
		{"keys too many", map[string]any{"keys": []string{"enter", "enter", "enter", "enter", "enter", "enter", "enter", "enter", "enter"}}},
		{"keys unknown", map[string]any{"keys": []string{"not-a-key"}}},
	}
	for _, test := range bad {
		t.Run(test.name, func(t *testing.T) {
			msg := client.request(t, "computer."+strings.SplitN(test.name, " ", 2)[0], test.params)
			if msg.OK || msg.Error == nil || msg.Error.Code != "bad_request" {
				t.Fatalf("request = %+v, want bad_request", msg)
			}
		})
	}
	if clicks, scrolls, types, keys, log := backend.calls(); len(clicks)+len(scrolls)+len(types)+len(keys)+len(log) != 0 {
		t.Fatalf("invalid inputs reached the backend: clicks=%v scrolls=%v types=%v keys=%v", clicks, scrolls, types, keys)
	}

	good := []struct {
		method string
		params any
	}{
		{"computer.click", map[string]any{"x": 0.25, "y": 0.75}},
		{"computer.click", map[string]any{"x": 0.5, "y": 0.5, "button": "right", "clicks": 2}},
		{"computer.scroll", map[string]any{"x": 0.4, "y": 0.6, "dx": -0.25, "dy": 0.5}},
		{"computer.type", map[string]any{"text": "你好", "enter": true}},
		{"computer.keys", map[string]any{"keys": []string{"cmd+c", "enter"}}},
	}
	for _, test := range good {
		msg := client.request(t, test.method, test.params)
		if !msg.OK {
			t.Fatalf("%s %v error = %+v", test.method, test.params, msg.Error)
		}
	}

	clicks, scrolls, types, keys, log := backend.calls()
	if want := []string{"click", "click", "scroll", "type", "keys"}; !equalStrings(log, want) {
		t.Fatalf("input order = %v, want %v", log, want)
	}
	if len(clicks) != 2 {
		t.Fatalf("clicks = %+v", clicks)
	}
	if clicks[0] != (computerClickCall{x: 0.25, y: 0.75, button: "left", clicks: 1}) {
		t.Fatalf("default click = %+v", clicks[0])
	}
	if clicks[1] != (computerClickCall{x: 0.5, y: 0.5, button: "right", clicks: 2}) {
		t.Fatalf("right click = %+v", clicks[1])
	}
	if len(scrolls) != 1 || scrolls[0] != (computerScrollCall{x: 0.4, y: 0.6, dx: -0.25, dy: 0.5}) {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	if len(types) != 1 || types[0] != (computerTypeCall{text: "你好", enter: true}) {
		t.Fatalf("types = %+v", types)
	}
	if len(keys) != 1 || !equalStrings(keys[0], []string{"cmd+c", "enter"}) {
		t.Fatalf("keys = %+v", keys)
	}
}

func TestComputerInputErrorsMapToProtocolCodes(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device, certPEM := newComputerTestServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	watchComputer(t, client, 1, "auto")

	tests := []struct {
		err  error
		code string
	}{
		{ErrNoWindow, "no_window"},
		{ErrPermission, "permission"},
		{ErrUnknownWindow, "bad_request"},
		{errors.New("boom"), "internal"},
	}
	for _, test := range tests {
		backend.mu.Lock()
		backend.clickErr = test.err
		backend.mu.Unlock()
		msg := client.request(t, "computer.click", map[string]any{"x": 0.5, "y": 0.5})
		if msg.OK || msg.Error == nil || msg.Error.Code != test.code {
			t.Fatalf("%v mapped to %+v, want %s", test.err, msg.Error, test.code)
		}
	}
}

func TestComputerInputQueueBusy(t *testing.T) {
	c, codec := newUnitComputerConn(t, &Server{})
	// One slot makes the second input the one that finds the queue full.
	c.computerInputs = make(chan computerInput, 1)
	if len(c.computerInputs) != 0 {
		t.Fatalf("input queue not empty")
	}
	c.enqueueComputerInput(1, func() error { return nil })
	c.enqueueComputerInput(2, func() error { return nil })

	raw := <-c.queue
	plain, err := codec.Open(DirectionS2C, raw)
	if err != nil {
		t.Fatal(err)
	}
	var msg serverMessage
	if err := json.Unmarshal(plain, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.ID != 2 || msg.OK || msg.Error == nil || msg.Error.Code != "busy" {
		t.Fatalf("response = %+v, want busy for id 2", msg)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// newComputerStreamServer builds an unbound server with a computer backend so
// ServeStream (the relay path) can be driven by an in-memory client.
func newComputerStreamServer(t *testing.T, cfg Config, backend *fakeComputerBackend) (*Server, Device) {
	t.Helper()
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = DefaultPort
	cfg.Devices = []Device{device}
	srv := New(cfg, backend, func(fn func()) { fn() })
	t.Cleanup(srv.Stop)
	return srv, device
}

// TestRelayComputerWatchRequiresOptIn is spec §12.5: computer mirroring is
// off by default on relayed connections and only a setting turns it on.
func TestRelayComputerWatchRequiresOptIn(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device := newComputerStreamServer(t, Config{}, backend)
	client, _ := dialStream(t, srv, device, randomNonce())

	resp := client.request("computer.watch", map[string]any{"window_id": 1, "profile": "auto"})
	if resp.OK {
		t.Fatal("computer.watch succeeded over relay with the opt-in off")
	}
	if resp.Error == nil || resp.Error.Code != "relay_computer_off" {
		t.Fatalf("error = %+v, want relay_computer_off", resp.Error)
	}
	backend.mu.Lock()
	calls := len(backend.watchCalls)
	backend.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend watch calls = %d, want 0 before the opt-in", calls)
	}

	srv.SetRelayComputerAllowed(true)
	resp = client.request("computer.watch", map[string]any{"window_id": 1, "profile": "auto"})
	if !resp.OK {
		t.Fatalf("watch after opt-in failed: %+v", resp.Error)
	}
}

// TestRelayComputerOptOutReleasesWatcher turns the setting off while a
// relayed phone is watching: the slot is handed back so the encoder stops.
func TestRelayComputerOptOutReleasesWatcher(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, device := newComputerStreamServer(t, Config{AllowComputerOverRelay: true}, backend)
	client, _ := dialStream(t, srv, device, randomNonce())

	resp := client.request("computer.watch", map[string]any{"window_id": 1, "profile": "auto"})
	if !resp.OK {
		t.Fatalf("watch with opt-in failed: %+v", resp.Error)
	}

	srv.SetRelayComputerAllowed(false)
	waitFor(t, 2*time.Second, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.computerWatchers == 0
	})
	backend.mu.Lock()
	unwatches := backend.unwatches
	backend.mu.Unlock()
	if unwatches != 1 {
		t.Fatalf("backend unwatches = %d, want 1", unwatches)
	}
}

// TestRelayComputerFramesSkippedWhenDisallowed covers the narrow window where
// a watch finishes after the setting was turned off: no frame may be taken.
func TestRelayComputerFramesSkippedWhenDisallowed(t *testing.T) {
	backend := newFakeComputerBackend()
	srv, _ := newComputerStreamServer(t, Config{}, backend)
	c := srv.newConn(nil, "relay", nil, true)
	c.computerWatched = true

	srv.publishComputerFrames([]*conn{c}, backend)
	backend.mu.Lock()
	calls := backend.frameCalls
	backend.mu.Unlock()
	if calls != 0 {
		t.Fatalf("frame calls = %d with relay computer off, want 0", calls)
	}

	srv.SetRelayComputerAllowed(true)
	srv.publishComputerFrames([]*conn{c}, backend)
	backend.mu.Lock()
	calls = backend.frameCalls
	backend.mu.Unlock()
	if calls != 1 {
		t.Fatalf("frame calls = %d with relay computer on, want 1", calls)
	}
}
