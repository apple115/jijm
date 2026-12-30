//go:build darwin && !ios

package screencast

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego/objc"
)

func HasVirtualDisplay() bool { return true }

type cgPoint struct {
	X, Y float64
}

type cgSize struct {
	Width, Height float64
}

type darwinVirtualDisplay struct {
	display   objc.ID
	queue     objc.ID
	displayID uint32
}

func (d *darwinVirtualDisplay) DisplayID() uint32 {
	if d == nil {
		return 0
	}
	return d.displayID
}

func (d *darwinVirtualDisplay) Close() {
	if d == nil {
		return
	}
	withPool(func() {
		releaseObject(d.display)
		releaseObject(d.queue)
		d.display = 0
		d.queue = 0
		d.displayID = 0
	})
}

const maxVirtualDisplayPixels = 4096

func applyDarwinVirtualDisplaySettings(display objc.ID, spec VirtualDisplaySpec) error {
	modeClass := objc.GetClass("CGVirtualDisplayMode")
	settingsClass := objc.GetClass("CGVirtualDisplaySettings")
	if modeClass == 0 || settingsClass == 0 {
		return errors.New("CGVirtualDisplay is unavailable on this macOS version")
	}
	mode := objc.ID(modeClass).Send(selAlloc).Send(
		objc.RegisterName("initWithWidth:height:refreshRate:"),
		uint(spec.Width), uint(spec.Height), float64(60),
	)
	if mode == 0 {
		return errors.New("cannot create CGVirtualDisplayMode")
	}
	defer releaseObject(mode)

	modes := objc.ID(objc.GetClass("NSArray")).Send(
		objc.RegisterName("arrayWithObject:"), mode,
	)
	settings := objc.ID(settingsClass).Send(selNew)
	if settings == 0 {
		return errors.New("cannot create CGVirtualDisplaySettings")
	}
	defer releaseObject(settings)

	hiDPI := uint(0)
	if spec.Scale >= 2 {
		hiDPI = 1
	}
	settings.Send(objc.RegisterName("setHiDPI:"), hiDPI)
	settings.Send(objc.RegisterName("setModes:"), modes)

	if !objc.Send[bool](display, objc.RegisterName("applySettings:"), settings) {
		return errors.New("CGVirtualDisplay applySettings failed")
	}
	return nil
}

func (d *darwinVirtualDisplay) Reconfigure(spec VirtualDisplaySpec) error {
	spec = spec.Normalized()
	if !spec.Valid() {
		return errors.New("invalid virtual display specification")
	}
	if d == nil || d.display == 0 {
		return errors.New("virtual display is closed")
	}
	var applyErr error
	withPool(func() { applyErr = applyDarwinVirtualDisplaySettings(d.display, spec) })
	if applyErr != nil {
		return applyErr
	}
	waitForVirtualDisplayBounds(d.displayID, spec.Width, spec.Height)
	return nil
}

