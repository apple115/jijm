package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// remoteComputerTestBackend answers the host's computer RPCs with fixed
// windows and a frame source a test drives, and records every request. It
// embeds the live-link backend so the pairing, chat projection and sync
// methods keep working; the embedded remote.Backend is nil, so an unexpected
// method would panic rather than silently pass.
type remoteComputerTestBackend struct {
	*remoteHostTestBackend

	mu      sync.Mutex
	perms   remote.ComputerPermissions
	status  string
	windows []remote.ComputerWindow

	windowsCalls int
	watches      []remoteComputerTestWatch
	unwatches    int
	frames       []remote.ComputerFrame

	clicks  []remoteComputerTestClick
	scrolls []remoteComputerTestScroll
	types   []remoteComputerTestType
	keys    [][]string
}

type remoteComputerTestWatch struct {
	windowID uint32
	profile  string
}

type remoteComputerTestClick struct {
	x, y   float64
	button string
	clicks int
}

type remoteComputerTestScroll struct {
	x, y, dx, dy float64
}

type remoteComputerTestType struct {
	text  string
	enter bool
}

// GitStatus and FilesList answer the host panels the frame lifecycle also
// drives while the Computer tab is drawn. The Computer tests never inspect
// them, but the catch-all backend below is nil, so an un-answered call would
// panic instead of reading as an empty host projection.
func (b *remoteComputerTestBackend) GitStatus(string, int) (remote.GitStatusResult, error) {
	return remote.GitStatusResult{}, nil
}

func (b *remoteComputerTestBackend) FilesList(string, string) (remote.FilesListResult, error) {
	return remote.FilesListResult{}, nil
}

func newRemoteComputerTestBackend(svc *localDocsService) *remoteComputerTestBackend {
	return &remoteComputerTestBackend{
		remoteHostTestBackend: newRemoteHostTestBackend(svc),
		perms: remote.ComputerPermissions{
			ScreenCapture: true, Accessibility: true, PostEvent: true,
		},
		status: "可以捕获窗口",
		windows: []remote.ComputerWindow{
			{ID: 21, PID: 210, Owner: "Studio Host", Name: "设计稿", W: 900, H: 600, OnScreen: true},
			{ID: 22, PID: 220, Owner: "Studio Host", Name: "终端", W: 800, H: 500, OnScreen: true},
		},
	}
}

func (b *remoteComputerTestBackend) ComputerWindows() (remote.ComputerWindowsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.windowsCalls++
	result := remote.ComputerWindowsResult{
		Windows:     append([]remote.ComputerWindow(nil), b.windows...),
		Permissions: b.perms,
		Status:      b.status,
	}
	for i := range b.windows {
		window := b.windows[i]
		if b.mirroredIDLocked() == window.ID {
			result.Mirrored = &window
			break
		}
	}
	return result, nil
}

func (b *remoteComputerTestBackend) ComputerWatch(windowID uint32, profile string) (remote.ComputerStateResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.watches = append(b.watches, remoteComputerTestWatch{windowID: windowID, profile: profile})
	var window *remote.ComputerWindow
	for i := range b.windows {
		if b.windows[i].ID == windowID {
			candidate := b.windows[i]
			window = &candidate
			break
		}
	}
	return remote.ComputerStateResult{
		Mirrored:    window != nil,
		Window:      window,
		Permissions: b.perms,
		Status:      b.status,
	}, nil
}

func (b *remoteComputerTestBackend) ComputerUnwatch() {
	b.mu.Lock()
	b.unwatches++
	b.mu.Unlock()
}

func (b *remoteComputerTestBackend) ComputerState() remote.ComputerStateResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return remote.ComputerStateResult{
		Mirrored:    b.mirroredIDLocked() != 0,
		Permissions: b.perms,
		Status:      b.status,
	}
}

// mirroredIDLocked names the window the fake host is capturing, which is the
// last one it was asked to watch.
func (b *remoteComputerTestBackend) mirroredIDLocked() uint32 {
	if len(b.watches) == 0 {
		return 0
	}
	return b.watches[len(b.watches)-1].windowID
}

func (b *remoteComputerTestBackend) ComputerFrame() (remote.ComputerFrame, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.frames) == 0 {
		return remote.ComputerFrame{}, false
	}
	frame := b.frames[0]
	b.frames = b.frames[1:]
	return frame, true
}

func (b *remoteComputerTestBackend) ComputerClick(x, y float64, button string, clicks int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clicks = append(b.clicks, remoteComputerTestClick{x: x, y: y, button: button, clicks: clicks})
	return nil
}

func (b *remoteComputerTestBackend) ComputerScroll(x, y, dx, dy float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scrolls = append(b.scrolls, remoteComputerTestScroll{x: x, y: y, dx: dx, dy: dy})
	return nil
}

func (b *remoteComputerTestBackend) ComputerType(text string, enter bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.types = append(b.types, remoteComputerTestType{text: text, enter: enter})
	return nil
}

