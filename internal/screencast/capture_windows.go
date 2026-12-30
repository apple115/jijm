//go:build windows

package screencast

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wincastIdleTimeout = 60 * time.Second
	wincastCreateNoWin = 0x08000000
	pipeAccessInbound  = 0x00000001
	pipeTypeByte       = 0x00000000
	pipeWait           = 0x00000000
	pipeBufferSize     = 4 << 20
)

type wincastSidecar struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	job      windows.Handle
	stdin    io.WriteCloser
	writeMu  sync.Mutex
	nextID   atomic.Uint64
	pending  map[uint64]chan wincastEvent
	cursors  map[uint64]func(CursorShape)
	nextCur  uint64
	active   int
	idleStop *time.Timer
	done     chan struct{}
	stderr   wincastStderrTail
}

// wincastStderrTail keeps the tail of the sidecar's stderr so a capture
// failure can be surfaced to the client instead of a silent black stream.
type wincastStderrTail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *wincastStderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	const limit = 2048
	if len(t.buf) > limit {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-limit:]...)
	}
	return len(p), nil
}

func (t *wincastStderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

func (t *wincastStderrTail) Reset() {
	t.mu.Lock()
	t.buf = t.buf[:0]
	t.mu.Unlock()
}

var defaultSidecar wincastSidecar

func (s *wincastSidecar) ensureRunning() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleStop != nil {
		s.idleStop.Stop()
		s.idleStop = nil
	}
	if s.cmd != nil {
		select {
		case <-s.done:
			s.cmd = nil
		default:
			return nil
		}
	}
	bin, err := ResolveWincastBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: wincastCreateNoWin}
	cmd.Stderr = &s.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}
	job := createWincastJob(cmd.Process.Pid)
	s.cmd = cmd
	s.job = job
	s.stdin = stdin
	s.pending = make(map[uint64]chan wincastEvent)
	if s.cursors == nil {
		s.cursors = make(map[uint64]func(CursorShape))
	}
	s.done = make(chan struct{})
	go s.readEvents(stdout, cmd, job, s.done)
	return nil
}

func (s *wincastSidecar) readEvents(r io.ReadCloser, cmd *exec.Cmd, job windows.Handle, done chan struct{}) {
	defer func() {
		_ = r.Close()
		_ = cmd.Wait()
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		s.mu.Lock()
		for id, ch := range s.pending {
			select {
			case ch <- wincastEvent{ID: id, OK: false, Error: "jijm-wincast exited"}:
			default:
			}
			delete(s.pending, id)
		}
		if s.cmd == cmd {
			s.cmd = nil
			s.stdin = nil
			s.job = 0
		}
		s.mu.Unlock()
		close(done)
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var ev wincastEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		if ev.T == "cursor" && ev.Cursor != nil {
			s.mu.Lock()
			subs := make([]func(CursorShape), 0, len(s.cursors))
			for _, fn := range s.cursors {
				subs = append(subs, fn)
			}
			s.mu.Unlock()
			for _, fn := range subs {
				fn(*ev.Cursor)
			}
			continue
		}
		if ev.ID != 0 {
			s.mu.Lock()
			ch := s.pending[ev.ID]
			delete(s.pending, ev.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- ev
			}
		}
	}
}

func (s *wincastSidecar) hold() func() {
	s.mu.Lock()
	s.active++
	if s.idleStop != nil {
		s.idleStop.Stop()
		s.idleStop = nil
	}
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.active--
			if s.active <= 0 {
				s.active = 0
				s.idleStop = time.AfterFunc(wincastIdleTimeout, s.stopIfIdle)
			}
			s.mu.Unlock()
		})
	}
}

func (s *wincastSidecar) stopIfIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active > 0 || s.cmd == nil {
		return
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.job != 0 {
		_ = windows.TerminateJobObject(s.job, 0)
	}
}

func (s *wincastSidecar) call(ctx context.Context, cmd wincastCommand) (wincastEvent, error) {
	if err := s.ensureRunning(); err != nil {
		return wincastEvent{}, err
	}
	id := s.nextID.Add(1)
	cmd.ID = id
	ch := make(chan wincastEvent, 1)

	s.mu.Lock()
	if s.stdin == nil {
		s.mu.Unlock()
		return wincastEvent{}, errors.New("screencast: sidecar stdin unavailable")
	}
	s.pending[id] = ch
	done := s.done
	stdin := s.stdin
	s.mu.Unlock()

	raw, err := json.Marshal(cmd)
	if err != nil {
		return wincastEvent{}, err
	}
	s.writeMu.Lock()
	_, werr := stdin.Write(append(raw, '\n'))
	s.writeMu.Unlock()
	if werr != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return wincastEvent{}, werr
	}

	select {
	case ev := <-ch:
		if !ev.OK && ev.Error != "" {
			return ev, errors.New(ev.Error)
		}
		return ev, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return wincastEvent{}, ctx.Err()
	case <-done:
		return wincastEvent{}, errors.New("screencast: jijm-wincast exited")
	}
}