func waitForVirtualDisplayBounds(displayID uint32, width, height int) {
	if inAPI, inErr := loadInput(); inErr == nil {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			bounds := inAPI.bounds(displayID)
			if bounds.Width >= 16 && bounds.Height >= 16 &&
				(width == 0 || (absInt(int(bounds.Width)-width) <= 1 && absInt(int(bounds.Height)-height) <= 1)) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func newDarwinVirtualDisplay(spec VirtualDisplaySpec) (VirtualDisplay, error) {
	spec = spec.Normalized()
	if !spec.Valid() {
		return nil, errors.New("invalid virtual display specification")
	}
	api, err := loadCapture()
	if err != nil {
		return nil, err
	}

	_ = api.mainDisplayID()

	var vd *darwinVirtualDisplay
	withPool(func() {
		descClass := objc.GetClass("CGVirtualDisplayDescriptor")
		dispClass := objc.GetClass("CGVirtualDisplay")
		settingsClass := objc.GetClass("CGVirtualDisplaySettings")
		modeClass := objc.GetClass("CGVirtualDisplayMode")
		if descClass == 0 || dispClass == 0 || settingsClass == 0 || modeClass == 0 {
			err = errors.New("CGVirtualDisplay is unavailable on this macOS version")
			return
		}

		queue := api.queueCreate("jijm.screencast.virtual_display", 0)
		if queue == 0 {
			err = errors.New("cannot create virtual display dispatch queue")
			return
		}

		desc := objc.ID(descClass).Send(selNew)
		if desc == 0 {
			releaseObject(queue)
			err = errors.New("cannot create CGVirtualDisplayDescriptor")
			return
		}
		defer releaseObject(desc)

		name := objc.ID(objc.GetClass("NSString")).Send(
			objc.RegisterName("stringWithUTF8String:"), "jijm Display",
		)
		desc.Send(objc.RegisterName("setName:"), name)

		desc.Send(objc.RegisterName("setMaxPixelsWide:"), uint32(maxVirtualDisplayPixels))
		desc.Send(objc.RegisterName("setMaxPixelsHigh:"), uint32(maxVirtualDisplayPixels))

		desc.Send(objc.RegisterName("setSizeInMillimeters:"), cgSize{
			Width:  float64(spec.Width) * 0.254,
			Height: float64(spec.Height) * 0.254,
		})
		desc.Send(objc.RegisterName("setVendorID:"), uint32(0x4A4A))
		desc.Send(objc.RegisterName("setProductID:"), uint32(0x0001))
		desc.Send(objc.RegisterName("setSerialNum:"), uint32(1))
		desc.Send(objc.RegisterName("setQueue:"), queue)

		desc.Send(objc.RegisterName("setRedPrimary:"), cgPoint{X: 0.64, Y: 0.33})
		desc.Send(objc.RegisterName("setGreenPrimary:"), cgPoint{X: 0.30, Y: 0.60})
		desc.Send(objc.RegisterName("setBluePrimary:"), cgPoint{X: 0.15, Y: 0.06})
		desc.Send(objc.RegisterName("setWhitePoint:"), cgPoint{X: 0.3127, Y: 0.3290})

		display := objc.ID(dispClass).Send(selAlloc).Send(
			objc.RegisterName("initWithDescriptor:"), desc,
		)
		if display == 0 {
			releaseObject(queue)
			err = errors.New("CGVirtualDisplay creation failed")
			return
		}

		if err = applyDarwinVirtualDisplaySettings(display, spec); err != nil {
			releaseObject(display)
			releaseObject(queue)
			return
		}

		displayID := objc.Send[uint32](display, objc.RegisterName("displayID"))
		if displayID == 0 {
			releaseObject(display)
			releaseObject(queue)
			err = errors.New("CGVirtualDisplay returned empty display ID")
			return
		}

		vd = &darwinVirtualDisplay{
			display:   display,
			queue:     queue,
			displayID: displayID,
		}
	})
	if err != nil {
		return nil, err
	}

	waitForVirtualDisplayBounds(vd.displayID, spec.Width, spec.Height)
	return vd, nil
}

func VirtualDisplayHelper(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 3 {
		fmt.Fprintln(stderr, "virtual-display-helper expects WIDTH HEIGHT SCALE")
		return 2
	}
	width, errW := strconv.Atoi(args[0])
	height, errH := strconv.Atoi(args[1])
	scale, errS := strconv.Atoi(args[2])
	spec := VirtualDisplaySpec{Width: width, Height: height, Scale: scale}.Normalized()
	if errW != nil || errH != nil || errS != nil || !spec.Valid() {
		fmt.Fprintln(stderr, "invalid virtual display specification")
		return 2
	}

	var vd VirtualDisplay
	deadline := time.Now().Add(3 * time.Second)
	for {
		vd, errW = newDarwinVirtualDisplay(spec)
		if errW == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(stdout, "err %s\n", strings.ReplaceAll(errW.Error(), "\n", " "))
			return 1
		}

		time.Sleep(100 * time.Millisecond)
	}
	defer vd.Close()
	fmt.Fprintf(stdout, "ok %d\n", vd.DisplayID())

	scanner := bufio.NewScanner(stdin)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "close":
			return 0
		case "reconfigure":
			if len(fields) != 4 {
				fmt.Fprintln(stdout, "err invalid reconfigure arguments")
				continue
			}
			w, err1 := strconv.Atoi(fields[1])
			h, err2 := strconv.Atoi(fields[2])
			s, err3 := strconv.Atoi(fields[3])
			next := VirtualDisplaySpec{Width: w, Height: h, Scale: s}.Normalized()
			if err1 != nil || err2 != nil || err3 != nil || !next.Valid() {
				fmt.Fprintln(stdout, "err invalid virtual display specification")
				continue
			}
			if err := ReconfigureVirtualDisplay(vd, next); err != nil {
				fmt.Fprintf(stdout, "err %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
				continue
			}
			fmt.Fprintln(stdout, "ok")
		default:
			fmt.Fprintln(stdout, "err unknown command")
		}
	}
	return 0
}

type helperVirtualDisplay struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	lines     chan string
	done      chan struct{}
	waitErr   error
	mu        sync.Mutex
	closeOnce sync.Once
	displayID uint32
}

const virtualDisplayCreateBudget = 20 * time.Second

func displayBounds(displayID uint32) (cgRect, bool) {
	inAPI, err := loadInput()
	if err != nil || displayID == 0 {
		return cgRect{}, false
	}
	return inAPI.bounds(displayID), true
}