func (b *remoteComputerTestBackend) ComputerKeys(keys []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keys = append(b.keys, append([]string(nil), keys...))
	return nil
}

func (b *remoteComputerTestBackend) setFrames(frames ...remote.ComputerFrame) {
	b.mu.Lock()
	b.frames = append([]remote.ComputerFrame(nil), frames...)
	b.mu.Unlock()
}

func (b *remoteComputerTestBackend) windowsCallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowsCalls
}

func (b *remoteComputerTestBackend) watchCalls() []remoteComputerTestWatch {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remoteComputerTestWatch(nil), b.watches...)
}

func (b *remoteComputerTestBackend) unwatchCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unwatches
}

func (b *remoteComputerTestBackend) inputs() ([]remoteComputerTestClick,
	[]remoteComputerTestScroll, []remoteComputerTestType, [][]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([][]string, len(b.keys))
	for i, set := range b.keys {
		keys[i] = append([]string(nil), set...)
	}
	return append([]remoteComputerTestClick(nil), b.clicks...),
		append([]remoteComputerTestScroll(nil), b.scrolls...),
		append([]remoteComputerTestType(nil), b.types...),
		keys
}

// remoteComputerTestFixture is the desktop client of the remote Computer
// tests: a loopback host whose windows and frames the fake backend serves,
// and an active chat bound to that host.
type remoteComputerTestFixture struct {
	t         *testing.T
	app       *App
	ui        *testUILoop
	manager   *remoteHostManager
	server    *remote.Server
	backend   *remoteComputerTestBackend
	hostSvc   *localDocsService
	clientSvc *localDocsService
	chatID    string
	cancel    context.CancelFunc
}

func newRemoteComputerTestFixture(t *testing.T) *remoteComputerTestFixture {
	t.Helper()
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	backend := newRemoteComputerTestBackend(hostSvc)
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		reconcileEvery: time.Hour,
		dialTimeout:    250 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		mgr.stop()
		t.Fatalf("addHost: %v", err)
	}

	const chatID = "abcdef21"
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{
		ID: chatID, Title: "remote", ProjectID: remotePanelProjectID,
		HostID: hostSvc.DeviceID(), Host: "studio",
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	// The panel is drawn directly in these tests, but the tab selection is
	// what the leave/close hooks key off, so keep it where a person would
	// have it while looking at the Computer tab.
	a.git.open = true
	a.inspector.tab = inspectorComputer

	f := &remoteComputerTestFixture{
		t: t, app: a, ui: loop, manager: mgr, server: srv, backend: backend,
		hostSvc: hostSvc, clientSvc: clientSvc, chatID: chatID, cancel: cancel,
	}
	t.Cleanup(func() {
		f.ui.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f
}

// online opens the live link for the fixture's chat and waits for it.
func (f *remoteComputerTestFixture) online() *remoteChatLink {
	f.t.Helper()
	f.backend.setChatSnapshot(remote.ChatSnapshot{})
	f.do(func() { f.app.syncRemoteChatLink() })
	var online *remoteChatLink
	waitFor(f.t, "the remote chat link to come online", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		f.do(func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
			}
		})
		if l != nil && state == remoteChatOnline {
			online = l
			return true
		}
		return false
	})
	return online
}

func (f *remoteComputerTestFixture) do(fn func()) {
	f.t.Helper()
	f.ui.do(f.t, fn)
}

// newViewer draws the remote Computer tab through the real UI view and runs
// every frame on the fixture's UI loop, so panel state stays UI-thread owned.
func (f *remoteComputerTestFixture) newViewer() *ui.Tester {
	f.t.Helper()
	var tt *ui.Tester
	f.do(func() {
		tt = ui.NewTester(func(c *ui.Context) { f.app.remoteComputerPanelView(c) }, 900, 700)
	})
	return tt
}

func (f *remoteComputerTestFixture) frame(tt *ui.Tester) {
	f.t.Helper()
	f.do(tt.Frame)
}

func (f *remoteComputerTestFixture) click(tt *ui.Tester, label string) {
	f.t.Helper()
	var err error
	f.do(func() { err = tt.Click(label) })
	if err != nil {
		f.t.Fatalf("click %q: %v", label, err)
	}
}

func (f *remoteComputerTestFixture) hasText(tt *ui.Tester, text string) bool {
	f.t.Helper()
	var found bool
	f.do(func() { found = tt.HasText(text) })
	return found
}

// watchFirstWindow opens the picker, checks the host's window names are in
// it, and chooses the first window.
func (f *remoteComputerTestFixture) watchFirstWindow(tt *ui.Tester) {
	f.t.Helper()
	waitFor(f.t, "computer.windows", 10*time.Second, func() bool {
		return f.backend.windowsCallCount() >= 1
	})
	// The server counts the request before the reply reaches the panel; wait
	// for the applied list so the picker draws the host's window names.
	waitFor(f.t, "the applied window list", 10*time.Second, func() bool {
		var listed int
		f.do(func() { listed = len(f.app.computer.remote.windows) })
		return listed > 0
	})
	f.click(tt, "remote computer window picker")
	if !f.hasText(tt, "Studio Host · 设计稿") || !f.hasText(tt, "Studio Host · 终端") {
		f.t.Fatal("the host's window names are not in the picker")
	}
	f.click(tt, "remote computer window 21")
	waitFor(f.t, "computer.watch", 10*time.Second, func() bool {
		return len(f.backend.watchCalls()) >= 1
	})
	waitFor(f.t, "the computer watch reply", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})
}