func (s *wincastSidecar) sendFireAndForget(cmd wincastCommand) error {
	if err := s.ensureRunning(); err != nil {
		return err
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	s.mu.Lock()
	stdin := s.stdin
	s.mu.Unlock()
	if stdin == nil {
		return errors.New("screencast: sidecar unavailable")
	}
	s.writeMu.Lock()
	_, err = stdin.Write(append(raw, '\n'))
	s.writeMu.Unlock()
	return err
}

func Available() bool {
	_, err := ResolveWincastBinary()
	return err == nil
}

func RequestRecording() bool {
	return Available()
}

// ProbeHardware reports Windows GPU encoder and VDD availability for doctor.
func ProbeHardware(ctx context.Context) (hwH264, hwHEVC, hasVDD bool, encoderName string, err error) {
	release := defaultSidecar.hold()
	defer release()
	ev, err := defaultSidecar.call(ctx, wincastCommand{T: "probe"})
	if err != nil {
		return false, false, false, "", err
	}
	if ev.Probe == nil {
		return false, false, false, "", nil
	}
	return ev.Probe.HardwareH264, ev.Probe.HardwareHEVC, ev.Probe.HasVDD, ev.Probe.EncoderName, nil
}

func Windows(ctx context.Context) ([]Window, error) {
	release := defaultSidecar.hold()
	defer release()
	ev, err := defaultSidecar.call(ctx, wincastCommand{T: "list_windows"})
	if err != nil {
		return nil, err
	}
	return ev.Windows, nil
}

// overlappedPipe wraps a FILE_FLAG_OVERLAPPED Named Pipe handle so Connect and
// Read cancel promptly on ctx.Done() without deadlocking CloseHandle on Windows.
type overlappedPipe struct {
	h         windows.Handle
	ioEv      windows.Handle
	cancelEv  windows.Handle
	closeOnce sync.Once
}

func newOverlappedPipe(h windows.Handle) (*overlappedPipe, error) {
	ioEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	cancelEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(ioEv)
		return nil, err
	}
	return &overlappedPipe{h: h, ioEv: ioEv, cancelEv: cancelEv}, nil
}

func (p *overlappedPipe) Cancel() {
	_ = windows.SetEvent(p.cancelEv)
}

func (p *overlappedPipe) Close() {
	p.closeOnce.Do(func() {
		_ = windows.SetEvent(p.cancelEv)
		_ = windows.CancelIoEx(p.h, nil)
		_ = windows.CloseHandle(p.h)
		_ = windows.CloseHandle(p.ioEv)
		_ = windows.CloseHandle(p.cancelEv)
	})
}

func (p *overlappedPipe) waitOverlapped(ov *windows.Overlapped) (uint32, error) {
	handles := []windows.Handle{p.ioEv, p.cancelEv}
	ev, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if err != nil {
		return 0, err
	}
	if ev == windows.WAIT_OBJECT_0+1 {
		_ = windows.CancelIoEx(p.h, ov)
		return 0, context.Canceled
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(p.h, ov, &transferred, true); err != nil {
		return transferred, err
	}
	return transferred, nil
}

func (p *overlappedPipe) Connect(ctx context.Context) error {
	_ = windows.ResetEvent(p.ioEv)
	ov := windows.Overlapped{HEvent: p.ioEv}
	err := windows.ConnectNamedPipe(p.h, &ov)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	if _, werr := p.waitOverlapped(&ov); werr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return werr
	}
	return nil
}

func (p *overlappedPipe) Read(buf []byte) (int, error) {
	_ = windows.ResetEvent(p.ioEv)
	ov := windows.Overlapped{HEvent: p.ioEv}
	var n uint32
	err := windows.ReadFile(p.h, buf, &n, &ov)
	if err == nil {
		return int(n), nil
	}
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		return 0, io.EOF
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}
	n, werr := p.waitOverlapped(&ov)
	if werr != nil {
		if errors.Is(werr, windows.ERROR_BROKEN_PIPE) || errors.Is(werr, windows.ERROR_PIPE_NOT_CONNECTED) {
			return 0, io.EOF
		}
		return int(n), werr
	}
	return int(n), nil
}

