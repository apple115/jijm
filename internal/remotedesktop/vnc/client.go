package vnc

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/des"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	rd "jijm/internal/remotedesktop"
)

const (
	encRaw         int32 = 0
	encCopyRect    int32 = 1
	encZRLE        int32 = 16
	encDesktopSize int32 = -223

	secInvalid uint8 = 0
	secNone    uint8 = 1
	secVNCAuth uint8 = 2
)

type Session struct {
	mu          sync.Mutex
	conn        net.Conn
	w           *bufio.Writer
	presenter   rd.SurfacePresenter
	cb          rd.Callbacks
	closed      bool
	pressedKeys map[uint32]struct{}

	fb   []byte // BGRA8888 framebuffer
	fbW  int
	fbH  int
	zbuf *bytes.Buffer
	zr   io.ReadCloser
}

func StartSession(cfg rd.ConnectConfig, presenter rd.SurfacePresenter, cb rd.Callbacks) (*Session, error) {
	if cb.OnState != nil {
		cb.OnState(rd.StateConnecting, "")
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("无法连接 VNC %s：%w", addr, err)
	}
	return startSessionWithConn(conn, cfg, presenter, cb, false), nil
}

func startSessionWithConn(conn net.Conn, cfg rd.ConnectConfig, presenter rd.SurfacePresenter, cb rd.Callbacks, emitConnecting bool) *Session {
	if emitConnecting && cb.OnState != nil {
		cb.OnState(rd.StateConnecting, "")
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	s := &Session{
		conn:        conn,
		w:           bufio.NewWriterSize(conn, 16<<10),
		presenter:   presenter,
		cb:          cb,
		pressedKeys: make(map[uint32]struct{}),
		zbuf:        &bytes.Buffer{},
	}
	go s.run(cfg)
	return s
}

func (s *Session) run(cfg rd.ConnectConfig) {
	defer func() {
		_ = s.Close()
	}()
	r := bufio.NewReaderSize(s.conn, 64<<10)
	if err := s.handshake(r, cfg.Password); err != nil {
		s.notifyError(err)
		return
	}
	if s.cb.OnState != nil {
		s.cb.OnState(rd.StateConnected, "")
	}
	if err := s.requestUpdate(false); err != nil {
		s.notifyError(err)
		return
	}
	for {
		msgType, err := r.ReadByte()
		if err != nil {
			if !s.isClosed() {
				s.notifyError(fmt.Errorf("VNC 连接已断开：%w", err))
			}
			return
		}
		switch msgType {
		case 0: // FramebufferUpdate
			if err := s.readFramebufferUpdate(r); err != nil {
				if !s.isClosed() {
					s.notifyError(err)
				}
				return
			}
			if err := s.requestUpdate(true); err != nil {
				if !s.isClosed() {
					s.notifyError(err)
				}
				return
			}
		case 1: // SetColourMapEntries
			var hdr [5]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				s.notifyError(err)
				return
			}
			n := int(binary.BigEndian.Uint16(hdr[3:5]))
			if _, err := io.CopyN(io.Discard, r, int64(n)*6); err != nil {
				s.notifyError(err)
				return
			}
		case 2: // Bell
		case 3: // ServerCutText
			var hdr [7]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				s.notifyError(err)
				return
			}
			n := int(binary.BigEndian.Uint32(hdr[3:7]))
			if n < 0 || n > 1<<20 {
				if n > 0 {
					_, _ = io.CopyN(io.Discard, r, int64(n))
				}
				continue
			}
			text := make([]byte, n)
			if _, err := io.ReadFull(r, text); err != nil {
				s.notifyError(err)
				return
			}
			if s.cb.OnClipboard != nil {
				s.cb.OnClipboard(string(text))
			}
		default:
			s.notifyError(fmt.Errorf("不支持的 VNC 消息类型：%d", msgType))
			return
		}
	}
}

