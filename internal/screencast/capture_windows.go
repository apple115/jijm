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
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wincastIdleTimeout   = 60 * time.Second
	wincastCreateNoWin   = 0x08000000
	pipeAccessInbound    = 0x00000001
	pipeTypeByte         = 0x00000000
	pipeWait             = 0x00000000
	pipeBufferSize       = 4 << 20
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
	cmd.Stderr = os.Stderr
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

func capture(ctx context.Context, config Config, deliver func(context.Context, Frame) error) error {
	release := defaultSidecar.hold()
	defer release()

	pipeName, pipeFile, err := createUserOnlyNamedPipe()
	if err != nil {
		return fmt.Errorf("screencast: create named pipe: %w", err)
	}
	defer pipeFile.Close()

	// Accept the sidecar's connection on the named pipe asynchronously.
	connected := make(chan error, 1)
	go func() {
		err := windows.ConnectNamedPipe(windows.Handle(pipeFile.Fd()), nil)
		if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			err = nil
		}
		connected <- err
	}()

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
	})
	cancelStart()
	if err != nil {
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

	// Forward FrameControl dynamic bitrate & on-demand keyframe requests to sidecar.
	ctrlDone := make(chan struct{})
	defer close(ctrlDone)
	if config.Control != nil {
		go func() {
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			currentBps := config.Bitrate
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
				}
			}
		}()
	}

	// Close the pipe immediately when ctx cancels so ReadWincastFrame unblocks.
	go func() {
		select {
		case <-ctx.Done():
			_ = pipeFile.Close()
		case <-ctrlDone:
		}
	}()

	br := bufio.NewReaderSize(pipeFile, 512<<10)
	for {
		frame, err := ReadWincastFrame(br)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return nil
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

func createUserOnlyNamedPipe() (string, *os.File, error) {
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	name := fmt.Sprintf(`\\.\pipe\jijm-wincast-%d-%s`, os.Getpid(), hex.EncodeToString(nonce[:]))
	pName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", nil, err
	}
	h, err := windows.CreateNamedPipe(
		pName,
		pipeAccessInbound|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		pipeTypeByte|pipeWait,
		1,
		pipeBufferSize,
		pipeBufferSize,
		0,
		nil,
	)
	if err != nil {
		return "", nil, err
	}
	return name, os.NewFile(uintptr(h), name), nil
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
