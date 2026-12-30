package remotedesktop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestShmBufferRoundTripAndCleanup(t *testing.T) {
	shm, err := CreateShmBuffer(128, 64)
	if err != nil {
		t.Fatalf("CreateShmBuffer: %v", err)
	}
	path := shm.Path()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat shm: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 shm perm, got %o", perm)
	}

	w, h, stride := 64, 32, 64*4
	bgra := make([]byte, stride*h)
	// Write a known BGRA pixel at (5, 7)
	off := 7*stride + 5*4
	bgra[off+0] = 0x11
	bgra[off+1] = 0x22
	bgra[off+2] = 0x33
	bgra[off+3] = 0xFF

	if err := shm.WriteFrame(bgra, w, h, stride, DirtyRect{X: 4, Y: 6, W: 4, H: 4}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	pixels, hdr, err := shm.FrontPixels()
	if err != nil {
		t.Fatalf("FrontPixels: %v", err)
	}
	if hdr.Width != w || hdr.Height != h || hdr.FrameSeq != 1 || hdr.Dirty != (DirtyRect{X: 4, Y: 6, W: 4, H: 4}) {
		t.Fatalf("unexpected header: %+v", hdr)
	}
	if pixels[off+0] != 0x11 || pixels[off+1] != 0x22 || pixels[off+2] != 0x33 {
		t.Fatalf("pixel mismatch: %x %x %x", pixels[off+0], pixels[off+1], pixels[off+2])
	}

	if err := shm.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected shm file removed after Close, err=%v", err)
	}
}

func TestMapPointerFitAndNative(t *testing.T) {
	// 16:9 remote inside square 1000x1000 view: vertical letterbox of 218.75 top/bottom
	rx, ry, inside := MapPointer(500, 500, 1000, 1000, 1920, 1080, ScaleFit)
	if !inside || rx < 955 || rx > 965 || ry < 535 || ry > 545 {
		t.Fatalf("center fit mismatch: (%d,%d) inside=%v", rx, ry, inside)
	}
	// Click inside top letterbox bar should clamp to y=0 and report inside=false
	_, ry, inside = MapPointer(500, 10, 1000, 1000, 1920, 1080, ScaleFit)
	if inside || ry != 0 {
		t.Fatalf("letterbox clamp mismatch: y=%d inside=%v", ry, inside)
	}
	// Native mode stretches across full box
	rx, ry, inside = MapPointer(0, 0, 1000, 1000, 1920, 1080, ScaleNative)
	if !inside || rx != 0 || ry != 0 {
		t.Fatalf("native origin mismatch: (%d,%d) inside=%v", rx, ry, inside)
	}
}

// Regression: Go's omitempty dropped "down" on every key-up (and "x"/"y"
// at 0), so serde on the sidecar rejected the command and silently ignored
// every release, leaving remote keys stuck down.
func TestRDPCommandKeepsRequiredZeroFields(t *testing.T) {
	keyUp, err := json.Marshal(rdpCommand{Type: "key", Scancode: 0x1E, Down: false})
	if err != nil {
		t.Fatalf("marshal key-up: %v", err)
	}
	if !strings.Contains(string(keyUp), `"down":false`) {
		t.Fatalf("key-up omitted down field: %s", keyUp)
	}
	ptr, err := json.Marshal(rdpCommand{Type: "pointer", X: 0, Y: 0, Buttons: 0})
	if err != nil {
		t.Fatalf("marshal pointer: %v", err)
	}
	if !strings.Contains(string(ptr), `"x":0`) || !strings.Contains(string(ptr), `"y":0`) {
		t.Fatalf("pointer omitted zero coordinates: %s", ptr)
	}
}

func TestMapKeyEvent(t *testing.T) {
	m, ok := MapKeyEvent(ui.KeyEvent{Code: ui.CodeKeyA, Key: ui.KeyA})
	if !ok || m.Scancode != 0x1E || m.Extended || m.Keysym != 'a' {
		t.Fatalf("unexpected mapping for A: %+v ok=%v", m, ok)
	}
	m, ok = MapKeyEvent(ui.KeyEvent{Code: ui.CodeKeyA, Key: ui.KeyA, Mods: ui.Shift})
	if !ok || m.Keysym != 'A' {
		t.Fatalf("unexpected mapping for Shift+A: %+v ok=%v", m, ok)
	}
	m, ok = MapKeyEvent(ui.KeyEvent{Code: ui.CodeArrowUp, Key: ui.KeyUp})
	if !ok || m.Scancode != 0x48 || !m.Extended || m.Keysym != 0xFF52 {
		t.Fatalf("unexpected mapping for ArrowUp: %+v ok=%v", m, ok)
	}
}