func (s *Session) handshake(r *bufio.Reader, password string) error {
	var verBuf [12]byte
	if _, err := io.ReadFull(r, verBuf[:]); err != nil {
		return fmt.Errorf("读取 VNC 协议版本失败：%w", err)
	}
	verStr := string(verBuf[:])
	if !strings.HasPrefix(verStr, "RFB ") {
		return fmt.Errorf("非有效 VNC 服务（%q）", verStr)
	}
	minor := 8
	if len(verStr) >= 11 {
		if m, err := strconv.Atoi(strings.TrimSpace(verStr[8:11])); err == nil && m < 8 {
			minor = m
		}
	}
	clientVer := fmt.Sprintf("RFB 003.%03d\n", minor)
	if err := s.writeRaw([]byte(clientVer)); err != nil {
		return err
	}

	var chosen uint8
	if minor >= 7 {
		count, err := r.ReadByte()
		if err != nil {
			return err
		}
		if count == 0 {
			reason, _ := readRFBString(r)
			return fmt.Errorf("VNC 拒绝连接：%s", reason)
		}
		types := make([]byte, count)
		if _, err := io.ReadFull(r, types); err != nil {
			return err
		}
		for _, t := range types {
			if t == secNone && password == "" {
				chosen = secNone
				break
			}
			if t == secVNCAuth {
				chosen = secVNCAuth
			} else if t == secNone && chosen == 0 {
				chosen = secNone
			}
		}
		if chosen == 0 {
			return fmt.Errorf("VNC 服务器需要暂不支持的认证方式（支持列表：%v；若是 macOS 屏幕共享请开启兼容 VNC 密码）", types)
		}
		if err := s.writeRaw([]byte{chosen}); err != nil {
			return err
		}
	} else {
		var sec32 [4]byte
		if _, err := io.ReadFull(r, sec32[:]); err != nil {
			return err
		}
		t := binary.BigEndian.Uint32(sec32[:])
		switch t {
		case uint32(secNone):
			chosen = secNone
		case uint32(secVNCAuth):
			chosen = secVNCAuth
		default:
			reason, _ := readRFBString(r)
			return fmt.Errorf("VNC 认证不受支持（type=%d）：%s", t, reason)
		}
	}

	if chosen == secVNCAuth {
		var challenge [16]byte
		if _, err := io.ReadFull(r, challenge[:]); err != nil {
			return err
		}
		resp, err := vncDESEncrypt(password, challenge[:])
		if err != nil {
			return err
		}
		if err := s.writeRaw(resp); err != nil {
			return err
		}
	}

	if minor >= 8 || chosen == secVNCAuth {
		var res [4]byte
		if _, err := io.ReadFull(r, res[:]); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(res[:]) != 0 {
			reason := ""
			if minor >= 8 {
				reason, _ = readRFBString(r)
			}
			if reason == "" {
				reason = "认证失败（请检查 VNC 密码）"
			}
			return errors.New(reason)
		}
	}

	// ClientInit (shared = 1)
	if err := s.writeRaw([]byte{1}); err != nil {
		return err
	}

	// ServerInit: 2B width, 2B height, 16B pixelFormat, 4B nameLen, name
	var initHdr [24]byte
	if _, err := io.ReadFull(r, initHdr[:]); err != nil {
		return err
	}
	w := int(binary.BigEndian.Uint16(initHdr[0:2]))
	h := int(binary.BigEndian.Uint16(initHdr[2:4]))
	nameLen := int(binary.BigEndian.Uint32(initHdr[20:24]))
	if nameLen > 0 && nameLen < 65536 {
		_, _ = io.CopyN(io.Discard, r, int64(nameLen))
	}
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
		return fmt.Errorf("无效的 VNC 分辨率：%dx%d", w, h)
	}
	s.resizeFB(w, h)

	// SetPixelFormat: 32bpp little-endian BGRA8888 (blue=0, green=8, red=16)
	var pf [20]byte
	pf[0] = 0 // SetPixelFormat
	pf[4] = 32
	pf[5] = 24
	pf[6] = 0 // little-endian
	pf[7] = 1 // true-colour
	binary.BigEndian.PutUint16(pf[8:10], 255)
	binary.BigEndian.PutUint16(pf[10:12], 255)
	binary.BigEndian.PutUint16(pf[12:14], 255)
	pf[14] = 16 // red shift
	pf[15] = 8  // green shift
	pf[16] = 0  // blue shift
	if err := s.writeRaw(pf[:]); err != nil {
		return err
	}

	// SetEncodings: CopyRect, ZRLE, Raw, DesktopSize
	encs := []int32{encCopyRect, encZRLE, encRaw, encDesktopSize}
	var encBuf bytes.Buffer
	encBuf.Write([]byte{2, 0})
	_ = binary.Write(&encBuf, binary.BigEndian, uint16(len(encs)))
	for _, e := range encs {
		_ = binary.Write(&encBuf, binary.BigEndian, e)
	}
	return s.writeRaw(encBuf.Bytes())
}

