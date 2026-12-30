package remotedesktop

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type rdpCommand struct {
	Type          string  `json:"t"`
	Host          string  `json:"host,omitempty"`
	Port          int     `json:"port,omitempty"`
	User          string  `json:"user,omitempty"`
	Domain        string  `json:"domain,omitempty"`
	Password      string  `json:"password,omitempty"`
	Width         int     `json:"width,omitempty"`
	Height        int     `json:"height,omitempty"`
	Scale         float64 `json:"scale,omitempty"`
	ShmPath       string  `json:"shm_path,omitempty"`
	TrustedCertFP string  `json:"trusted_cert_fp,omitempty"`

	// X, Y and Down must not use omitempty: the Rust sidecar requires these
	// fields, and a zero X/Y or a key-up (Down=false) is a valid value.
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Buttons  uint8  `json:"buttons,omitempty"`
	DX       int    `json:"dx,omitempty"`
	DY       int    `json:"dy,omitempty"`
	Scancode uint16 `json:"scancode,omitempty"`
	Extended bool   `json:"extended,omitempty"`
	Down     bool   `json:"down"`
	Char     string `json:"char,omitempty"`
	Text     string `json:"text,omitempty"`
}

type rdpEvent struct {
	Type        string `json:"t"`
	State       string `json:"state,omitempty"`
	Message     string `json:"message,omitempty"`
	Seq         uint64 `json:"seq,omitempty"`
	W           int    `json:"w,omitempty"`
	H           int    `json:"h,omitempty"`
	DX          int    `json:"dx,omitempty"`
	DY          int    `json:"dy,omitempty"`
	DW          int    `json:"dw,omitempty"`
	DH          int    `json:"dh,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Subject     string `json:"subject,omitempty"`
	Mismatch    bool   `json:"mismatch,omitempty"`
	PreviousFP  string `json:"previous_fp,omitempty"`
	Text        string `json:"text,omitempty"`
}

// ResolveRDPBinary locates the bundled or development jijm-rdp sidecar binary.
func ResolveRDPBinary() (string, error) {
	if env := strings.TrimSpace(os.Getenv("JIJM_RDP_BIN")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return env, nil
		}
		return "", fmt.Errorf("JIJM_RDP_BIN 不存在：%s", env)
	}
	name := "jijm-rdp"
	if runtime.GOOS == "windows" {
		name = "jijm-rdp.exe"
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		// macOS app bundle: Contents/MacOS/jijm -> Contents/Resources/jijm-rdp
		candidates = append(candidates,
			filepath.Join(dir, "..", "Resources", name),
			filepath.Join(dir, name),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "resources", runtime.GOOS+"-"+runtime.GOARCH, name),
			filepath.Join(wd, "tools", "jijm-rdp", "target", "release", name),
			filepath.Join(wd, "tools", "jijm-rdp", "target", "debug", name),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("未找到 jijm-rdp 组件（请先运行 sh scripts/build-bundled-rdp.sh 或重新安装 jijm）")
}

type RDPSession struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	shm         *ShmBuffer
	presenter   SurfacePresenter
	cb          Callbacks
	cfg         ConnectConfig
	closed      bool
	pressedKeys map[uint32]struct{}
	stderrBuf   strings.Builder
}

func StartRDPSession(cfg ConnectConfig, presenter SurfacePresenter, cb Callbacks) (*RDPSession, error) {
	bin, err := ResolveRDPBinary()
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 {
		cfg.Width = 1440
	}
	if cfg.Height <= 0 {
		cfg.Height = 900
	}
	if cfg.Scale <= 0 {
		cfg.Scale = 1.0
	}
	shmW := max(shmDefaultMaxW, cfg.Width)
	shmH := max(shmDefaultMaxH, cfg.Height)
	shm, err := CreateShmBuffer(shmW, shmH)
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = shm.Close()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = shm.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = shm.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = shm.Close()
		return nil, fmt.Errorf("启动 jijm-rdp 失败：%w", err)
	}

	s := &RDPSession{
		cmd:         cmd,
		stdin:       stdin,
		shm:         shm,
		presenter:   presenter,
		cb:          cb,
		cfg:         cfg,
		pressedKeys: make(map[uint32]struct{}),
	}

	go s.readStderr(stderr)
	go s.readStdout(stdout)

	// Send connect payload exclusively via stdin pipe (never CLI args or env).
	if err := s.send(rdpCommand{
		Type:          "connect",
		Host:          cfg.Host,
		Port:          cfg.Port,
		User:          cfg.Username,
		Domain:        cfg.Domain,
		Password:      cfg.Password,
		Width:         cfg.Width,
		Height:        cfg.Height,
		Scale:         cfg.Scale,
		ShmPath:       shm.Path(),
		TrustedCertFP: cfg.TrustedCertFP,
	}); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *RDPSession) send(cmd rdpCommand) error {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.stdin == nil {
		return errors.New("rdp session closed")
	}
	_, err = s.stdin.Write(raw)
	return err
}

func (s *RDPSession) readStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		s.mu.Lock()
		if s.stderrBuf.Len() < 4096 {
			if s.stderrBuf.Len() > 0 {
				s.stderrBuf.WriteByte('\n')
			}
			s.stderrBuf.WriteString(line)
		}
		s.mu.Unlock()
	}
}

func (s *RDPSession) readStdout(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	var sawTerminalState bool
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev rdpEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "frame":
			s.handleFrame(ev)
		case "state":
			st := State(ev.State)
			if st == StateError || st == StateDisconnected {
				sawTerminalState = true
			}
			if s.cb.OnState != nil {
				s.cb.OnState(st, ev.Message)
			}
		case "cert":
			sawTerminalState = true
			if s.cb.OnCertPrompt != nil {
				s.cb.OnCertPrompt(CertPrompt{
					Host:        s.cfg.Host,
					Port:        s.cfg.Port,
					Fingerprint: ev.Fingerprint,
					Subject:     ev.Subject,
					Mismatch:    ev.Mismatch,
					PreviousFP:  ev.PreviousFP,
				})
			}
		case "clipboard":
			if s.cb.OnClipboard != nil && len(ev.Text) <= 1<<20 {
				s.cb.OnClipboard(ev.Text)
			}
		case "error":
			sawTerminalState = true
			if s.cb.OnState != nil {
				s.cb.OnState(StateError, ev.Message)
			}
		}
	}

	waitErr := s.cmd.Wait()
	s.mu.Lock()
	wasClosed := s.closed
	stderrText := strings.TrimSpace(s.stderrBuf.String())
	if s.shm != nil {
		_ = s.shm.Close()
		s.shm = nil
	}
	s.closed = true
	s.mu.Unlock()

	if !wasClosed && !sawTerminalState && s.cb.OnState != nil {
		msg := "RDP 连接已意外断开"
		if stderrText != "" {
			msg = stderrText
		} else if waitErr != nil {
			msg = fmt.Sprintf("RDP 进程已退出：%v", waitErr)
		}
		s.cb.OnState(StateError, msg)
	}
}

func (s *RDPSession) handleFrame(ev rdpEvent) {
	s.mu.Lock()
	shm := s.shm
	pres := s.presenter
	s.mu.Unlock()
	if shm == nil || pres == nil {
		return
	}
	pixels, hdr, err := shm.FrontPixels()
	if err != nil {
		return
	}
	dirty := hdr.Dirty
	if ev.DW > 0 && ev.DH > 0 {
		dirty = DirtyRect{X: ev.DX, Y: ev.DY, W: ev.DW, H: ev.DH}
	}
	pres.PresentBGRA(pixels, hdr.Width, hdr.Height, hdr.Stride, dirty)
	if s.cb.OnFrame != nil {
		s.cb.OnFrame(hdr.Width, hdr.Height)
	}
}

func (s *RDPSession) SendPointer(x, y int, buttons uint8) {
	_ = s.send(rdpCommand{Type: "pointer", X: x, Y: y, Buttons: buttons})
}

func (s *RDPSession) SendWheel(x, y, dx, dy int) {
	_ = s.send(rdpCommand{Type: "wheel", X: x, Y: y, DX: dx, DY: dy})
}

func (s *RDPSession) SendKey(scancode uint16, extended bool, _ uint32, down bool) {
	if scancode == 0 {
		return
	}
	key := uint32(scancode)
	if extended {
		key |= 1 << 16
	}
	s.mu.Lock()
	if down {
		s.pressedKeys[key] = struct{}{}
	} else {
		delete(s.pressedKeys, key)
	}
	s.mu.Unlock()
	_ = s.send(rdpCommand{Type: "key", Scancode: scancode, Extended: extended, Down: down})
}

func (s *RDPSession) SendUnicode(r rune) {
	if r == 0 {
		return
	}
	_ = s.send(rdpCommand{Type: "unicode", Char: string(r)})
}

func (s *RDPSession) SendCAD() {
	_ = s.send(rdpCommand{Type: "cad"})
}

func (s *RDPSession) Resize(w, h int, scale float64) {
	if w <= 0 || h <= 0 {
		return
	}
	_ = s.send(rdpCommand{Type: "resize", Width: w, Height: h, Scale: scale})
}

func (s *RDPSession) SetClipboard(text string) {
	if len(text) > 1<<20 {
		return
	}
	_ = s.send(rdpCommand{Type: "clipboard", Text: text})
}

func (s *RDPSession) ReleaseAllKeys() {
	s.mu.Lock()
	keys := make([]uint32, 0, len(s.pressedKeys))
	for k := range s.pressedKeys {
		keys = append(keys, k)
	}
	clear(s.pressedKeys)
	s.mu.Unlock()
	for _, k := range keys {
		sc := uint16(k & 0xFFFF)
		ext := (k & (1 << 16)) != 0
		_ = s.send(rdpCommand{Type: "key", Scancode: sc, Extended: ext, Down: false})
	}
}

func (s *RDPSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	stdin := s.stdin
	s.stdin = nil
	cmd := s.cmd
	shm := s.shm
	s.shm = nil
	s.mu.Unlock()

	if stdin != nil {
		_, _ = stdin.Write([]byte("{\"t\":\"disconnect\"}\n"))
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if shm != nil {
		_ = shm.Close()
	}
	return nil
}