func (f *remoteComputerTestFixture) waitPicture(seq uint64, w, h int) {
	f.t.Helper()
	waitFor(f.t, "the remote picture", 10*time.Second, func() bool {
		var gotSeq uint64
		var gotW, gotH int
		f.do(func() {
			st := &f.app.computer.remote
			gotSeq, gotW, gotH = st.pictureSeq, st.frameW, st.frameH
		})
		return gotSeq == seq && gotW == w && gotH == h
	})
}

func (f *remoteComputerTestFixture) state() remoteComputerState {
	var st remoteComputerState
	f.do(func() { st = f.app.computer.remote })
	return st
}

// payloadFrame builds one computer.frame event as the link's fan-out
// delivers it: the JSON header in Data and the encoded bytes in Binary.
func payloadFrame(t *testing.T, seq uint64, w, h int, media string, keyframe bool, payload []byte) remote.Event {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"seq": seq, "width": w, "height": h, "at_ms": time.Now().UnixMilli(),
		"media_type": media, "keyframe": keyframe,
	})
	if err != nil {
		t.Fatalf("marshal frame header: %v", err)
	}
	return remote.Event{Name: "computer.frame", Data: data, Binary: payload}
}

func (f *remoteComputerTestFixture) injectFrame(l *remoteChatLink, ev remote.Event) {
	f.t.Helper()
	f.do(func() { l.handleEvent(l.gen, ev) })
}

// remoteComputerJPEG encodes one solid picture as a complete JPEG frame.
func remoteComputerJPEG(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = shade
		img.Pix[i+1] = shade
		img.Pix[i+2] = shade
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// fakeRemoteComputerDecoder records the payloads and seqs it sees. Until a
// keyframe payload ("K") arrives it answers ErrH264NoKeyframe, exactly like
// native.H264Decoder before its first IDR.
type fakeRemoteComputerDecoder struct {
	mu       sync.Mutex
	seqs     []uint64
	payloads [][]byte
	closed   bool
	// gate holds every Decode until closed, and entered receives each seq as
	// the decoder starts it, so a test can keep the decoder one frame behind
	// the pump on purpose.
	gate    chan struct{}
	entered chan uint64
	// acceptDeltas makes a P-frame decode successfully instead of waiting for
	// a keyframe, so a contiguous run can be asserted without a real IDR.
	acceptDeltas bool
}

func (d *fakeRemoteComputerDecoder) Decode(payload []byte, seq uint64) (remoteComputerPicture, error) {
	d.mu.Lock()
	d.seqs = append(d.seqs, seq)
	d.payloads = append(d.payloads, append([]byte(nil), payload...))
	gate, entered, acceptDeltas := d.gate, d.entered, d.acceptDeltas
	d.mu.Unlock()
	if entered != nil {
		select {
		case entered <- seq:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if len(payload) == 0 || (payload[0] != 'K' && !acceptDeltas) {
		return remoteComputerPicture{}, errRemoteComputerNoKeyframe
	}
	cw, ch := 10, 5
	y := make([]byte, 20*10)
	uv := make([]byte, 2*cw*ch)
	for i := range y {
		y[i] = 16
	}
	for i := range uv {
		uv[i] = 128
	}
	return remoteComputerPicture{Y: y, UV: uv, YStride: 20, UVStride: 2 * cw, W: 20, H: 10, Seq: seq}, nil
}

func (d *fakeRemoteComputerDecoder) Close() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
}

func (d *fakeRemoteComputerDecoder) decodeCalls() ([]uint64, [][]byte, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	payloads := make([][]byte, len(d.payloads))
	for i, payload := range d.payloads {
		payloads[i] = append([]byte(nil), payload...)
	}
	return append([]uint64(nil), d.seqs...), payloads, d.closed
}

// TestRemoteComputerListsWindowsWatchesAndShowsJPEGFrame is the live
// contract: drawing the tab on an online remote chat lists the host's
// windows, choosing one watches it, and a pushed JPEG becomes the picture.
func TestRemoteComputerListsWindowsWatchesAndShowsJPEGFrame(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)

	f.watchFirstWindow(tt)
	calls := f.backend.watchCalls()
	if len(calls) != 1 || calls[0].windowID != 21 || calls[0].profile != "auto" {
		t.Fatalf("computer.watch = %+v, want window 21 with profile auto", calls)
	}
	if got := f.backend.windowsCallCount(); got != 1 {
		t.Fatalf("computer.windows calls = %d, want one per open", got)
	}

	jpeg := remoteComputerJPEG(t, 64, 48, 90)
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 3, Width: 64, Height: 48, AtMS: 1,
		MediaType: remote.ComputerMediaJPEG, Data: jpeg,
	})
	f.server.Publish()
	f.waitPicture(3, 64, 48)

	st := f.state()
	if st.bitmap == nil {
		t.Fatal("the JPEG frame did not reach a bitmap")
	}
	if st.wantID != 21 || !st.watching || st.err != "" {
		t.Fatalf("panel state = %+v", &st)
	}
	f.frame(tt)
	if _, ok := f.find(tt, "remote computer mirror"); !ok {
		t.Fatalf("the mirror is missing: %v", f.texts(tt))
	}
	if !f.hasText(tt, "实时") {
		t.Fatalf("a live picture has no live badge: %v", f.texts(tt))
	}
}

