//go:build windows

package screencast

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

type windowsVirtualDisplay struct {
	displayID uint32
	release   func()
	closeOnce sync.Once
}

func (d *windowsVirtualDisplay) DisplayID() uint32 {
	if d == nil {
		return 0
	}
	return d.displayID
}

func (d *windowsVirtualDisplay) Close() {
	if d == nil {
		return
	}
	d.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = defaultSidecar.call(ctx, wincastCommand{T: "restore_virtual_display", DisplayID: d.displayID})
		cancel()
		if d.release != nil {
			d.release()
		}
	})
}

// HasVirtualDisplay probes the sidecar for an installed open-source IddCx VDD
// (such as Virtual Display Driver, IddSampleDriver, or Parsec VDD).
func HasVirtualDisplay() bool {
	if !Available() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, hasVDD, _, err := ProbeHardware(ctx)
	return err == nil && hasVDD
}

func newVirtualDisplay(spec VirtualDisplaySpec) (VirtualDisplay, error) {
	release := defaultSidecar.hold()
	// The fast path (mode already enumerated) is instant, but an MttVDD
	// custom resolution reloads the driver (disable/enable cycle + mode
	// re-enumeration), which can take several seconds. Allow for that.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	ev, err := defaultSidecar.call(ctx, wincastCommand{T: "set_virtual_display", Virtual: &spec})
	cancel()
	if err != nil {
		release()
		return nil, err
	}
	return &windowsVirtualDisplay{displayID: ev.DisplayID, release: release}, nil
}

func NewDisplayController(displayID uint32) Controller {
	if !Available() {
		return nil
	}
	return &windowsController{displayID: displayID, release: defaultSidecar.hold()}
}

func VirtualDisplayHelper(_ []string, _ io.Reader, _ io.Writer, stderr io.Writer) int {
	fmt.Fprintln(stderr, "virtual-display-helper is only used on macOS")
	return 2
}

func VirtualDisplayUsable(vd VirtualDisplay) bool {
	return vd != nil && vd.DisplayID() != 0
}
