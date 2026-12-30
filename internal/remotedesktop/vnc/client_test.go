package vnc

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	rd "jijm/internal/remotedesktop"
)

type spyPresenter struct {
	mu    sync.Mutex
	w, h  int
	last  []byte
	frame chan struct{}
}

func (p *spyPresenter) NativeView() uintptr        { return 0 }
func (p *spyPresenter) SetScaleMode(rd.ScaleMode)  {}
func (p *spyPresenter) SetBackingScale(float64)    {}
func (p *spyPresenter) FallbackBitmap() *ui.Bitmap { return nil }
func (p *spyPresenter) Close()                     {}
func (p *spyPresenter) FrameSize() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h
}
func (p *spyPresenter) PresentBGRA(src []byte, w, h, _ int, _ rd.DirtyRect) {
	p.mu.Lock()
	p.w, p.h = w, h
	p.last = append([]byte(nil), src...)
	p.mu.Unlock()
	select {
	case p.frame <- struct{}{}:
	default:
	}
}

func TestVNCDESEncryptDeterminism(t *testing.T) {
	ch := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	a, err := vncDESEncrypt("secret", ch)
	if err != nil {
		t.Fatalf("vncDESEncrypt: %v", err)
	}
	b, err := vncDESEncrypt("secret", ch)
	if err != nil || !bytes.Equal(a, b) || len(a) != 16 {
		t.Fatalf("unexpected DES output")
	}
	c, _ := vncDESEncrypt("other", ch)
	if bytes.Equal(a, c) {
		t.Fatalf("different passwords produced identical DES response")
	}
}

func TestVNCHandshakeAndZRLEFrame(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()

	clipCh := make(chan string, 1)
	go func() {
		conn := serverConn
		defer conn.Close()

		// 1. Version
		_, _ = conn.Write([]byte("RFB 003.008\n"))
		var cv [12]byte
		_, _ = io.ReadFull(conn, cv[:])

		// 2. Security: None
		_, _ = conn.Write([]byte{1, secNone})
		var chosen [1]byte
		_, _ = io.ReadFull(conn, chosen[:])
		_, _ = conn.Write([]byte{0, 0, 0, 0}) // OK

		// 3. ClientInit
		var ci [1]byte
		_, _ = io.ReadFull(conn, ci[:])

		// 4. ServerInit (4x2 desktop)
		var si [24]byte
		binary.BigEndian.PutUint16(si[0:2], 4)
		binary.BigEndian.PutUint16(si[2:4], 2)
		_, _ = conn.Write(si[:])

		// 5. Consume SetPixelFormat (20B) + SetEncodings (4 + 4*4 = 20B) + FBURequest (10B)
		_, _ = io.CopyN(io.Discard, conn, 50)

		// 6. Send FramebufferUpdate with 1 ZRLE solid-color tile (BGRA = 0x10, 0x20, 0x30)
		var zraw bytes.Buffer
		zw := zlib.NewWriter(&zraw)
		_, _ = zw.Write([]byte{1, 0x10, 0x20, 0x30}) // subencoding=1 (solid), BGR
		_ = zw.Flush()

		var fbu bytes.Buffer
		fbu.Write([]byte{0, 0}) // FramebufferUpdate
		_ = binary.Write(&fbu, binary.BigEndian, uint16(1))
		_ = binary.Write(&fbu, binary.BigEndian, uint16(0))
		_ = binary.Write(&fbu, binary.BigEndian, uint16(0))
		_ = binary.Write(&fbu, binary.BigEndian, uint16(4))
		_ = binary.Write(&fbu, binary.BigEndian, uint16(2))
		_ = binary.Write(&fbu, binary.BigEndian, encZRLE)
		_ = binary.Write(&fbu, binary.BigEndian, uint32(zraw.Len()))
		fbu.Write(zraw.Bytes())
		_, _ = conn.Write(fbu.Bytes())

		// Consume incremental FBURequest (10B) before sending ServerCutText so net.Pipe doesn't deadlock.
		_, _ = io.CopyN(io.Discard, conn, 10)

		// 7. Send ServerCutText
		cut := "hello-vnc"
		var sc [8]byte
		sc[0] = 3
		binary.BigEndian.PutUint32(sc[4:8], uint32(len(cut)))
		_, _ = conn.Write(sc[:])
		_, _ = conn.Write([]byte(cut))

		// Keep open briefly
		time.Sleep(200 * time.Millisecond)
	}()

	pres := &spyPresenter{frame: make(chan struct{}, 2)}
	sess := startSessionWithConn(clientConn, rd.ConnectConfig{
		Protocol: rd.ProtocolVNC,
		Host:     "pipe",
		Port:     5900,
	}, pres, rd.Callbacks{
		OnClipboard: func(text string) { clipCh <- text },
	}, true)
	defer sess.Close()

	select {
	case <-pres.frame:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ZRLE frame")
	}

	pres.mu.Lock()
	if pres.w != 4 || pres.h != 2 || len(pres.last) != 32 {
		t.Fatalf("unexpected frame dims %dx%d len=%d", pres.w, pres.h, len(pres.last))
	}
	if pres.last[0] != 0x10 || pres.last[1] != 0x20 || pres.last[2] != 0x30 || pres.last[3] != 0xFF {
		t.Fatalf("unexpected BGRA pixel: %x %x %x %x", pres.last[0], pres.last[1], pres.last[2], pres.last[3])
	}
	pres.mu.Unlock()

	select {
	case got := <-clipCh:
		if got != "hello-vnc" {
			t.Fatalf("clipboard got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for VNC clipboard")
	}
}