func (f *remoteComputerTestFixture) focused(tt *ui.Tester, label string) bool {
	f.t.Helper()
	var focused bool
	f.do(func() { focused = tt.Focused(label) })
	return focused
}

func (f *remoteComputerTestFixture) find(tt *ui.Tester, label string) (ui.Rect, bool) {
	f.t.Helper()
	var r ui.Rect
	var ok bool
	f.do(func() { r, ok = tt.Find(label) })
	return r, ok
}

func (f *remoteComputerTestFixture) texts(tt *ui.Tester) []string {
	f.t.Helper()
	var texts []string
	f.do(func() { texts = tt.Texts() })
	return texts
}

// TestRemoteComputerIgnoresOlderFrames pushes a frame with a seq the panel
// already accepted and expects the newer picture to stay.
func TestRemoteComputerIgnoresOlderFrames(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 5, Width: 32, Height: 24, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 32, 24, 40),
	})
	f.server.Publish()
	f.waitPicture(5, 32, 24)

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 4, Width: 48, Height: 36, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 48, 36, 200),
	})
	f.server.Publish()
	time.Sleep(200 * time.Millisecond)
	f.frame(tt)
	st := f.state()
	if st.pictureSeq != 5 || st.frameW != 32 || st.frameH != 24 {
		t.Fatalf("an older frame replaced the picture: seq=%d %dx%d", st.pictureSeq, st.frameW, st.frameH)
	}
}

// TestRemoteComputerWaitsForKeyframe drives the decoder seam: a P-frame
// before any keyframe is not an error, and the keyframe's exact bytes and
// seq reach the decoder so the picture appears.
func TestRemoteComputerWaitsForKeyframe(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	link := f.online()
	decoder := &fakeRemoteComputerDecoder{}
	f.do(func() {
		f.app.computer.remote.newDecoder = func() (remoteComputerDecoder, error) {
			return decoder, nil
		}
	})
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	lateP := []byte{'P', 0x01, 0x02}
	f.injectFrame(link, payloadFrame(t, 1, 20, 10, remote.ComputerMediaH264, false, lateP))
	waitFor(t, "the P-frame at the decoder", 10*time.Second, func() bool {
		seqs, _, _ := decoder.decodeCalls()
		return len(seqs) == 1 && seqs[0] == 1
	})
	st := f.state()
	if st.err != "" || st.decodeErr != "" {
		t.Fatalf("a P-frame before the keyframe errored the panel: err=%q decodeErr=%q", st.err, st.decodeErr)
	}
	if st.bitmap != nil {
		t.Fatal("a P-frame before the keyframe drew a picture")
	}

	key := []byte{'K', 0x65, 0x88}
	f.injectFrame(link, payloadFrame(t, 2, 20, 10, remote.ComputerMediaH264, true, key))
	f.waitPicture(2, 20, 10)

	seqs, payloads, _ := decoder.decodeCalls()
	if len(seqs) != 2 || seqs[0] != 1 || seqs[1] != 2 {
		t.Fatalf("decoder seqs = %v, want [1 2]", seqs)
	}
	if !bytes.Equal(payloads[0], lateP) || !bytes.Equal(payloads[1], key) {
		t.Fatalf("decoder payloads = %v, want the exact wire bytes", payloads)
	}
	if st := f.state(); st.err != "" {
		t.Fatalf("panel error after the keyframe: %q", st.err)
	}
}

// takeFrameWithin waits for one queued frame without hanging a queue test
// when the queue has nothing left to give.
func takeFrameWithin(t *testing.T, q *remoteComputerFrameQueue, wait time.Duration) (remoteComputerFrame, bool) {
	t.Helper()
	type taken struct {
		frame remoteComputerFrame
		ok    bool
	}
	ch := make(chan taken, 1)
	go func() {
		frame, ok := q.take()
		ch <- taken{frame: frame, ok: ok}
	}()
	select {
	case got := <-ch:
		return got.frame, got.ok
	case <-time.After(wait):
		return remoteComputerFrame{}, false
	}
}

