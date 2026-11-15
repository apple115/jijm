package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/computer"
	"jijm/internal/remote"
)

// The Computer tab on a remote chat (spec 11.2). The window, its pixels and
// the input all live on the chat's host: computer.windows lists what it can
// capture, computer.watch streams encoded pictures over the live link, and
// clicks, scrolls, text and keys go back as host requests. This file owns
// only the desktop's projection; the local capture stays untouched.
var (
	// errRemoteComputerNoKeyframe is a decoded H.264 frame that arrived
	// before the stream's first keyframe. It is a wait, not a panel error:
	// the host resends keyframes and the next one draws.
	errRemoteComputerNoKeyframe = errors.New("remote computer: waiting for a keyframe")
	// errRemoteComputerNoDecoder says this build cannot decode H.264; JPEG
	// streams still work.
	errRemoteComputerNoDecoder = errors.New("remote computer: H.264 decoding is unavailable")
	errRemoteComputerTooLarge  = errors.New("remote computer: picture is too large")
)

const (
	// remoteComputerMaxPixels bounds a decoded JPEG before the panel makes
	// an RGBA copy of it.
	remoteComputerMaxPixels = 16_000_000

	// remoteComputerFrameQueueMax bounds the encoded frames waiting for one
	// decoder goroutine. Eight frames cover a slow decode without letting a
	// stalled stream grow the backlog.
	remoteComputerFrameQueueMax = 8
)

// remoteComputerPicture is one decoded picture, either NV12 (H.264) or RGBA
// (JPEG), handed from the decoder goroutine back to the UI loop.
type remoteComputerPicture struct {
	Y, UV             []byte
	YStride, UVStride int
	RGBA              *image.RGBA
	W, H              int
	Seq               uint64
}

// remoteComputerDecoder is the H.264 seam. Production wraps the macOS
// VideoToolbox decoder; a test substitutes a recorder so the keyframe policy
// is exercised without a GPU.
type remoteComputerDecoder interface {
	Decode(payload []byte, seq uint64) (remoteComputerPicture, error)
	Close()
}

// newRemoteComputerDecoder builds the platform decoder. The darwin file
// installs the VideoToolbox one; elsewhere H.264 is unsupported and JPEG is
// the only stream the panel can show.
var newRemoteComputerDecoder = func() (remoteComputerDecoder, error) {
	return nil, errRemoteComputerNoDecoder
}

// remoteComputerFrame is one encoded frame waiting for the decoder.
type remoteComputerFrame struct {
	seq       uint64
	mediaType string
	keyframe  bool
	data      []byte
}

// remoteComputerFrameQueue is the hand-off between the link's event
// fan-out and one watch's decoder goroutine. It keeps a short FIFO of frames
// in arrival order: a decoder one frame behind still receives the deltas
// that arrived meanwhile, so its next contribution references the frame it
// just decoded instead of skipping one. A keyframe clears what is queued and
// jumps ahead, and a full queue drops its oldest delta, never a keyframe.
type remoteComputerFrameQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	pending []remoteComputerFrame
	closed  bool
	decoder remoteComputerDecoder
	// done closes when the decoder goroutine draining the queue returns, so
	// a teardown can be observed once the session is really released.
	done chan struct{}
}

func newRemoteComputerFrameQueue() *remoteComputerFrameQueue {
	q := &remoteComputerFrameQueue{done: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *remoteComputerFrameQueue) setDecoder(decoder remoteComputerDecoder) {
	q.mu.Lock()
	q.decoder = decoder
	q.mu.Unlock()
}

func (q *remoteComputerFrameQueue) push(frame remoteComputerFrame) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	if frame.keyframe {
		// Everything queued before a keyframe is superseded by it; the
		// keyframe is a fresh reference point and must not wait behind
		// deltas the decoder can no longer use.
		q.pending = []remoteComputerFrame{frame}
	} else {
		if len(q.pending) >= remoteComputerFrameQueueMax {
			// Drop the oldest delta, so the queue keeps the newest picture
			// without growing. A keyframe waiting at the head is never the
			// one dropped.
			drop := -1
			for i := range q.pending {
				if !q.pending[i].keyframe {
					drop = i
					break
				}
			}
			if drop < 0 {
				q.mu.Unlock()
				return
			}
			q.pending = append(q.pending[:drop], q.pending[drop+1:]...)
		}
		q.pending = append(q.pending, frame)
	}
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *remoteComputerFrameQueue) take() (remoteComputerFrame, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.pending) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return remoteComputerFrame{}, false
	}
	frame := q.pending[0]
	q.pending = q.pending[1:]
	return frame, true
}

func (q *remoteComputerFrameQueue) decoderIfAny() remoteComputerDecoder {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.decoder
}

// close wakes the decoder goroutine and closes its decoder. A decoder still
// inside Decode is safe: H264Decoder.Close is idempotent and callable from
// another goroutine, which is what unblocks a stuck stream.
func (q *remoteComputerFrameQueue) close() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	decoder := q.decoder
	q.decoder = nil
	q.pending = nil
	q.mu.Unlock()
	q.cond.Broadcast()
	if decoder != nil {
		decoder.Close()
	}
}

// remoteComputerView is the picture's zoom and pan for one watch. Input maps
// through the same geometry as the local mirror, but the numbers belong to
// this panel: the local mirror's state never sees a host picture.
type remoteComputerView struct {
	frameW, frameH int
	view           ui.Rect
	viewBox        ui.Rect
	zoom           float32
	panX, panY     float32
	drag           bool
	dragMoved      bool
	dragButton     int
	dragClicks     int
	downX, downY   float32
	lastX, lastY   float32
}

func (v *remoteComputerView) reset() {
	v.frameW, v.frameH = 0, 0
	v.view, v.viewBox = ui.Rect{}, ui.Rect{}
	v.resetView()
}