func (s *Session) resizeFB(w, h int) {
	if s.fbW == w && s.fbH == h && len(s.fb) == w*h*4 {
		return
	}
	s.fbW, s.fbH = w, h
	s.fb = make([]byte, w*h*4)
}

func (s *Session) requestUpdate(incremental bool) error {
	var msg [10]byte
	msg[0] = 3 // FramebufferUpdateRequest
	if incremental {
		msg[1] = 1
	}
	binary.BigEndian.PutUint16(msg[6:8], uint16(s.fbW))
	binary.BigEndian.PutUint16(msg[8:10], uint16(s.fbH))
	return s.writeRaw(msg[:])
}

func (s *Session) readFramebufferUpdate(r *bufio.Reader) error {
	var hdr [3]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	nRects := int(binary.BigEndian.Uint16(hdr[1:3]))
	var dirty rd.DirtyRect
	for i := 0; i < nRects; i++ {
		var rh [12]byte
		if _, err := io.ReadFull(r, rh[:]); err != nil {
			return err
		}
		rx := int(binary.BigEndian.Uint16(rh[0:2]))
		ry := int(binary.BigEndian.Uint16(rh[2:4]))
		rw := int(binary.BigEndian.Uint16(rh[4:6]))
		rhH := int(binary.BigEndian.Uint16(rh[6:8]))
		enc := int32(binary.BigEndian.Uint32(rh[8:12]))

		switch enc {
		case encDesktopSize:
			if rw > 0 && rhH > 0 && rw <= 8192 && rhH <= 8192 {
				s.resizeFB(rw, rhH)
				dirty = rd.DirtyRect{X: 0, Y: 0, W: rw, H: rhH}
			}
		case encRaw:
			if err := s.decodeRaw(r, rx, ry, rw, rhH); err != nil {
				return err
			}
			dirty = dirty.Union(rd.DirtyRect{X: rx, Y: ry, W: rw, H: rhH})
		case encCopyRect:
			if err := s.decodeCopyRect(r, rx, ry, rw, rhH); err != nil {
				return err
			}
			dirty = dirty.Union(rd.DirtyRect{X: rx, Y: ry, W: rw, H: rhH})
		case encZRLE:
			if err := s.decodeZRLE(r, rx, ry, rw, rhH); err != nil {
				return err
			}
			dirty = dirty.Union(rd.DirtyRect{X: rx, Y: ry, W: rw, H: rhH})
		default:
			return fmt.Errorf("不支持的 VNC 编码：%d", enc)
		}
	}
	if !dirty.Empty() && s.presenter != nil && s.fbW > 0 && s.fbH > 0 {
		s.presenter.PresentBGRA(s.fb, s.fbW, s.fbH, s.fbW*4, dirty)
		if s.cb.OnFrame != nil {
			s.cb.OnFrame(s.fbW, s.fbH)
		}
	}
	return nil
}