// TestRemoteComputerSlowDecoderKeepsFramesContiguous is the frame-pump
// contract: when the decoder is one frame behind, the queue holds the deltas
// that arrived meanwhile in arrival order, so the decoder's next contribution
// references the frame it just decoded instead of skipping one.
func TestRemoteComputerSlowDecoderKeepsFramesContiguous(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	link := f.online()
	gate := make(chan struct{})
	decoder := &fakeRemoteComputerDecoder{
		gate: gate, entered: make(chan uint64, 16), acceptDeltas: true,
	}
	f.do(func() {
		f.app.computer.remote.newDecoder = func() (remoteComputerDecoder, error) {
			return decoder, nil
		}
	})
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	key := []byte{'K', 0x65}
	f.injectFrame(link, payloadFrame(t, 1, 20, 10, remote.ComputerMediaH264, true, key))
	waitFor(t, "the decoder to start the keyframe", 10*time.Second, func() bool {
		seqs, _, _ := decoder.decodeCalls()
		return len(seqs) == 1 && seqs[0] == 1
	})
	for seq := uint64(2); seq <= 4; seq++ {
		payload := []byte{'P', byte(seq)}
		f.injectFrame(link, payloadFrame(t, seq, 20, 10, remote.ComputerMediaH264, false, payload))
	}
	close(gate)
	waitFor(t, "all four frames at the decoder", 10*time.Second, func() bool {
		seqs, _, _ := decoder.decodeCalls()
		return len(seqs) == 4
	})
	seqs, _, _ := decoder.decodeCalls()
	want := []uint64{1, 2, 3, 4}
	for i := range want {
		if seqs[i] != want[i] {
			t.Fatalf("decoder saw seqs %v, want %v (no gap between decoded frames)", seqs, want)
		}
	}
}

// TestRemoteComputerFrameQueueKeyframeJumpsDeltas: a keyframe clears the
// deltas queued behind it and is followed by the deltas that arrived after
// it, never by a gap.
func TestRemoteComputerFrameQueueKeyframeJumpsDeltas(t *testing.T) {
	q := newRemoteComputerFrameQueue()
	defer q.close()
	push := func(seq uint64, keyframe bool) {
		payload := []byte{'P', byte(seq)}
		if keyframe {
			payload[0] = 'K'
		}
		q.push(remoteComputerFrame{
			seq: seq, mediaType: remote.ComputerMediaH264, keyframe: keyframe, data: payload,
		})
	}
	push(1, false)
	push(2, false)
	push(3, false)
	push(4, true)
	push(5, false)
	push(6, false)

	var got []uint64
	for {
		frame, ok := takeFrameWithin(t, q, 100*time.Millisecond)
		if !ok {
			break
		}
		got = append(got, frame.seq)
	}
	want := []uint64{4, 5, 6}
	if len(got) != len(want) {
		t.Fatalf("queue delivered seqs %v, want the keyframe and its later deltas %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("queue delivered seqs %v, want %v", got, want)
		}
	}
}

// TestRemoteComputerFrameQueueStaysBounded: a flood of deltas behind one
// keyframe keeps a bounded backlog, drops the oldest deltas, and never drops
// the keyframe.
func TestRemoteComputerFrameQueueStaysBounded(t *testing.T) {
	q := newRemoteComputerFrameQueue()
	defer q.close()
	q.push(remoteComputerFrame{
		seq: 1, mediaType: remote.ComputerMediaH264, keyframe: true, data: []byte{'K'},
	})
	for seq := uint64(2); seq <= 100; seq++ {
		q.push(remoteComputerFrame{
			seq: seq, mediaType: remote.ComputerMediaH264, data: []byte{'P', byte(seq)},
		})
	}

	var got []remoteComputerFrame
	for {
		frame, ok := takeFrameWithin(t, q, 100*time.Millisecond)
		if !ok {
			break
		}
		got = append(got, frame)
	}
	if len(got) > remoteComputerFrameQueueMax {
		t.Fatalf("the queue delivered %d frames, want at most %d", len(got), remoteComputerFrameQueueMax)
	}
	if len(got) == 0 || !got[0].keyframe || got[0].seq != 1 || !bytes.Equal(got[0].data, []byte{'K'}) {
		t.Fatalf("the keyframe was not delivered intact first: %+v", got)
	}
	if last := got[len(got)-1]; last.seq != 100 {
		t.Fatalf("the newest delta is missing after the flood: last seq %d", last.seq)
	}
}