func (v *remoteComputerView) resetView() {
	v.zoom = 1
	v.panX, v.panY = 0, 0
	v.drag, v.dragMoved = false, false
	v.dragButton, v.dragClicks = 0, 0
	v.downX, v.downY = 0, 0
	v.lastX, v.lastY = 0, 0
}

func (v *remoteComputerView) constrain(w, h float32) {
	if v.zoom <= 0 {
		v.zoom = 1
	}
	fit := computerFitRect(w, h, v.frameW, v.frameH)
	bx, by := max(0, (fit.W*v.zoom-w)/2), max(0, (fit.H*v.zoom-h)/2)
	v.panX = min(bx, max(-bx, v.panX))
	v.panY = min(by, max(-by, v.panY))
}

func (v *remoteComputerView) zoomAt(w, h, x, y, factor float32) {
	if factor <= 0 || math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) {
		return
	}
	before := v.zoom
	if before < 1 {
		before = 1
	}
	v.zoom = min(computerMaxZoom, max(1, before*factor))
	ratio := v.zoom / before
	v.panX = (v.panX-(x-w/2))*ratio + x - w/2
	v.panY = (v.panY-(y-h/2))*ratio + y - h/2
	v.constrain(w, h)
}

func (v *remoteComputerView) inputPicture() ui.Rect {
	if v.viewBox.W > 0 && v.viewBox.H > 0 {
		return v.pictureRect(v.viewBox.W, v.viewBox.H)
	}
	return v.view
}

func (v *remoteComputerView) pictureRect(w, h float32) ui.Rect {
	fit := computerFitRect(w, h, v.frameW, v.frameH)
	zoom := v.zoom
	if zoom < 1 {
		zoom = 1
	}
	iw, ih := fit.W*zoom, fit.H*zoom
	return ui.Rect{X: (w-iw)/2 + v.panX, Y: (h-ih)/2 + v.panY, W: iw, H: ih}
}

// remoteComputerState is the remote Computer tab's projection. It lives on
// the UI thread; the request queue and the decoder goroutine report back
// through a.submit.
type remoteComputerState struct {
	link   *remoteChatLink
	stop   func()
	chatID string

	windows   []remote.ComputerWindow
	perms     remote.ComputerPermissions
	status    string
	mirrored  uint32
	err       string
	inputErr  string
	decodeErr string

	listing   bool
	listed    bool
	listTried bool
	listReq   int

	// started means a watch was issued for wantID, even if its reply or a
	// picture has not arrived yet. watching is the host's confirmation.
	started  bool
	watching bool
	wantID   uint32
	watchGen int

	frames *remoteComputerFrameQueue

	frameSeq   uint64
	pictureSeq uint64
	frameW     int
	frameH     int
	lastFrame  time.Time
	bitmap     *ui.Bitmap
	wantFocus  bool

	view remoteComputerView

	// gen invalidates a list reply from an older open of the tab.
	gen int

	// call and newDecoder are test seams; production uses the link and the
	// platform decoder.
	call       remotePanelCaller
	newDecoder func() (remoteComputerDecoder, error)

	requests *remotePanelQueue
}

// remoteComputerRequests is the panel's ordered request queue. Order
// matters: an unwatch must precede the next watch, and a click must not
// overtake the watch that enabled it.
func (a *App) remoteComputerRequests() *remotePanelQueue {
	st := &a.computer.remote
	if st.requests == nil {
		st.requests = &remotePanelQueue{}
	}
	return st.requests
}

func (a *App) remoteComputerCaller(l *remoteChatLink) remotePanelCaller {
	if call := a.computer.remote.call; call != nil {
		return call
	}
	return func(method string, params, result any) error {
		ctx, cancel := context.WithTimeout(context.Background(), remotePanelCallTimeout)
		defer cancel()
		return l.Call(ctx, method, params, result)
	}
}

// remoteComputerPanelView is the Computer tab for a remote chat: the host's
// window list, its picture, and the live link's state.
func (a *App) remoteComputerPanelView(c *ui.Context) {
	a.syncRemoteComputer()
	a.remoteComputerHeader(c)
	a.remoteComputerBody(c)
	st := &a.computer.remote
	if st.watching || st.started {
		// A still picture needs the stale check even when the host is quiet.
		c.After(computerFramePoll)
	}
}

// syncRemoteComputer follows the active chat's live link while the Computer
// tab is drawn. It lists once per open, resumes the chosen window after a
// reconnect or a reopen, and pauses everything when the tab or link goes
// away. It is called from the view and from the frame lifecycle, so a closed
// tab never keeps a watch even when its view stops drawing.
func (a *App) syncRemoteComputer() {
	st := &a.computer.remote
	if !a.chatIsRemote(a.active()) {
		a.stopRemoteComputer()
		return
	}
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline {
		a.pauseRemoteComputer()
		return
	}
	if !a.git.open || a.inspector.tab != inspectorComputer {
		// Only the drawn tab keeps a watch. A closed column or another tab
		// pauses it and keeps the chosen window for the next open.
		a.pauseRemoteComputer()
		return
	}
	if st.link != l {
		a.stopRemoteComputer()
		st.link = l
		st.chatID = l.ChatID()
		st.gen++
	}
	if !st.listed && !st.listing && !st.listTried {
		a.listRemoteComputerWindows()
	}
	if st.wantID != 0 && !st.started && !st.watching {
		a.startRemoteComputerWatch(st.wantID)
	}
}

// listRemoteComputerWindows asks the host what it can capture. The answer
// carries the host's permissions and its own status words.
func (a *App) listRemoteComputerWindows() {
	st := &a.computer.remote
	l := st.link
	if l == nil {
		return
	}
	st.listing = true
	st.listReq++
	request := st.listReq
	gen := st.gen
	caller := a.remoteComputerCaller(l)
	a.remoteComputerRequests().push(func() {
		var result remote.ComputerWindowsResult
		err := caller("computer.windows", map[string]any{}, &result)
		a.submit(func() { a.finishRemoteComputerWindows(gen, request, result, err) })
	})
}