func (s *Session) decodeRaw(r *bufio.Reader, rx, ry, rw, rh int) error {
	rowBytes := rw * 4
	tmp := make([]byte, rowBytes)
	stride := s.fbW * 4
	for y := 0; y < rh; y++ {
		if _, err := io.ReadFull(r, tmp); err != nil {
			return err
		}
		dy := ry + y
		if dy < 0 || dy >= s.fbH {
			continue
		}
		// Force opaque alpha for BGRA8888.
		for i := 3; i < len(tmp); i += 4 {
			tmp[i] = 0xFF
		}
		copyW := rw
		if rx+copyW > s.fbW {
			copyW = s.fbW - rx
		}
		if rx >= 0 && copyW > 0 {
			copy(s.fb[dy*stride+rx*4:dy*stride+(rx+copyW)*4], tmp[:copyW*4])
		}
	}
	return nil
}

func (s *Session) decodeCopyRect(r *bufio.Reader, rx, ry, rw, rh int) error {
	var pos [4]byte
	if _, err := io.ReadFull(r, pos[:]); err != nil {
		return err
	}
	sx := int(binary.BigEndian.Uint16(pos[0:2]))
	sy := int(binary.BigEndian.Uint16(pos[2:4]))
	if rw <= 0 || rh <= 0 {
		return nil
	}
	tmp := make([]byte, rw*rh*4)
	stride := s.fbW * 4
	for y := 0; y < rh; y++ {
		if sy+y >= 0 && sy+y < s.fbH && sx >= 0 && sx+rw <= s.fbW {
			copy(tmp[y*rw*4:(y+1)*rw*4], s.fb[(sy+y)*stride+sx*4:(sy+y)*stride+(sx+rw)*4])
		}
	}
	for y := 0; y < rh; y++ {
		if ry+y >= 0 && ry+y < s.fbH && rx >= 0 && rx+rw <= s.fbW {
			copy(s.fb[(ry+y)*stride+rx*4:(ry+y)*stride+(rx+rw)*4], tmp[y*rw*4:(y+1)*rw*4])
		}
	}
	return nil
}