// TestRemoteComputerInputMapsClicksScrollTextKeys checks the panel's input
// path end to end: a point in the drawn picture becomes the protocol's unit
// coordinates, and typing, scrolls and named keys take their own methods.
func TestRemoteComputerInputMapsClicksScrollTextKeys(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	waitFor(t, "the window list", 10*time.Second, func() bool {
		return f.backend.windowsCallCount() >= 1
	})
	f.do(func() { f.app.remoteComputerSelectWindow(21) })
	waitFor(t, "the watch reply", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})

	// With no picture yet there is nothing to drive; input is refused.
	f.do(func() {
		f.app.remoteComputerInput(ui.InputEvent{Kind: ui.InputText, Text: "x"})
	})
	if st := f.state(); st.inputErr == "" {
		t.Fatal("input before the first picture was not refused")
	}

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 7, Width: 200, Height: 200, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 200, 200, 60),
	})
	f.server.Publish()
	f.waitPicture(7, 200, 200)
	f.frame(tt)

	mirror, ok := f.find(tt, "remote computer mirror")
	if !ok {
		t.Fatalf("the mirror is missing: %v", f.texts(tt))
	}
	f.do(func() {
		tt.ClickAt(mirror.X+mirror.W/2, mirror.Y+mirror.H/2)
	})
	if !f.focused(tt, "remote computer mirror") {
		t.Fatal("the mirror did not take the keyboard after a click")
	}
	f.do(func() {
		tt.Scroll(mirror.X+mirror.W/2, mirror.Y+mirror.H/2, 20, 10)
	})
	f.do(func() { tt.Type("hi") })
	f.do(func() { tt.Key(0, ui.KeyEnter) })
	f.do(func() { tt.Key(ui.Cmd, ui.KeyC) })

	// The requests go through the panel's ordered queue, so the host sees
	// them one at a time rather than by return.
	waitFor(t, "the input requests at the host", 10*time.Second, func() bool {
		clicks, scrolls, types, keys := f.backend.inputs()
		return len(clicks) == 1 && len(scrolls) == 1 && len(types) == 1 && len(keys) == 2
	})
	clicks, scrolls, types, keys := f.backend.inputs()
	if len(clicks) != 1 {
		t.Fatalf("clicks = %+v", clicks)
	}
	c := clicks[0]
	if c.button != "left" || c.clicks != 1 || absFloat(c.x-0.5) > 1e-3 || absFloat(c.y-0.5) > 1e-3 {
		t.Fatalf("click = %+v, want the picture's center with the primary button", c)
	}
	if len(scrolls) != 1 {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	if s := scrolls[0]; s.dx <= 0 || s.dy <= 0 || absFloat(s.dx/s.dy-2) > 1e-3 {
		t.Fatalf("scroll = %+v, want normalized deltas in the same 2:1 ratio", s)
	}
	if len(types) != 1 || types[0].text != "hi" || types[0].enter {
		t.Fatalf("types = %+v", types)
	}
	if len(keys) != 2 || len(keys[0]) != 1 || keys[0][0] != "enter" ||
		len(keys[1]) != 1 || keys[1][0] != "cmd+c" {
		t.Fatalf("keys = %+v, want enter then cmd+c", keys)
	}
}

// TestRemoteComputerUnwatchesOnTabCloseAndResumes: leaving the tab sends
// computer.unwatch, drops the picture, and reopening lists and watches again.
func TestRemoteComputerUnwatchesOnTabCloseAndResumes(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 4, Width: 40, Height: 30, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 40, 30, 120),
	})
	f.server.Publish()
	f.waitPicture(4, 40, 30)

	f.do(func() { f.app.selectInspectorTab(inspectorFiles) })
	waitFor(t, "computer.unwatch", 10*time.Second, func() bool {
		return f.backend.unwatchCount() >= 1
	})
	st := f.state()
	if st.watching || st.started || st.bitmap != nil {
		t.Fatalf("leaving the tab kept the watch alive: %+v", &st)
	}

	f.do(func() { f.app.selectInspectorTab(inspectorComputer) })
	f.frame(tt)
	waitFor(t, "a relisted window list", 10*time.Second, func() bool {
		return f.backend.windowsCallCount() >= 2
	})
	waitFor(t, "the rewatch", 10*time.Second, func() bool {
		calls := f.backend.watchCalls()
		return len(calls) >= 2 && calls[len(calls)-1].windowID == 21
	})
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 9, Width: 42, Height: 32, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 42, 32, 30),
	})
	f.server.Publish()
	f.waitPicture(9, 42, 32)
}

// TestRemoteComputerOfflineIssuesNoRPCAndDropsPicture: a lost host releases
// the watch, and the panel keeps neither the last picture nor a new request.
func TestRemoteComputerOfflineIssuesNoRPCAndDropsPicture(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 2, Width: 30, Height: 20, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 30, 20, 70),
	})
	f.server.Publish()
	f.waitPicture(2, 30, 20)

	windowsBefore, watchesBefore := f.backend.windowsCallCount(), len(f.backend.watchCalls())
	f.server.Stop()
	waitFor(t, "the link to read offline", 10*time.Second, func() bool {
		var state remoteChatState
		f.do(func() {
			if l := f.app.remoteChatLink(); l != nil {
				state = l.State()
			}
		})
		return state == remoteChatOffline
	})
	f.frame(tt)
	time.Sleep(100 * time.Millisecond)
	f.frame(tt)

	if got := f.backend.windowsCallCount(); got != windowsBefore {
		t.Fatalf("offline issued %d more computer.windows calls", got-windowsBefore)
	}
	if got := len(f.backend.watchCalls()); got != watchesBefore {
		t.Fatalf("offline issued %d more computer.watch calls", got-watchesBefore)
	}
	// A failed link is offline even while the sync worker still holds its
	// old connection, so the panel names the real failure.
	waitFor(t, "the chat's host status to read offline", 10*time.Second, func() bool {
		var offline bool
		f.do(func() {
			health := f.app.remoteChatHealth()
			offline = !health.Online() && !health.Connecting()
		})
		return offline
	})
	st := f.state()
	if st.watching || st.started || st.bitmap != nil || st.pictureSeq != 0 {
		t.Fatalf("offline keeps a remembered picture live: %+v", &st)
	}
	if !f.hasText(tt, "host 离线") {
		t.Fatalf("the offline panel does not say the host is unavailable: %v", f.texts(tt))
	}
	if f.hasText(tt, "实时") {
		t.Fatal("the offline panel presents the last picture as live")
	}
}