func (a *App) finishRemoteComputerWindows(gen, request int, result remote.ComputerWindowsResult, err error) {
	st := &a.computer.remote
	if gen != st.gen || request != st.listReq {
		return
	}
	st.listing = false
	if err != nil {
		st.listTried = true
		st.err = err.Error()
		return
	}
	st.listed, st.listTried = true, false
	st.err = ""
	st.windows = result.Windows
	st.perms = result.Permissions
	if st.status != result.Status && st.watching {
		// The status row's appearance moves the mirror; keep the keys on it.
		st.wantFocus = true
	}
	st.status = result.Status
	st.mirrored = 0
	if result.Mirrored != nil {
		st.mirrored = result.Mirrored.ID
		if st.wantID == 0 {
			st.wantID = result.Mirrored.ID
		}
	}
}

// remoteComputerRefresh relists the host's windows and lets the next sync
// resume the chosen one.
func (a *App) remoteComputerRefresh() {
	st := &a.computer.remote
	if st.link == nil || st.listing {
		return
	}
	st.listed, st.listTried = false, false
	st.err = ""
	a.listRemoteComputerWindows()
}

// retryRemoteComputer re-watches the chosen window after a failed reply, or
// relists when no window was chosen yet.
func (a *App) retryRemoteComputer() {
	st := &a.computer.remote
	if st.link == nil {
		return
	}
	st.err = ""
	st.decodeErr = ""
	if st.wantID != 0 {
		a.startRemoteComputerWatch(st.wantID)
		return
	}
	a.remoteComputerRefresh()
}

// remoteComputerSelectWindow switches the host's watch to one window. The
// previous watch is released first so the host never keeps two windows (or
// an old one) alive for this tab.
func (a *App) remoteComputerSelectWindow(windowID uint32) {
	st := &a.computer.remote
	health := a.remoteChatHealth()
	if windowID == 0 || st.link == nil || !health.Online() {
		if health.Connecting() {
			st.inputErr = "正在连接 host，暂时无法镜像窗口"
		} else {
			st.inputErr = "host 离线，无法镜像窗口"
		}
		return
	}
	a.stopRemoteComputerWatch(true)
	a.startRemoteComputerWatch(windowID)
}

// startRemoteComputerWatch subscribes to the link before asking the host to
// watch, so a frame pushed between the reply and the first draw is not lost.
// The decoder goroutine starts here too; pictures decoded before the watch
// reply arrives are dropped by the apply guard.
func (a *App) startRemoteComputerWatch(windowID uint32) {
	st := &a.computer.remote
	l := st.link
	if l == nil {
		return
	}
	if st.started || st.stop != nil || st.frames != nil {
		a.stopRemoteComputerWatch(false)
	}
	st.watchGen++
	gen := st.watchGen
	st.wantID = windowID
	st.started = true
	st.watching = false
	st.err = ""
	st.inputErr = ""
	st.decodeErr = ""
	st.frameSeq, st.pictureSeq = 0, 0
	st.frameW, st.frameH = 0, 0
	st.lastFrame = time.Time{}
	st.bitmap = nil
	st.view.reset()
	st.wantFocus = true

	st.stop = l.onEvent(func(ev remote.Event) { a.handleRemoteComputerEvent(l, gen, ev) })
	a.startRemoteComputerDecoder(gen)

	caller := a.remoteComputerCaller(l)
	a.remoteComputerRequests().push(func() {
		var state remote.ComputerStateResult
		err := caller("computer.watch", map[string]any{
			"window_id": windowID,
			"profile":   "auto",
		}, &state)
		a.submit(func() { a.finishRemoteComputerWatch(gen, windowID, state, err) })
	})
}

// startRemoteComputerDecoder owns one decoder goroutine per watch. JPEG
// pictures decode inline; H.264 goes through the seam. Only the newest
// decoded picture is applied, and only for this watch's generation.
func (a *App) startRemoteComputerDecoder(gen int) {
	st := &a.computer.remote
	frames := newRemoteComputerFrameQueue()
	st.frames = frames
	factory := st.newDecoder
	if factory == nil {
		factory = newRemoteComputerDecoder
	}
	go func() {
		defer close(frames.done)
		decoder, decoderErr := factory()
		if decoderErr != nil {
			decoder = nil
		} else {
			frames.setDecoder(decoder)
			defer decoder.Close()
		}
		for {
			frame, ok := frames.take()
			if !ok {
				return
			}
			picture, err := decodeRemoteComputerFrame(frames, frame, decoder, decoderErr)
			if err != nil {
				if errors.Is(err, errRemoteComputerNoKeyframe) {
					// The host resends keyframes; the panel keeps waiting.
					continue
				}
				a.submit(func() { a.noteRemoteComputerDecodeError(gen, err) })
				continue
			}
			a.submit(func() { a.applyRemoteComputerPicture(gen, picture) })
		}
	}()
}

func decodeRemoteComputerFrame(frames *remoteComputerFrameQueue, frame remoteComputerFrame,
	decoder remoteComputerDecoder, decoderErr error) (remoteComputerPicture, error) {
	switch frame.mediaType {
	case remote.ComputerMediaJPEG:
		img, err := jpeg.Decode(bytes.NewReader(frame.data))
		if err != nil {
			return remoteComputerPicture{}, err
		}
		bounds := img.Bounds()
		w, h := bounds.Dx(), bounds.Dy()
		if w <= 0 || h <= 0 || w*h > remoteComputerMaxPixels {
			return remoteComputerPicture{}, errRemoteComputerTooLarge
		}
		rgba := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(rgba, rgba.Bounds(), img, bounds.Min, draw.Src)
		return remoteComputerPicture{RGBA: rgba, W: w, H: h, Seq: frame.seq}, nil
	case remote.ComputerMediaH264:
		if decoderErr != nil {
			return remoteComputerPicture{}, decoderErr
		}
		if decoder == nil {
			decoder = frames.decoderIfAny()
		}
		if decoder == nil {
			return remoteComputerPicture{}, errRemoteComputerNoDecoder
		}
		return decoder.Decode(frame.data, frame.seq)
	}
	return remoteComputerPicture{}, errors.New("remote computer: unsupported media type " + frame.mediaType)
}