func waitVirtualDisplayGone(displayID uint32, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		bounds, ok := displayBounds(displayID)
		if !ok || (bounds.Width <= 1 && bounds.Height <= 1) {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func newVirtualDisplay(spec VirtualDisplaySpec) (VirtualDisplay, error) {
	spec = spec.Normalized()
	if !spec.Valid() {
		return nil, errors.New("invalid virtual display specification")
	}
	deadline := time.Now().Add(virtualDisplayCreateBudget)
	var lastErr error
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		h, err := startVirtualDisplayHelper(spec)
		if err == nil {
			if waitVirtualDisplayUsable(h, 2*time.Second) {
				return h, nil
			}
			bounds, _ := displayBounds(h.displayID)
			lastErr = fmt.Errorf("virtual display %d did not become available (bounds %gx%g)", h.displayID, bounds.Width, bounds.Height)
			goneID := h.displayID
			h.Close()
			waitVirtualDisplayGone(goneID, 2*time.Second)
		} else {
			lastErr = err
		}
		backoff := time.Duration(250*(attempt+1)) * time.Millisecond
		if backoff > 2*time.Second {
			backoff = 2 * time.Second
		}
		if remaining := time.Until(deadline); remaining > 0 && backoff < remaining {
			time.Sleep(backoff)
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("cannot create virtual display")
}

func startVirtualDisplayHelper(spec VirtualDisplaySpec) (*helperVirtualDisplay, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "virtual-display-helper",
		strconv.Itoa(spec.Width), strconv.Itoa(spec.Height), strconv.Itoa(spec.Scale))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, err
	}
	h := &helperVirtualDisplay{
		cmd:   cmd,
		stdin: stdin,
		lines: make(chan string, 4),
		done:  make(chan struct{}),
	}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			h.lines <- scanner.Text()
		}
		close(h.lines)
		h.waitErr = cmd.Wait()
		close(h.done)
	}()

	var line string
	select {
	case first, ok := <-h.lines:
		if !ok {
			<-h.done
			if h.waitErr != nil {
				return nil, fmt.Errorf("virtual display helper exited: %w", h.waitErr)
			}
			return nil, errors.New("virtual display helper exited without a display")
		}
		line = first
	case <-time.After(6 * time.Second):
		_ = cmd.Process.Kill()
		<-h.done
		return nil, errors.New("virtual display helper timed out")
	}
	fields := strings.Fields(line)
	if len(fields) == 2 && fields[0] == "ok" {
		id, err := strconv.ParseUint(fields[1], 10, 32)
		if err == nil && id != 0 {
			h.displayID = uint32(id)
			return h, nil
		}
	}
	if len(fields) >= 2 && fields[0] == "err" {
		err = errors.New(strings.Join(fields[1:], " "))
	} else {
		err = fmt.Errorf("virtual display helper failed: %s", line)
	}
	_ = cmd.Process.Kill()
	<-h.done
	return nil, err
}

func (h *helperVirtualDisplay) Alive() bool {
	if h == nil {
		return false
	}
	select {
	case <-h.done:
		return false
	default:
		return true
	}
}

func (h *helperVirtualDisplay) Usable() bool {
	if !h.Alive() {
		return false
	}
	inAPI, err := loadInput()
	if err != nil {
		return true
	}
	bounds := inAPI.bounds(h.displayID)
	return bounds.Width > 1 && bounds.Height > 1
}

func waitVirtualDisplayUsable(h *helperVirtualDisplay, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if h.Usable() {
			return true
		}
		if !h.Alive() || time.Now().After(deadline) {
			return false
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func VirtualDisplayUsable(vd VirtualDisplay) bool {
	if vd == nil {
		return false
	}
	if checker, ok := vd.(interface{ Usable() bool }); ok {
		return checker.Usable()
	}
	return true
}

func (h *helperVirtualDisplay) DisplayID() uint32 {
	if h == nil {
		return 0
	}
	return h.displayID
}

func (h *helperVirtualDisplay) Reconfigure(spec VirtualDisplaySpec) error {
	spec = spec.Normalized()
	if !spec.Valid() {
		return errors.New("invalid virtual display specification")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stdin == nil {
		return errors.New("virtual display is closed")
	}
	if _, err := fmt.Fprintf(h.stdin, "reconfigure %d %d %d\n",
		spec.Width, spec.Height, spec.Scale); err != nil {
		return err
	}
	select {
	case line, ok := <-h.lines:
		if !ok {
			return errors.New("virtual display helper exited")
		}
		if line == "ok" {
			return nil
		}
		if strings.HasPrefix(line, "err ") {
			return errors.New(strings.TrimPrefix(line, "err "))
		}
		return fmt.Errorf("unexpected helper response: %s", line)
	case <-h.done:
		return errors.New("virtual display helper exited")
	case <-time.After(4 * time.Second):
		return errors.New("virtual display reconfigure timed out")
	}
}

func (h *helperVirtualDisplay) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		h.mu.Lock()
		if h.stdin != nil {
			_, _ = io.WriteString(h.stdin, "close\n")
			_ = h.stdin.Close()
			h.stdin = nil
		}
		h.mu.Unlock()
		select {
		case <-h.done:
		case <-time.After(1500 * time.Millisecond):
			_ = h.cmd.Process.Kill()
			select {
			case <-h.done:
			case <-time.After(2 * time.Second):
			}
		}
	})
}