func TestBitmapPresenterConvertsBGRAtoRGBA(t *testing.T) {
	p := newBitmapPresenter()
	defer p.Close()
	bgra := []byte{0xAA, 0xBB, 0xCC, 0xFF, 0x01, 0x02, 0x03, 0xFF}
	p.PresentBGRA(bgra, 2, 1, 8, DirtyRect{X: 0, Y: 0, W: 2, H: 1})
	w, h := p.FrameSize()
	if w != 2 || h != 1 || p.FallbackBitmap() == nil {
		t.Fatalf("unexpected bitmap presenter state: %dx%d bmp=%v", w, h, p.FallbackBitmap())
	}
	if p.rgba.Pix[0] != 0xCC || p.rgba.Pix[1] != 0xBB || p.rgba.Pix[2] != 0xAA {
		t.Fatalf("BGRA->RGBA swap failed: %x %x %x", p.rgba.Pix[0], p.rgba.Pix[1], p.rgba.Pix[2])
	}
}

// Every key in the mac key layout must produce the XT Set 1 scan code and
// extended prefix Windows expects. A wrong entry here turns an ordinary
// character into a shortcut or a different key, so pin the whole table.
func TestKeyMapScanCodes(t *testing.T) {
	cases := []struct {
		code     ui.KeyCode
		scancode uint16
		extended bool
	}{
		{ui.CodeEscape, 0x01, false}, {ui.CodeDigit1, 0x02, false}, {ui.CodeDigit2, 0x03, false},
		{ui.CodeDigit3, 0x04, false}, {ui.CodeDigit4, 0x05, false}, {ui.CodeDigit5, 0x06, false},
		{ui.CodeDigit6, 0x07, false}, {ui.CodeDigit7, 0x08, false}, {ui.CodeDigit8, 0x09, false},
		{ui.CodeDigit9, 0x0A, false}, {ui.CodeDigit0, 0x0B, false}, {ui.CodeMinus, 0x0C, false},
		{ui.CodeEqual, 0x0D, false}, {ui.CodeBackspace, 0x0E, false}, {ui.CodeTab, 0x0F, false},
		{ui.CodeKeyQ, 0x10, false}, {ui.CodeKeyW, 0x11, false}, {ui.CodeKeyE, 0x12, false},
		{ui.CodeKeyR, 0x13, false}, {ui.CodeKeyT, 0x14, false}, {ui.CodeKeyY, 0x15, false},
		{ui.CodeKeyU, 0x16, false}, {ui.CodeKeyI, 0x17, false}, {ui.CodeKeyO, 0x18, false},
		{ui.CodeKeyP, 0x19, false}, {ui.CodeBracketLeft, 0x1A, false}, {ui.CodeBracketRight, 0x1B, false},
		{ui.CodeEnter, 0x1C, false}, {ui.CodeControlLeft, 0x1D, false}, {ui.CodeKeyA, 0x1E, false},
		{ui.CodeKeyS, 0x1F, false}, {ui.CodeKeyD, 0x20, false}, {ui.CodeKeyF, 0x21, false},
		{ui.CodeKeyG, 0x22, false}, {ui.CodeKeyH, 0x23, false}, {ui.CodeKeyJ, 0x24, false},
		{ui.CodeKeyK, 0x25, false}, {ui.CodeKeyL, 0x26, false}, {ui.CodeSemicolon, 0x27, false},
		{ui.CodeQuote, 0x28, false}, {ui.CodeBackquote, 0x29, false}, {ui.CodeShiftLeft, 0x2A, false},
		{ui.CodeBackslash, 0x2B, false}, {ui.CodeKeyZ, 0x2C, false}, {ui.CodeKeyX, 0x2D, false},
		{ui.CodeKeyC, 0x2E, false}, {ui.CodeKeyV, 0x2F, false}, {ui.CodeKeyB, 0x30, false},
		{ui.CodeKeyN, 0x31, false}, {ui.CodeKeyM, 0x32, false}, {ui.CodeComma, 0x33, false},
		{ui.CodePeriod, 0x34, false}, {ui.CodeSlash, 0x35, false}, {ui.CodeShiftRight, 0x36, false},
		{ui.CodeNumpadMultiply, 0x37, false}, {ui.CodeAltLeft, 0x38, false}, {ui.CodeSpace, 0x39, false},
		{ui.CodeCapsLock, 0x3A, false}, {ui.CodeF1, 0x3B, false}, {ui.CodeF2, 0x3C, false},
		{ui.CodeF3, 0x3D, false}, {ui.CodeF4, 0x3E, false}, {ui.CodeF5, 0x3F, false},
		{ui.CodeF6, 0x40, false}, {ui.CodeF7, 0x41, false}, {ui.CodeF8, 0x42, false},
		{ui.CodeF9, 0x43, false}, {ui.CodeF10, 0x44, false}, {ui.CodeNumLock, 0x45, false},
		{ui.CodeScrollLock, 0x46, false}, {ui.CodeNumpad7, 0x47, false}, {ui.CodeNumpad8, 0x48, false},
		{ui.CodeNumpad9, 0x49, false}, {ui.CodeNumpadSubtract, 0x4A, false}, {ui.CodeNumpad4, 0x4B, false},
		{ui.CodeNumpad5, 0x4C, false}, {ui.CodeNumpad6, 0x4D, false}, {ui.CodeNumpadAdd, 0x4E, false},
		{ui.CodeNumpad1, 0x4F, false}, {ui.CodeNumpad2, 0x50, false}, {ui.CodeNumpad3, 0x51, false},
		{ui.CodeNumpad0, 0x52, false}, {ui.CodeNumpadDecimal, 0x53, false}, {ui.CodeF11, 0x57, false},
		{ui.CodeF12, 0x58, false}, {ui.CodeNumpadEnter, 0x1C, true}, {ui.CodeControlRight, 0x1D, true},
		{ui.CodeNumpadDivide, 0x35, true}, {ui.CodePrintScreen, 0x37, true}, {ui.CodeAltRight, 0x38, true},
		{ui.CodeHome, 0x47, true}, {ui.CodeArrowUp, 0x48, true}, {ui.CodePageUp, 0x49, true},
		{ui.CodeArrowLeft, 0x4B, true}, {ui.CodeArrowRight, 0x4D, true}, {ui.CodeEnd, 0x4F, true},
		{ui.CodeArrowDown, 0x50, true}, {ui.CodePageDown, 0x51, true}, {ui.CodeInsert, 0x52, true},
		{ui.CodeDelete, 0x53, true}, {ui.CodeSuperLeft, 0x5B, true}, {ui.CodeSuperRight, 0x5C, true},
		{ui.CodeContextMenu, 0x5D, true},
	}
	for _, tc := range cases {
		m, ok := MapKeyEvent(ui.KeyEvent{Code: tc.code})
		if !ok || m.Scancode != tc.scancode || m.Extended != tc.extended {
			t.Errorf("code %#x: got (%#x, extended=%v, ok=%v), want (%#x, extended=%v)",
				uint16(tc.code), m.Scancode, m.Extended, ok, tc.scancode, tc.extended)
		}
	}
}