// noteRemoteComputerDecodeError records a decoder failure that is worth
// showing, but only while the watch that produced it is still current.
func (a *App) noteRemoteComputerDecodeError(gen int, err error) {
	st := &a.computer.remote
	if gen != st.watchGen || !st.started {
		return
	}
	st.decodeErr = err.Error()
	// The notice shifts the mirror's element id; give it the keyboard back.
	st.wantFocus = true
}

// applyRemoteComputerPicture draws one decoded frame. A picture older than
// the last one, or from a watch that has since ended, is not this tab's.
func (a *App) applyRemoteComputerPicture(gen int, picture remoteComputerPicture) {
	st := &a.computer.remote
	if gen != st.watchGen || !st.watching {
		return
	}
	if picture.W <= 0 || picture.H <= 0 || picture.Seq <= st.pictureSeq {
		return
	}
	if picture.RGBA != nil {
		if st.bitmap == nil {
			st.bitmap = ui.NewBitmap(picture.RGBA)
		} else {
			st.bitmap.Update(picture.RGBA)
		}
	} else {
		if len(picture.Y) == 0 {
			return
		}
		if st.bitmap == nil {
			st.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
		}
		st.bitmap.UpdateYUV(&ui.YUVImage{
			Format:  ui.NV12,
			Width:   picture.W,
			Height:  picture.H,
			Planes:  [3][]byte{picture.Y, picture.UV},
			Strides: [3]int{picture.YStride, picture.UVStride},
			Matrix:  ui.BT709,
		})
	}
	st.pictureSeq = picture.Seq
	st.frameW, st.frameH = picture.W, picture.H
	st.view.frameW, st.view.frameH = picture.W, picture.H
	st.lastFrame = time.Now()
	st.decodeErr = ""
}

// finishRemoteComputerWatch installs a watch reply only for the window and
// generation that asked for it.
func (a *App) finishRemoteComputerWatch(gen int, windowID uint32, result remote.ComputerStateResult, err error) {
	st := &a.computer.remote
	if gen != st.watchGen || st.wantID != windowID {
		return
	}
	if err != nil {
		a.stopRemoteComputerWatch(false)
		st.wantID = windowID
		// Keep started set: a failed watch is retried by its button, not
		// once per drawn frame.
		st.started = true
		st.err = err.Error()
		return
	}
	st.watching = true
	st.started = true
	st.err = ""
	st.perms = result.Permissions
	st.status = result.Status
	if result.Window != nil {
		st.mirrored = result.Window.ID
	} else {
		st.mirrored = windowID
	}
}

// handleRemoteComputerEvent takes one pushed frame for the current watch.
// Only a seq newer than the last accepted frame reaches the decoder, so a
// reordered or duplicated frame never rewinds the picture.
func (a *App) handleRemoteComputerEvent(l *remoteChatLink, gen int, ev remote.Event) {
	st := &a.computer.remote
	if st.link != l || gen != st.watchGen || !st.started || ev.Name != "computer.frame" {
		return
	}
	if len(ev.Binary) == 0 {
		return
	}
	var header struct {
		Seq       uint64 `json:"seq"`
		MediaType string `json:"media_type"`
		Keyframe  bool   `json:"keyframe"`
	}
	if err := json.Unmarshal(ev.Data, &header); err != nil {
		return
	}
	if header.Seq <= st.frameSeq || header.MediaType == "" {
		return
	}
	st.frameSeq = header.Seq
	if st.frames == nil {
		return
	}
	st.frames.push(remoteComputerFrame{
		seq:       header.Seq,
		mediaType: header.MediaType,
		keyframe:  header.Keyframe,
		data:      append([]byte(nil), ev.Binary...),
	})
}

// remoteComputerStale reports that a drawn picture has not moved for the
// same interval as the local mirror.
func (a *App) remoteComputerStale() bool {
	st := &a.computer.remote
	return st.watching && st.bitmap != nil && !st.lastFrame.IsZero() &&
		time.Since(st.lastFrame) > computerStaleAfter
}

// stopRemoteComputerWatch ends the current watch: the event subscription
// and decoder stop immediately, the picture is dropped so it can never be
// presented as live again, and the host is told to unwatch when asked.
func (a *App) stopRemoteComputerWatch(sendUnwatch bool) {
	st := &a.computer.remote
	if st.stop != nil {
		st.stop()
		st.stop = nil
	}
	if frames := st.frames; frames != nil {
		frames.close()
		st.frames = nil
	}
	if sendUnwatch && st.started && st.link != nil && st.link.State() == remoteChatOnline {
		l := st.link
		caller := a.remoteComputerCaller(l)
		a.remoteComputerRequests().push(func() {
			_ = caller("computer.unwatch", map[string]any{}, nil)
		})
	}
	st.watchGen++
	st.started, st.watching = false, false
	st.frameSeq, st.pictureSeq = 0, 0
	st.frameW, st.frameH = 0, 0
	st.lastFrame = time.Time{}
	st.bitmap = nil
	st.view.reset()
	st.wantFocus = false
	st.decodeErr = ""
}

// pauseRemoteComputer stops the live watch but keeps the chosen window and
// the host's last answer, so reopening the tab resumes them after a fresh
// window list. It is the teardown for a closed tab, a closed column and an
// offline link.
func (a *App) pauseRemoteComputer() {
	st := &a.computer.remote
	if st.link == nil && !st.started && !st.listing && !st.listed {
		return
	}
	a.stopRemoteComputerWatch(true)
	st.listReq++
	st.listing = false
	st.listed = false
	st.listTried = false
	st.err = ""
	st.inputErr = ""
}