func (s *Session) decodeZRLE(r *bufio.Reader, rx, ry, rw, rh int) error {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint32(lenBuf[:]))
	if n <= 0 || n > 64<<20 {
		return fmt.Errorf("无效的 ZRLE 长度：%d", n)
	}
	comp := make([]byte, n)
	if _, err := io.ReadFull(r, comp); err != nil {
		return err
	}
	s.zbuf.Write(comp)
	if s.zr == nil {
		zr, err := zlib.NewReader(s.zbuf)
		if err != nil {
			return fmt.Errorf("初始化 ZRLE zlib 失败：%w", err)
		}
		s.zr = zr
	}
	zr := bufio.NewReaderSize(s.zr, 16<<10)
	var cpixel [3]byte
	putBGRA := func(x, y int, c [3]byte) {
		if x < 0 || y < 0 || x >= s.fbW || y >= s.fbH {
			return
		}
		off := (y*s.fbW + x) * 4
		s.fb[off+0] = c[0] // B
		s.fb[off+1] = c[1] // G
		s.fb[off+2] = c[2] // R
		s.fb[off+3] = 0xFF
	}

	for ty := ry; ty < ry+rh; ty += 64 {
		th := min(64, ry+rh-ty)
		for tx := rx; tx < rx+rw; tx += 64 {
			tw := min(64, rx+rw-tx)
			sub, err := zr.ReadByte()
			if err != nil {
				return err
			}
			rle := (sub & 0x80) != 0
			palSize := int(sub & 0x7F)

			switch {
			case !rle && palSize == 0: // Raw tile
				for y := 0; y < th; y++ {
					for x := 0; x < tw; x++ {
						if _, err := io.ReadFull(zr, cpixel[:]); err != nil {
							return err
						}
						putBGRA(tx+x, ty+y, cpixel)
					}
				}
			case !rle && palSize == 1: // Solid tile
				if _, err := io.ReadFull(zr, cpixel[:]); err != nil {
					return err
				}
				for y := 0; y < th; y++ {
					for x := 0; x < tw; x++ {
						putBGRA(tx+x, ty+y, cpixel)
					}
				}
			case !rle && palSize >= 2 && palSize <= 16: // Packed palette
				pal := make([][3]byte, palSize)
				for i := 0; i < palSize; i++ {
					if _, err := io.ReadFull(zr, pal[i][:]); err != nil {
						return err
					}
				}
				bitsPerIdx := 4
				if palSize == 2 {
					bitsPerIdx = 1
				} else if palSize <= 4 {
					bitsPerIdx = 2
				}
				mask := byte((1 << bitsPerIdx) - 1)
				for y := 0; y < th; y++ {
					var cur byte
					bitsLeft := 0
					for x := 0; x < tw; x++ {
						if bitsLeft == 0 {
							b, err := zr.ReadByte()
							if err != nil {
								return err
							}
							cur = b
							bitsLeft = 8
						}
						bitsLeft -= bitsPerIdx
						idx := int((cur >> bitsLeft) & mask)
						if idx < len(pal) {
							putBGRA(tx+x, ty+y, pal[idx])
						}
					}
				}
			case rle && palSize == 0: // Plain RLE
				total := tw * th
				for pos := 0; pos < total; {
					if _, err := io.ReadFull(zr, cpixel[:]); err != nil {
						return err
					}
					runLen, err := readZRLERunLen(zr)
					if err != nil {
						return err
					}
					for k := 0; k < runLen && pos < total; k++ {
						putBGRA(tx+pos%tw, ty+pos/tw, cpixel)
						pos++
					}
				}
			case rle && palSize >= 2 && palSize <= 127: // Palette RLE
				pal := make([][3]byte, palSize)
				for i := 0; i < palSize; i++ {
					if _, err := io.ReadFull(zr, pal[i][:]); err != nil {
						return err
					}
				}
				total := tw * th
				for pos := 0; pos < total; {
					b, err := zr.ReadByte()
					if err != nil {
						return err
					}
					idx := int(b & 0x7F)
					runLen := 1
					if b&0x80 != 0 {
						runLen, err = readZRLERunLen(zr)
						if err != nil {
							return err
						}
					}
					var c [3]byte
					if idx < len(pal) {
						c = pal[idx]
					}
					for k := 0; k < runLen && pos < total; k++ {
						putBGRA(tx+pos%tw, ty+pos/tw, c)
						pos++
					}
				}
			default:
				return fmt.Errorf("无效的 ZRLE subencoding=%d", sub)
			}
		}
	}
	return nil
}

func readZRLERunLen(r *bufio.Reader) (int, error) {
	total := 1
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		total += int(b)
		if b != 255 {
			return total, nil
		}
	}
}

func readRFBString(r io.Reader) (string, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return "", err
	}
	n := int(binary.BigEndian.Uint32(lenBuf[:]))
	if n <= 0 || n > 65536 {
		return "", nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

// vncDESEncrypt implements RFC 6143 §7.2.2 VNCAuth DES with bit-reversed key bytes.
func vncDESEncrypt(password string, challenge []byte) ([]byte, error) {
	if len(challenge) != 16 {
		return nil, errors.New("invalid VNC challenge length")
	}
	var key [8]byte
	copy(key[:], []byte(password))
	for i := range key {
		key[i] = reverseBits8(key[i])
	}
	block, err := des.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 16)
	block.Encrypt(out[0:8], challenge[0:8])
	block.Encrypt(out[8:16], challenge[8:16])
	return out, nil
}

func reverseBits8(b byte) byte {
	var out byte
	for i := 0; i < 8; i++ {
		out = (out << 1) | (b & 1)
		b >>= 1
	}
	return out
}

func (s *Session) writeRaw(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.w == nil {
		return errors.New("vnc session closed")
	}
	if _, err := s.w.Write(b); err != nil {
		return err
	}
	return s.w.Flush()
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Session) notifyError(err error) {
	if err == nil || s.isClosed() {
		return
	}
	if s.cb.OnState != nil {
		s.cb.OnState(rd.StateError, err.Error())
	}
}