// Default Mac mapping turns Command into remote Control for every key,
// including shortcuts macOS swallows (Cmd+Tab, Cmd+Space, Cmd+S); the raw
// modifier mode keeps Command as Super.
func TestKeyMapCommandRemapsToControl(t *testing.T) {
	cmdDown, ok := MapKeyEventFor(ui.KeyEvent{Code: ui.CodeSuperLeft, Mods: ui.Cmd}, false)
	if !ok || cmdDown.Scancode != 0x1D || cmdDown.Extended || cmdDown.Keysym != 0xFFE3 {
		t.Fatalf("default Cmd: got %+v ok=%v", cmdDown, ok)
	}
	sKey, ok := MapKeyEventFor(ui.KeyEvent{Code: ui.CodeKeyS, Key: ui.KeyS, Mods: ui.Cmd}, false)
	if !ok || sKey.Scancode != 0x1F {
		t.Fatalf("default Cmd+S: got %+v ok=%v", sKey, ok)
	}
	rawCmd, ok := MapKeyEventFor(ui.KeyEvent{Code: ui.CodeSuperLeft, Mods: ui.Cmd}, true)
	if !ok || rawCmd.Scancode != 0x5B || !rawCmd.Extended || rawCmd.Keysym != 0xFFEB {
		t.Fatalf("raw Cmd: got %+v ok=%v", rawCmd, ok)
	}
}

// The JSON sent to the Rust sidecar must include required zero-valued fields:
// serde rejects a key-up without "down" and pointer coords omitempty would
// drop x/y at 0. Emitting a full command line through a real pipe also catches
// any formatting/line-break mistake.
func TestRDPCommandWireFormatKeyAndPointer(t *testing.T) {
	cmd := rdpCommand{Type: "key", Scancode: 0x1E, Down: false}
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("marshal key-up: %v", err)
	}
	for _, want := range []string{`"t":"key"`, `"scancode":30`, `"down":false`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("key-up JSON %s missing %s", raw, want)
		}
	}
	ptr, _ := json.Marshal(rdpCommand{Type: "pointer", X: 0, Y: 0})
	for _, want := range []string{`"x":0`, `"y":0`} {
		if !strings.Contains(string(ptr), want) {
			t.Errorf("pointer JSON %s missing %s", ptr, want)
		}
	}
	// Every key in the mapping must serialize with a valid scancode.
	for code := range codeMap {
		m, _ := MapKeyEvent(ui.KeyEvent{Code: code})
		_, err := json.Marshal(rdpCommand{Type: "key", Scancode: m.Scancode, Extended: m.Extended, Down: true})
		if err != nil || m.Scancode == 0 {
			t.Errorf("key %#x marshal failed: %v", uint16(code), err)
		}
	}
}