// stopRemoteComputer drops everything the remote projection holds: the
// watch, the window list, the chosen window and the picture. A chat switch,
// a replaced link and app shutdown use it.
func (a *App) stopRemoteComputer() {
	st := &a.computer.remote
	if st.link == nil && !st.started && !st.listing && !st.listed &&
		st.wantID == 0 && st.chatID == "" && st.windows == nil {
		return
	}
	a.stopRemoteComputerWatch(true)
	st.gen++
	st.listReq++
	st.link, st.chatID = nil, ""
	st.listing, st.listed, st.listTried = false, false, false
	st.windows = nil
	st.mirrored = 0
	st.perms = remote.ComputerPermissions{}
	st.status = ""
	st.wantID = 0
	st.err = ""
	st.inputErr = ""
	st.decodeErr = ""
}

// remoteComputerHeader is the tab's toolbar: the host's name, the window
// picker, and the refresh/stop/close controls in the local panel's idiom.
func (a *App) remoteComputerHeader(c *ui.Context) {
	t := c.Theme()
	st := &a.computer.remote
	host := a.remoteChatHostLabel(a.active())
	ui.Row(c).Label("remote computer header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 10).
		AlignItems(ui.Center).Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, host).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(120).
			Label("remote computer host " + host).Tooltip("此会话运行在 " + host)
		a.remoteComputerWindowPicker(c)
		computerToolbarButton(c, iconRefresh, "refresh remote computer windows", "刷新 host 的窗口列表",
			st.loading(), a.remoteComputerRefresh)
		if st.started || st.watching {
			computerToolbarButton(c, iconStop, "stop remote computer mirror", "停止镜像", false,
				a.stopRemoteComputer)
		}
		computerToolbarButton(c, iconEsc, "close remote computer", "收起检查器", false, a.toggleGitPanel)
	})
}

func (st *remoteComputerState) loading() bool { return st.listing }

// remoteComputerWindowPicker reads like the local window field, but its
// items are the host's windows and choosing one watches it there.
func (a *App) remoteComputerWindowPicker(c *ui.Context) {
	t := c.Theme()
	st := &a.computer.remote
	choice := ""
	if st.wantID != 0 {
		choice = strconv.FormatUint(uint64(st.wantID), 10)
	}
	label := "选择窗口"
	if st.wantID != 0 {
		label = remoteComputerWindowLabel(st)
	}
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Label("remote computer window picker").Tooltip("选择 host 上要镜像的窗口").
		Height(28).Gap(7).Padding(0, 8).Radius(7).MinWidth(0).Grow(1).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Children(func() {
			ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, label).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
			ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted)
		})
	if sel.Open() {
		sel.Trigger.BorderColor(t.Accent)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Background(raisedSurface(t)).Radius(7).
			Border(0.5, t.Border).MaxHeight(320)
		windows := remoteComputerVisibleWindows(st.windows)
		if len(windows) == 0 {
			ui.Text(c, "host 没有可镜像的窗口").FontSize(textSize(textInterface, 0)).Padding(6, 8)
			return
		}
		ui.Scroll(c).MaxHeight(300).Children(func() {
			for _, w := range windows {
				id := strconv.FormatUint(uint64(w.ID), 10)
				sel.Item(id).Padding(4, 6).Gap(4).Label("remote computer window " + id).
					Tooltip(fmt.Sprintf("%s · %d×%d", computerWindowLabel(w), int(w.W), int(w.H))).
					Children(func() {
						ui.Text(c, computerWindowLabel(w)).FontSize(textSize(textInterface, 0)).SingleLine()
						if !w.OnScreen {
							ui.Text(c, "· 不可见").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
						}
					})
			}
		})
	})
	if sel.Trigger.Changed() {
		id, err := strconv.ParseUint(choice, 10, 32)
		if err == nil {
			a.remoteComputerSelectWindow(uint32(id))
		}
	}
}

func remoteComputerWindowLabel(st *remoteComputerState) string {
	for _, w := range st.windows {
		if w.ID == st.wantID {
			return computerWindowLabel(remoteComputerWindowFromHost(w))
		}
	}
	return fmt.Sprintf("窗口 %d", st.wantID)
}

func remoteComputerWindowFromHost(w remote.ComputerWindow) computer.Window {
	return computer.Window{
		ID: w.ID, PID: w.PID, Owner: w.Owner, Name: w.Name,
		X: w.X, Y: w.Y, W: w.W, H: w.H, OnScreen: w.OnScreen,
	}
}

func remoteComputerVisibleWindows(windows []remote.ComputerWindow) []computer.Window {
	converted := make([]computer.Window, len(windows))
	for i, w := range windows {
		converted[i] = remoteComputerWindowFromHost(w)
	}
	return computerVisibleWindows(converted)
}