func (s *Session) SendPointer(x, y int, buttons uint8) {
	// RFB button mask: bit 0=left, bit 1=middle, bit 2=right
	var mask uint8
	if buttons&rd.ButtonLeft != 0 {
		mask |= 1 << 0
	}
	if buttons&rd.ButtonMiddle != 0 {
		mask |= 1 << 1
	}
	if buttons&rd.ButtonRight != 0 {
		mask |= 1 << 2
	}
	var msg [6]byte
	msg[0] = 5 // PointerEvent
	msg[1] = mask
	binary.BigEndian.PutUint16(msg[2:4], uint16(max(0, x)))
	binary.BigEndian.PutUint16(msg[4:6], uint16(max(0, y)))
	_ = s.writeRaw(msg[:])
}

func (s *Session) SendWheel(x, y, dx, dy int) {
	pressRelease := func(bit uint8) {
		var msg [6]byte
		msg[0] = 5
		msg[1] = bit
		binary.BigEndian.PutUint16(msg[2:4], uint16(max(0, x)))
		binary.BigEndian.PutUint16(msg[4:6], uint16(max(0, y)))
		_ = s.writeRaw(msg[:])
		msg[1] = 0
		_ = s.writeRaw(msg[:])
	}
	if dy > 0 {
		pressRelease(1 << 3) // scroll up
	} else if dy < 0 {
		pressRelease(1 << 4) // scroll down
	}
	if dx < 0 {
		pressRelease(1 << 5) // scroll left
	} else if dx > 0 {
		pressRelease(1 << 6) // scroll right
	}
}

func (s *Session) SendKey(_ uint16, _ bool, keysym uint32, down bool) {
	if keysym == 0 {
		return
	}
	s.mu.Lock()
	if down {
		s.pressedKeys[keysym] = struct{}{}
	} else {
		delete(s.pressedKeys, keysym)
	}
	s.mu.Unlock()

	var msg [8]byte
	msg[0] = 4 // KeyEvent
	if down {
		msg[1] = 1
	}
	binary.BigEndian.PutUint32(msg[4:8], keysym)
	_ = s.writeRaw(msg[:])
}

func (s *Session) SendUnicode(r rune) {
	if r <= 0 {
		return
	}
	var ks uint32
	if r >= 0x20 && r <= 0x7E {
		ks = uint32(r)
	} else {
		ks = 0x01000000 | uint32(r)
	}
	s.SendKey(0, false, ks, true)
	s.SendKey(0, false, ks, false)
}

func (s *Session) SendCAD() {
	s.SendKey(0, false, 0xFFE3, true)
	s.SendKey(0, false, 0xFFE9, true)
	s.SendKey(0, false, 0xFFFF, true)
	s.SendKey(0, false, 0xFFFF, false)
	s.SendKey(0, false, 0xFFE9, false)
	s.SendKey(0, false, 0xFFE3, false)
}

func (s *Session) Resize(int, int, float64) {}

func (s *Session) SetClipboard(text string) {
	if len(text) > 1<<20 {
		return
	}
	buf := make([]byte, 8+len(text))
	buf[0] = 6 // ClientCutText
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(text)))
	copy(buf[8:], text)
	_ = s.writeRaw(buf)
}

func (s *Session) ReleaseAllKeys() {
	s.mu.Lock()
	keys := make([]uint32, 0, len(s.pressedKeys))
	for k := range s.pressedKeys {
		keys = append(keys, k)
	}
	clear(s.pressedKeys)
	s.mu.Unlock()
	for _, ks := range keys {
		var msg [8]byte
		msg[0] = 4
		binary.BigEndian.PutUint32(msg[4:8], ks)
		_ = s.writeRaw(msg[:])
	}
}

func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	conn := s.conn
	zr := s.zr
	s.zr = nil
	s.mu.Unlock()

	if zr != nil {
		_ = zr.Close()
	}
	if conn != nil {
		return conn.Close()
	}
	return nil
}