// TestRemoteComputerOfflineChatIssuesNoRPC: a remote chat whose link was
// never opened must not send a single computer request.
func TestRemoteComputerOfflineChatIssuesNoRPC(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	tt := f.newViewer()
	f.frame(tt)
	time.Sleep(100 * time.Millisecond)
	f.frame(tt)
	if got := f.backend.windowsCallCount(); got != 0 {
		t.Fatalf("an offline chat issued %d computer.windows calls", got)
	}
	if got := len(f.backend.watchCalls()); got != 0 {
		t.Fatalf("an offline chat issued %d computer.watch calls", got)
	}
	// The chat's link was never opened, but the host's sync connection is
	// up, so the panel says it is connecting instead of calling the host
	// unreachable.
	waitFor(t, "the host's sync connection", 10*time.Second, func() bool {
		var connected bool
		f.do(func() {
			state, ok := f.app.remoteHostStateFor(f.hostSvc.DeviceID())
			connected = ok && state.Connected
		})
		return connected
	})
	f.frame(tt)
	if !f.hasText(tt, "正在连接 host") {
		t.Fatalf("the linking panel does not say it is connecting: %v", f.texts(tt))
	}
}

// decoderFinished reports whether the queue's decoder goroutine returned.
func decoderFinished(q *remoteComputerFrameQueue) bool {
	select {
	case <-q.done:
		return true
	default:
		return false
	}
}

// TestRemoteComputerChatSwitchTearsDownThroughLifecycle: the production
// switch path must release the app-side watch, not just let the host's
// connection teardown notice. The old link, its frames, picture and decoder
// goroutine all belong to the chat that left.
func TestRemoteComputerChatSwitchTearsDownThroughLifecycle(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 2, Width: 30, Height: 20, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 30, 20, 70),
	})
	f.server.Publish()
	f.waitPicture(2, 30, 20)

	var frames *remoteComputerFrameQueue
	f.do(func() { frames = f.app.computer.remote.frames })
	if frames == nil {
		t.Fatal("the remote watch has no frame queue")
	}

	f.do(func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{ID: "abcdef99", Title: "local"}})
		f.app.selectChat("abcdef99")
	})
	waitFor(t, "the host to release the watch", 10*time.Second, func() bool {
		return f.backend.unwatchCount() >= 1
	})
	st := f.state()
	if st.link != nil || st.frames != nil || st.bitmap != nil || st.watching || st.started ||
		st.wantID != 0 || st.chatID != "" {
		t.Fatalf("the app side kept the old host's watch: link=%v frames=%v bitmap=%v watching=%v started=%v want=%d chat=%q",
			st.link != nil, st.frames != nil, st.bitmap != nil, st.watching, st.started, st.wantID, st.chatID)
	}
	waitFor(t, "the decoder goroutine to finish", 10*time.Second, func() bool {
		return decoderFinished(frames)
	})
}

// TestRemoteComputerLifecyclePausesWhenTabNotDrawn: the frame lifecycle runs
// even when the Computer tab is not the one drawn. It must pause the host
// watch instead of leaving it running unseen, while keeping the chosen
// window for the next open.
func TestRemoteComputerLifecyclePausesWhenTabNotDrawn(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 2, Width: 30, Height: 20, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 30, 20, 70),
	})
	f.server.Publish()
	f.waitPicture(2, 30, 20)

	var frames *remoteComputerFrameQueue
	f.do(func() { frames = f.app.computer.remote.frames })

	// The column stays open on another tab, the way a tab switch that did
	// not go through selectInspectorTab leaves it.
	f.do(func() {
		f.app.inspector.tab = inspectorGit
		f.app.syncHostPanelsForActive()
	})
	waitFor(t, "computer.unwatch when the tab stops drawing", 10*time.Second, func() bool {
		return f.backend.unwatchCount() >= 1
	})
	st := f.state()
	if st.watching || st.started || st.bitmap != nil || st.frames != nil {
		t.Fatalf("an undrawn tab kept the watch: %+v", &st)
	}
	if st.wantID != 21 || st.link == nil {
		t.Fatalf("pausing lost the resume state: want=%d link=%v", st.wantID, st.link != nil)
	}
	waitFor(t, "the paused decoder goroutine to finish", 10*time.Second, func() bool {
		return decoderFinished(frames)
	})
}