func capture(ctx context.Context, config Config, deliver func(context.Context, Frame) error) error {
	release := defaultSidecar.hold()
	defer release()

	pipeName, pipeHandle, err := createUserOnlyNamedPipe()
	if err != nil {
		return fmt.Errorf("screencast: create named pipe: %w", err)
	}
	pipe, err := newOverlappedPipe(pipeHandle)
	if err != nil {
		_ = windows.CloseHandle(pipeHandle)
		return fmt.Errorf("screencast: create pipe events: %w", err)
	}
	defer pipe.Close()

	// Wake any pending overlapped Connect/Read immediately on context cancel.
	ctrlDone := make(chan struct{})
	defer close(ctrlDone)
	go func() {
		select {
		case <-ctx.Done():
			pipe.Cancel()
		case <-ctrlDone:
		}
	}()

	connected := make(chan error, 1)
	go func() {
		connected <- pipe.Connect(ctx)
	}()

	defaultSidecar.stderr.Reset()
	startCtx, cancelStart := context.WithTimeout(ctx, 10*time.Second)
	_, err = defaultSidecar.call(startCtx, wincastCommand{
		T:          "start_capture",
		Pipe:       pipeName,
		WindowID:   config.WindowID,
		DisplayID:  config.DisplayID,
		FPS:        config.FPS,
		MaxWidth:   config.MaxWidth,
		Bitrate:    config.Bitrate,
		Codec:      config.Codec,
		HideCursor: config.HideCursor,
		Viewport:   config.Viewport,
		SkipMod:    config.Control.FrameSkipMod(),
	})
	cancelStart()
	if err != nil {
		pipe.Cancel()
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = defaultSidecar.call(stopCtx, wincastCommand{T: "stop_capture"})
		cancel()
	}()

	select {
	case err := <-connected:
		if err != nil {
			return fmt.Errorf("screencast: pipe connect: %w", err)
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	// Forward FrameControl dynamic bitrate, skip_mod, and on-demand keyframe requests.
	if config.Control != nil {
		go func() {
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			currentBps := config.Bitrate
			currentSkip := config.Control.FrameSkipMod()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ctrlDone:
					return
				case <-ticker.C:
					if config.Control.ConsumeKeyFrameRequest() {
						_ = defaultSidecar.sendFireAndForget(wincastCommand{T: "force_keyframe"})
					}
					if nextBps, changed := config.Control.TakeBitrateBps(currentBps); changed {
						currentBps = nextBps
						_ = defaultSidecar.sendFireAndForget(wincastCommand{T: "set_bitrate", Bitrate: nextBps})
					}
					if nextSkip := config.Control.FrameSkipMod(); nextSkip != currentSkip {
						currentSkip = nextSkip
						_ = defaultSidecar.sendFireAndForget(wincastCommand{T: "set_skip_mod", SkipMod: nextSkip})
					}
				}
			}
		}()
	}

	br := bufio.NewReaderSize(pipe, 512<<10)
	for {
		frame, err := ReadWincastFrame(br)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				if detail := defaultSidecar.stderr.String(); detail != "" {
					return fmt.Errorf("screencast: wincast capture stopped: %s", detail)
				}
				return errors.New("screencast: wincast capture stopped")
			}
			return err
		}
		if err := deliver(ctx, frame); err != nil {
			if errors.Is(err, ErrFrameDropped) {
				if config.Control != nil {
					config.Control.RequestKeyFrame()
				}
				continue
			}
			return err
		}
	}
}

// createUserOnlyNamedPipe creates a FILE_FLAG_OVERLAPPED inbound Named Pipe
// protected by an explicit DACL allowing only the current user SID and SYSTEM.
func createUserOnlyNamedPipe() (string, windows.Handle, error) {
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	name := fmt.Sprintf(`\\.\pipe\jijm-wincast-%d-%s`, os.Getpid(), hex.EncodeToString(nonce[:]))
	pName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", 0, err
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", 0, fmt.Errorf("query current user SID: %w", err)
	}
	sddl := fmt.Sprintf("D:P(A;;GA;;;%s)(A;;GA;;;SY)", tu.User.Sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return "", 0, fmt.Errorf("build pipe security descriptor: %w", err)
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	h, err := windows.CreateNamedPipe(
		pName,
		pipeAccessInbound|windows.FILE_FLAG_FIRST_PIPE_INSTANCE|windows.FILE_FLAG_OVERLAPPED,
		pipeTypeByte|pipeWait,
		1,
		pipeBufferSize,
		pipeBufferSize,
		0,
		&sa,
	)
	if err != nil {
		return "", 0, err
	}
	return name, h, nil
}

func createWincastJob(pid int) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.AssignProcessToJobObject(job, h)
		_ = windows.CloseHandle(h)
	}
	return job
}