// remoteComputerBody draws the host's state: an unavailable host, a failed
// request, its permissions and status words, and the picture once a window
// is watched.
func (a *App) remoteComputerBody(c *ui.Context) {
	t := c.Theme()
	st := &a.computer.remote
	host := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	if !health.Online() {
		color := t.Warning
		if health.Connecting() {
			color = t.TextMuted
		}
		ui.Column(c).Label("remote computer host status").Grow(1).Center().Gap(6).Padding(0, 24).
			Children(func() {
				ui.Icon(c, iconMonitor).FontSize(22).TextColor(color)
				ui.Text(c, "此会话在 "+host+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
				ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
				if health.Err != "" {
					ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
						MaxWidth(320).Tooltip(health.Err)
				}
			})
		return
	}
	ui.Column(c).Label("remote computer panel body").Grow(1).MinHeight(0).Children(func() {
		a.remoteComputerPermissionRow(c)
		if st.err != "" {
			a.computerNotice(c, st.err, a.retryRemoteComputer)
			a.computerEmptyState(c, "无法显示 host 的窗口", "host 拒绝了这次请求", "")
			return
		}
		if st.status != "" {
			a.remoteComputerStatusRow(c, st.status)
		}
		if st.wantID == 0 {
			a.computerEmptyState(c, "选择一个窗口开始镜像", "窗口列表来自 "+host, "")
			return
		}
		if st.decodeErr != "" {
			a.computerNotice(c, st.decodeErr, nil)
		}
		if st.inputErr != "" {
			a.computerNotice(c, st.inputErr, nil)
		}
		a.remoteComputerMirror(c)
	})
}

// remoteComputerPermissionRow names the host's missing grants in the local
// warning row's shape. There is no link to the host's System Settings from
// here; the host's owner grants them and the row clears on its own.
func (a *App) remoteComputerPermissionRow(c *ui.Context) {
	st := &a.computer.remote
	perms := st.perms
	if perms.ScreenCapture && perms.Accessibility {
		return
	}
	t := c.Theme()
	missing := "host 缺少屏幕录制与辅助功能权限"
	switch {
	case perms.Accessibility:
		missing = "host 缺少屏幕录制权限"
	case perms.ScreenCapture:
		missing = "host 缺少辅助功能权限"
	}
	ui.Row(c).Label("remote computer permissions").Gap(8).Padding(8, 12).Shrink(0).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Warning).Shrink(0).
			Tooltip("镜像与键鼠转发需要 host 上的这些权限；授权后会自动消失")
		ui.Text(c, missing).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1).Tooltip(missing)
	})
}

// remoteComputerStatusRow is the host's own words about its capture state,
// kept as a quiet line so it never competes with the picture.
func (a *App) remoteComputerStatusRow(c *ui.Context, status string) {
	t := c.Theme()
	ui.Row(c).Label("remote computer status").Gap(8).Padding(7, 12).Shrink(0).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1).Tooltip(status)
	})
}

// remoteComputerMirror frames the host's picture on black, with the same
// zoom capsule and live badge as the local mirror.
func (a *App) remoteComputerMirror(c *ui.Context) {
	st := &a.computer.remote
	t := c.Theme()
	ui.Column(c).Grow(1).MinHeight(0).Padding(8).Children(func() {
		view := ui.Box(c).Fill().Clip().Radius(6).Background(ui.RGBA(0, 0, 0, 1)).
			BorderWidth(0.5).BorderColor(t.Border).Focusable().Label("remote computer mirror")
		view.HandleInput(func(ev ui.InputEvent) bool { return a.remoteComputerInput(ev) })
		if st.wantFocus {
			view.Focus()
			st.wantFocus = false
		}
		if st.view.zoom > 1 {
			if st.view.drag {
				view.Cursor(ui.CursorGrabbing)
			} else {
				view.Cursor(ui.CursorGrab)
			}
		}
		if st.bitmap == nil {
			view.Children(func() {
				ui.Column(c).Fill().Center().Gap(8).Children(func() {
					ink := ui.RGBA(235, 235, 238, 0.7)
					a.spinner(c, "remote computer mirror", ink)
					ui.Text(c, "等待画面…").FontSize(textSize(textInterface, 0)).TextColor(ink)
				})
			})
			return
		}
		if st.view.zoom <= 0 {
			st.view.zoom = 1
		}
		view.Draw(func(painter *ui.Painter, r ui.Rect) {
			st.view.viewBox = ui.Rect{W: r.W, H: r.H}
			st.view.constrain(r.W, r.H)
			picture := st.view.pictureRect(r.W, r.H)
			st.view.view = picture
			painter.Clip(r, 6, func() {
				painter.Image(st.bitmap, ui.Rect{X: r.X + picture.X, Y: r.Y + picture.Y,
					W: picture.W, H: picture.H}, ui.Contain)
			})
		})
		if a.remoteComputerStale() {
			a.remoteComputerStoppedOverlay(c)
		} else {
			a.computerLiveBadge(c)
			a.remoteComputerZoomControl(c)
		}
	})
}

// remoteComputerStoppedOverlay covers a picture whose frames stopped and
// offers the same window again, instead of leaving the last frame looking
// live.
func (a *App) remoteComputerStoppedOverlay(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).
		Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
		ui.Icon(c, iconAlert).FontSize(22).TextColor(t.Warning)
		ui.Text(c, "画面已停止").FontSize(textSize(textInterface, 1)).TextColor(ui.RGBA(235, 235, 238, 0.95))
		b := ui.ButtonBase(c).Padding(4, 12).Radius(6).Label("restart remote computer mirror").
			Tooltip("重新观看这个 host 窗口").Children(func() {
			ui.Text(c, "重新开始").FontSize(textSize(textInterface, 0)).TextColor(t.Text)
		})
		b.Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			if id := a.computer.remote.wantID; id != 0 {
				a.remoteComputerSelectWindow(id)
			}
		}
	})
}