// TestRemoteComputerReopenedTabResumesWatch: after a paused tab is drawn
// again, the lifecycle lists once and watches the kept window once.
func TestRemoteComputerReopenedTabResumesWatch(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	// Closing the column is the production pause: it keeps the chosen
	// window but stops the watch.
	f.do(func() { f.app.toggleGitPanel() })
	waitFor(t, "the pause", 10*time.Second, func() bool {
		return f.backend.unwatchCount() >= 1
	})
	windowsBefore := f.backend.windowsCallCount()
	watchesBefore := len(f.backend.watchCalls())

	f.do(func() { f.app.toggleGitPanel() }) // reopen on Git
	f.do(func() { f.app.selectInspectorTab(inspectorComputer) })
	f.do(func() { f.app.syncHostPanelsForActive() })
	waitFor(t, "the resumed watch", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})
	if got := f.backend.windowsCallCount(); got != windowsBefore+1 {
		t.Fatalf("reopening listed %d times, want one", got-windowsBefore)
	}
	calls := f.backend.watchCalls()
	if len(calls) != watchesBefore+1 || calls[len(calls)-1].windowID != 21 {
		t.Fatalf("reopening computer.watch = %+v, want one watch of window 21", calls[watchesBefore:])
	}

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 9, Width: 42, Height: 32, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 42, 32, 30),
	})
	f.server.Publish()
	f.waitPicture(9, 42, 32)
}

// TestRemoteComputerLinkOfflinePausesAndReconnectRewatches: the frame
// lifecycle sees the link drop even though the offline inspector draws the
// host-unavailable state instead of the panel; the watch pauses, and the
// returning link lists and watches exactly once.
func TestRemoteComputerLinkOfflinePausesAndReconnectRewatches(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	f.do(func() { f.app.syncHostPanelsForActive() })
	waitFor(t, "computer.windows through the lifecycle", 10*time.Second, func() bool {
		return f.backend.windowsCallCount() >= 1
	})
	f.do(func() { f.app.remoteComputerSelectWindow(21) })
	waitFor(t, "the watch reply", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})
	f.backend.setFrames(remote.ComputerFrame{
		Seq: 3, Width: 30, Height: 20, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 30, 20, 70),
	})
	f.server.Publish()
	f.waitPicture(3, 30, 20)
	windowsBefore := f.backend.windowsCallCount()
	watchesBefore := len(f.backend.watchCalls())

	f.do(func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncHostPanelsForActive()
	})
	st := f.state()
	if st.watching || st.started || st.bitmap != nil || st.frames != nil || st.pictureSeq != 0 {
		t.Fatalf("an offline link kept the watch alive: %+v", &st)
	}
	if st.wantID != 21 {
		t.Fatalf("the offline pause lost the chosen window: wantID=%d", st.wantID)
	}
	if got := f.backend.windowsCallCount(); got != windowsBefore {
		t.Fatalf("offline issued %d computer.windows calls, want none", got-windowsBefore)
	}

	f.do(func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncHostPanelsForActive()
		f.app.syncHostPanelsForActive()
	})
	waitFor(t, "the rewatching panel", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})
	if got := f.backend.windowsCallCount(); got != windowsBefore+1 {
		t.Fatalf("reconnecting listed %d times, want one", got-windowsBefore)
	}
	calls := f.backend.watchCalls()
	if len(calls) != watchesBefore+1 || calls[len(calls)-1].windowID != 21 {
		t.Fatalf("reconnecting computer.watch = %+v, want one watch of window 21", calls[watchesBefore:])
	}

	f.backend.setFrames(remote.ComputerFrame{
		Seq: 4, Width: 32, Height: 24, MediaType: remote.ComputerMediaJPEG,
		Data: remoteComputerJPEG(t, 32, 24, 90),
	})
	f.server.Publish()
	f.waitPicture(4, 32, 24)
}

// TestRemoteComputerChatSwitchClosesLink: switching to a local chat closes
// the host connection, which releases the watch, and the new chat never
// reopens a watch.
func TestRemoteComputerChatSwitchClosesLink(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()
	tt := f.newViewer()
	f.frame(tt)
	f.watchFirstWindow(tt)

	f.do(func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{ID: "abcdef99", Title: "local"}})
		f.app.selectChat("abcdef99")
	})
	waitFor(t, "the remote link to close", 10*time.Second, func() bool {
		var l *remoteChatLink
		f.do(func() { l = f.app.remoteChatLink() })
		return l == nil
	})
	waitFor(t, "the host to release the watch", 10*time.Second, func() bool {
		return f.backend.unwatchCount() >= 1
	})
	watches := len(f.backend.watchCalls())
	time.Sleep(150 * time.Millisecond)
	if got := len(f.backend.watchCalls()); got != watches {
		t.Fatalf("a local chat re-watched the old host: %d new calls", got-watches)
	}
}
