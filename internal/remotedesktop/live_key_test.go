//go:build darwin

package remotedesktop

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type liveCapturePresenter struct {
	mu   sync.Mutex
	w, h int
	rgba []byte
	has  bool
}

func (p *liveCapturePresenter) NativeView() uintptr { return 0 }
func (p *liveCapturePresenter) PresentBGRA(src []byte, w, h, stride int, _ DirtyRect) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w <= 0 || h <= 0 || len(src) < stride*h {
		return
	}
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			si := y*stride + x*4
			di := y*w*4 + x*4
			out[di+0] = src[si+2]
			out[di+1] = src[si+1]
			out[di+2] = src[si+0]
			out[di+3] = 0xff
		}
	}
	p.w, p.h, p.rgba, p.has = w, h, out, true
}
func (p *liveCapturePresenter) SetScaleMode(ScaleMode)  {}
func (p *liveCapturePresenter) SetBackingScale(float64) {}
func (p *liveCapturePresenter) FrameSize() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h
}
func (p *liveCapturePresenter) FallbackBitmap() *ui.Bitmap { return nil }
func (p *liveCapturePresenter) Close()                     {}
func (p *liveCapturePresenter) save(path string) bool {
	p.mu.Lock()
	if !p.has || p.w == 0 || p.h == 0 {
		p.mu.Unlock()
		return false
	}
	w, h, rgba := p.w, p.h, append([]byte(nil), p.rgba...)
	p.mu.Unlock()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			im.SetRGBA(x, y, color.RGBA{rgba[i], rgba[i+1], rgba[i+2], 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return png.Encode(f, im) == nil
}

// Live end-to-end keyboard check against a real RDP server. Skipped unless
// JIJM_LIVE_RDP=1 and the host/password/fingerprint are supplied.
func TestLiveRDPKeyboardTyping(t *testing.T) {
	if os.Getenv("JIJM_LIVE_RDP") != "1" {
		t.Skip("set JIJM_LIVE_RDP=1 with JIJM_RDP_HOST/JIJM_RDP_USER/JIJM_RDP_PASS/JIJM_RDP_FP to run")
	}
	host := os.Getenv("JIJM_RDP_HOST")
	user := os.Getenv("JIJM_RDP_USER")
	password := os.Getenv("JIJM_RDP_PASS")
	fp := os.Getenv("JIJM_RDP_FP")
	if host == "" || user == "" || password == "" {
		t.Fatal("missing live RDP env vars")
	}
	pres := &liveCapturePresenter{}
	connected := make(chan struct{}, 1)
	var stateMu sync.Mutex
	var stateErr string
	sess, err := StartRDPSession(ConnectConfig{
		Protocol:      ProtocolRDP,
		Host:          host,
		Port:          3389,
		Username:      user,
		Password:      password,
		Width:         1854,
		Height:        1038,
		Scale:         1.0,
		TrustedCertFP: fp,
	}, pres, Callbacks{
		OnState: func(st State, msg string) {
			stateMu.Lock()
			if st == StateError {
				stateErr = msg
			}
			stateMu.Unlock()
			if st == StateConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
			t.Logf("rdp state: %s %s", st, msg)
		},
		OnCertPrompt: func(p CertPrompt) { t.Logf("cert prompt fp=%s mismatch=%v", p.Fingerprint, p.Mismatch) },
		OnFrame:      func(w, h int) {},
	})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	defer sess.Close()
	select {
	case <-connected:
	case <-time.After(25 * time.Second):
		stateMu.Lock()
		t.Fatalf("timed out waiting for RDP connect: %s", stateErr)
	}
	time.Sleep(800 * time.Millisecond)
	pres.save("/tmp/rdp_live_before.png")

	keyDown := func(sc uint16, ext bool) {
		sess.SendKey(sc, ext, 0, true)
		time.Sleep(18 * time.Millisecond)
	}
	keyUp := func(sc uint16, ext bool) {
		sess.SendKey(sc, ext, 0, false)
		time.Sleep(18 * time.Millisecond)
	}
	tap := func(sc uint16, ext bool) {
		keyDown(sc, ext)
		keyUp(sc, ext)
	}
	// Clean up windows left by earlier manual/live checks. The remote Windows
	// input layout must be English (not Pinyin IME), otherwise IME composition
	// rewrites the typed text in Notepad and this test is not meaningful.
	keyDown(0x38, false) // Alt
	tap(0x3E, false)     // F4
	keyUp(0x38, false)
	time.Sleep(600 * time.Millisecond)
	tap(0x31, false) // N = don't save, if a save prompt opened
	time.Sleep(400 * time.Millisecond)
	tap(0x1C, false) // Enter dismisses any leftover error box
	time.Sleep(400 * time.Millisecond)

	// Open Run and start Notepad.
	keyDown(0x5B, true)
	time.Sleep(150 * time.Millisecond)
	tap(0x13, false) // R
	time.Sleep(150 * time.Millisecond)
	keyUp(0x5B, true)
	time.Sleep(1400 * time.Millisecond)
	for _, sc := range []uint16{0x31, 0x18, 0x14, 0x12, 0x19, 0x1E, 0x20} { // notepad
		tap(sc, false)
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	pres.save("/tmp/rdp_live_notepad_word.png")
	tap(0x1C, false) // Enter
	time.Sleep(1800 * time.Millisecond)
	pres.save("/tmp/rdp_live_opened.png")

	// Clear any existing Notepad tab content: Ctrl+A then Delete.
	keyDown(0x1D, false)
	time.Sleep(40 * time.Millisecond)
	tap(0x1E, false)
	time.Sleep(40 * time.Millisecond)
	keyUp(0x1D, false)
	time.Sleep(80 * time.Millisecond)
	tap(0x53, true)
	time.Sleep(120 * time.Millisecond)

	typeSlow := func(sc uint16) {
		tap(sc, false)
		time.Sleep(35 * time.Millisecond)
	}
	shiftSlow := func(sc uint16) {
		keyDown(0x2A, false)
		time.Sleep(25 * time.Millisecond)
		tap(sc, false)
		time.Sleep(35 * time.Millisecond)
		keyUp(0x2A, false)
	}
	// hello WORLD 123 !@#$%^&*()
	for _, sc := range []uint16{0x23, 0x12, 0x26, 0x26, 0x18} {
		typeSlow(sc)
	}
	typeSlow(0x39)
	for _, sc := range []uint16{0x11, 0x18, 0x13, 0x26, 0x20} {
		shiftSlow(sc)
	}
	typeSlow(0x39)
	for _, sc := range []uint16{0x02, 0x03, 0x04} {
		typeSlow(sc)
	}
	typeSlow(0x39)
	for _, sc := range []uint16{0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B} {
		shiftSlow(sc)
	}
	tap(0x1C, false) // Enter
	time.Sleep(150 * time.Millisecond)
	// line2, backspace twice -> lin, Left, X -> liXn, then up/down arrows.
	for _, sc := range []uint16{0x26, 0x17, 0x31, 0x12, 0x03} {
		typeSlow(sc)
	}
	tap(0x0E, false)
	time.Sleep(60 * time.Millisecond)
	tap(0x0E, false)
	time.Sleep(60 * time.Millisecond)
	tap(0x4B, true) // Left
	time.Sleep(80 * time.Millisecond)
	typeSlow(0x2D)  // X
	typeSlow(0x31)  // n
	tap(0x4D, true) // Right
	time.Sleep(80 * time.Millisecond)
	tap(0x48, true) // Up
	time.Sleep(80 * time.Millisecond)
	tap(0x50, true) // Down
	time.Sleep(80 * time.Millisecond)
	// Hold/repeat: three KeyPressed without a release, then one release.
	keyDown(0x1E, false)
	time.Sleep(50 * time.Millisecond)
	keyDown(0x1E, false)
	time.Sleep(50 * time.Millisecond)
	keyDown(0x1E, false)
	time.Sleep(50 * time.Millisecond)
	keyUp(0x1E, false)
	time.Sleep(300 * time.Millisecond)
	pres.save("/tmp/rdp_live_typed.png")
	pres.save("/tmp/rdp_live_typed.png")
	t.Log("captured /tmp/rdp_live_typed.png")
	// Close Notepad (declining save) so the remote desktop is left tidy.
	keyDown(0x38, false)
	tap(0x3E, false)
	keyUp(0x38, false)
	time.Sleep(700 * time.Millisecond)
	tap(0x31, false)
	time.Sleep(300 * time.Millisecond)
}