// remoteComputerZoomControl is the same quiet capsule as the local mirror,
// operating on the remote picture's own zoom state.
func (a *App) remoteComputerZoomControl(c *ui.Context) {
	st := &a.computer.remote
	t := c.Theme()
	ui.Row(c).Absolute().Bottom(9).Right(9).Gap(1).Padding(2).Radius(11).
		AlignItems(ui.Center).Height(22).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).Children(func() {
		computerZoomButton(c, iconMinus, "remote computer zoom out", "缩小", func() {
			a.remoteComputerZoomBy(1 / 1.25)
		})
		percent := ui.ButtonBase(c).Height(18).MinWidth(38).Padding(0, 2).Radius(6).
			Label("remote computer zoom reset").Tooltip("适应窗口").Children(func() {
			ui.Text(c, fmt.Sprintf("%d%%", int(math.Round(float64(st.view.zoom)*100)))).
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if percent.Hovered() {
			percent.Background(t.SurfaceHover)
		}
		if percent.Clicked() {
			st.view.resetView()
		}
		computerZoomButton(c, iconPlus, "remote computer zoom in", "放大", func() {
			a.remoteComputerZoomBy(1.25)
		})
	})
}

func (a *App) remoteComputerZoomBy(factor float32) {
	v := &a.computer.remote.view
	if v.viewBox.W <= 0 || v.viewBox.H <= 0 {
		return
	}
	w, h := v.viewBox.W, v.viewBox.H
	v.zoomAt(w, h, w/2, h/2, factor)
	if v.zoom <= 1 {
		v.zoom, v.panX, v.panY = 1, 0, 0
	}
}

// remoteComputerInput maps pointer and key events through the same geometry
// as the local mirror and sends them to the host. Zoom and pan stay here:
// the host sees only the normalized result. Input is refused, in the panel's
// notice idiom, while the link is offline or no picture is watched.
func (a *App) remoteComputerInput(ev ui.InputEvent) bool {
	st := &a.computer.remote
	l := a.remoteChatLink()
	if l == nil || st.link != l || !a.remoteChatHealth().Online() {
		if remoteComputerInputKind(ev.Kind) {
			if a.remoteChatHealth().Connecting() {
				st.inputErr = "正在连接 host，暂时无法发送输入"
			} else {
				st.inputErr = "host 离线，无法发送输入"
			}
			return true
		}
		return false
	}
	if !st.watching || st.bitmap == nil || st.wantID == 0 {
		if remoteComputerInputKind(ev.Kind) {
			if st.wantID == 0 {
				st.inputErr = "尚未选择窗口，无法发送输入"
			} else {
				st.inputErr = "等待 host 的画面，暂时无法发送输入"
			}
			return true
		}
		return false
	}
	if a.remoteComputerStale() {
		// A stopped picture would send input to a window the panel can no
		// longer see; the overlay's restart is the only action then.
		return true
	}
	v := &st.view
	switch ev.Kind {
	case ui.InputZoom:
		if v.viewBox.W <= 0 || v.viewBox.H <= 0 {
			return false
		}
		v.zoomAt(v.viewBox.W, v.viewBox.H, ev.X, ev.Y, ev.Scale)
		return true
	case ui.InputScroll:
		if ev.Mods&ui.Super != 0 {
			if v.viewBox.W <= 0 || v.viewBox.H <= 0 {
				return false
			}
			factor := float32(1)
			if ev.Precise {
				factor = float32(math.Exp(float64(min(120, max(-120, -ev.DY))) * 0.01))
			} else if ev.DY < 0 {
				factor = 1.25
			} else if ev.DY > 0 {
				factor = 0.8
			}
			v.zoomAt(v.viewBox.W, v.viewBox.H, ev.X, ev.Y, factor)
			return true
		}
		if !computerPointInBox(v.viewBox, ev.X, ev.Y) {
			return false
		}
		picture := v.inputPicture()
		x, y, ok := computerNormalizedPoint(picture, ev.X, ev.Y)
		if !ok {
			return false
		}
		a.queueRemoteComputerInput("computer.scroll", map[string]any{
			"x": x, "y": y,
			"dx": remoteComputerUnitDelta(float64(ev.DX) / float64(picture.W)),
			"dy": remoteComputerUnitDelta(float64(ev.DY) / float64(picture.H)),
		})
		return true
	case ui.InputPointerDown:
		if ev.Button == 0 && v.zoom > 1 && v.viewBox.W > 0 && v.viewBox.H > 0 {
			v.drag, v.dragMoved = true, false
			v.dragButton, v.dragClicks = ev.Button, max(1, ev.Clicks)
			v.downX, v.downY = ev.X, ev.Y
			v.lastX, v.lastY = ev.X, ev.Y
			return true
		}
		x, y, ok := computerNormalizedPoint(v.inputPicture(), ev.X, ev.Y)
		if !ok {
			return false
		}
		a.queueRemoteComputerInput("computer.click", map[string]any{
			"x": x, "y": y,
			"button": computerButtonName(ev.Button),
			"clicks": max(1, ev.Clicks),
		})
		return true
	case ui.InputPointerMove:
		if !v.drag {
			return false
		}
		if !v.dragMoved {
			if max(ev.X-v.downX, v.downX-ev.X) <= computerPanSlop &&
				max(ev.Y-v.downY, v.downY-ev.Y) <= computerPanSlop {
				return true
			}
			v.dragMoved = true
			v.lastX, v.lastY = v.downX, v.downY
		}
		v.panX += ev.X - v.lastX
		v.panY += ev.Y - v.lastY
		v.lastX, v.lastY = ev.X, ev.Y
		v.constrain(v.viewBox.W, v.viewBox.H)
		return true
	case ui.InputPointerUp:
		if !v.drag || ev.Button != v.dragButton {
			return false
		}
		moved := v.dragMoved
		button, clicks := v.dragButton, v.dragClicks
		v.drag, v.dragMoved = false, false
		v.dragButton, v.dragClicks = 0, 0
		if ev.Canceled || moved {
			return true
		}
		x, y, ok := computerNormalizedPoint(v.inputPicture(), v.downX, v.downY)
		if !ok {
			return true
		}
		a.queueRemoteComputerInput("computer.click", map[string]any{
			"x": x, "y": y,
			"button": computerButtonName(button),
			"clicks": clicks,
		})
		return true
	case ui.InputKeyDown:
		combo, ok := remoteComputerKeyCombo(ev)
		if !ok {
			return false
		}
		a.queueRemoteComputerInput("computer.keys", map[string]any{
			"keys": []string{combo},
		})
		return true
	case ui.InputText:
		if strings.TrimFunc(ev.Text, func(r rune) bool { return r < 0x20 || r == 0x7f }) == "" {
			return false
		}
		text := remoteComputerTypeText(ev.Text)
		if text == "" {
			return false
		}
		a.queueRemoteComputerInput("computer.type", map[string]any{
			"text":  text,
			"enter": false,
		})
		return true
	}
	return false
}

// remoteComputerInputKind says whether an event is input the panel should
// claim while it cannot send it, so it cannot fall through to another
// control.
func remoteComputerInputKind(kind ui.InputKind) bool {
	switch kind {
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputScroll, ui.InputZoom,
		ui.InputKeyDown, ui.InputText:
		return true
	}
	return false
}

// queueRemoteComputerInput sends one input request through the ordered
// queue, so it cannot overtake the watch that enables it. A refused request
// becomes the panel's notice.
func (a *App) queueRemoteComputerInput(method string, params map[string]any) {
	st := &a.computer.remote
	l := st.link
	if l == nil {
		return
	}
	if st.inputErr != "" {
		st.inputErr = ""
		// Removing the notice shifts the mirror's element id, which drops
		// the runtime's focus; the click that cleared it keeps the keys.
		st.wantFocus = true
	}
	caller := a.remoteComputerCaller(l)
	a.remoteComputerRequests().push(func() {
		if err := caller(method, params, nil); err != nil {
			a.submit(func() { a.noteRemoteComputerInputError(err) })
		}
	})
}

func (a *App) noteRemoteComputerInputError(err error) {
	st := &a.computer.remote
	if st.link == nil {
		return
	}
	st.inputErr = err.Error()
	st.wantFocus = true
}

// remoteComputerKeyCombo maps one key press onto the host's allowlist. Named
// keys go bare; a letter, digit or symbol needs a command, control or option
// modifier to be a shortcut, because plain typing travels as text.
func remoteComputerKeyCombo(ev ui.InputEvent) (string, bool) {
	name := ""
	switch ev.Key {
	case ui.KeyEnter:
		name = "enter"
	case ui.KeyEscape:
		name = "esc"
	case ui.KeyTab:
		if ev.Mods&^ui.Shift != 0 {
			return "", false
		}
		if ev.Mods&ui.Shift != 0 {
			return "shift+tab", true
		}
		return "tab", true
	case ui.KeyBackspace:
		name = "backspace"
	case ui.KeyDelete:
		name = "delete"
	case ui.KeyHome:
		name = "home"
	case ui.KeyEnd:
		name = "end"
	case ui.KeyPageUp:
		name = "pageup"
	case ui.KeyPageDown:
		name = "pagedown"
	case ui.KeyUp:
		name = "up"
	case ui.KeyDown:
		name = "down"
	case ui.KeyLeft:
		name = "left"
	case ui.KeyRight:
		name = "right"
	}
	if name != "" {
		if ev.Mods != 0 {
			return "", false
		}
		return name, true
	}
	base, ok := remoteComputerKeyBase(ev.Key)
	if !ok || ev.Mods == 0 {
		return "", false
	}
	var parts []string
	if ev.Mods&ui.Super != 0 {
		parts = append(parts, "cmd")
	}
	if ev.Mods&ui.Ctrl != 0 {
		parts = append(parts, "ctrl")
	}
	if ev.Mods&ui.Alt != 0 {
		parts = append(parts, "alt")
	}
	if ev.Mods&ui.Shift != 0 {
		parts = append(parts, "shift")
	}
	parts = append(parts, base)
	return strings.Join(parts, "+"), true
}

// remoteComputerKeyBase names the single-character keys ParseKeyCombo
// accepts, in the unshifted form its virtual-key map is built around.
func remoteComputerKeyBase(key ui.Key) (string, bool) {
	switch key {
	case ui.KeyA:
		return "a", true
	case ui.KeyB:
		return "b", true
	case ui.KeyC:
		return "c", true
	case ui.KeyD:
		return "d", true
	case ui.KeyE:
		return "e", true
	case ui.KeyF:
		return "f", true
	case ui.KeyG:
		return "g", true
	case ui.KeyH:
		return "h", true
	case ui.KeyI:
		return "i", true
	case ui.KeyJ:
		return "j", true
	case ui.KeyK:
		return "k", true
	case ui.KeyL:
		return "l", true
	case ui.KeyM:
		return "m", true
	case ui.KeyN:
		return "n", true
	case ui.KeyO:
		return "o", true
	case ui.KeyP:
		return "p", true
	case ui.KeyQ:
		return "q", true
	case ui.KeyR:
		return "r", true
	case ui.KeyS:
		return "s", true
	case ui.KeyT:
		return "t", true
	case ui.KeyU:
		return "u", true
	case ui.KeyV:
		return "v", true
	case ui.KeyW:
		return "w", true
	case ui.KeyX:
		return "x", true
	case ui.KeyY:
		return "y", true
	case ui.KeyZ:
		return "z", true
	case ui.Key0:
		return "0", true
	case ui.Key1:
		return "1", true
	case ui.Key2:
		return "2", true
	case ui.Key3:
		return "3", true
	case ui.Key4:
		return "4", true
	case ui.Key5:
		return "5", true
	case ui.Key6:
		return "6", true
	case ui.Key7:
		return "7", true
	case ui.Key8:
		return "8", true
	case ui.Key9:
		return "9", true
	case ui.KeyMinus:
		return "-", true
	case ui.KeyEqual:
		return "=", true
	case ui.KeyComma:
		return ",", true
	case ui.KeyPeriod:
		return ".", true
	case ui.KeySlash:
		return "/", true
	case ui.KeySemicolon:
		return ";", true
	case ui.KeyQuote:
		return "'", true
	case ui.KeyBracketLeft:
		return "[", true
	case ui.KeyBracketRight:
		return "]", true
	case ui.KeyBackslash:
		return "\\", true
	case ui.KeyBackquote:
		return "`", true
	}
	return "", false
}

// remoteComputerTypeText bounds one computer.type to the protocol's limit
// without splitting a UTF-8 rune.
func remoteComputerTypeText(text string) string {
	if len(text) <= remote.MaxComputerTypeBytes {
		return text
	}
	b := []byte(text)[:remote.MaxComputerTypeBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func remoteComputerUnitDelta(v float64) float64 {
	return min(1, max(-1, v))
}
