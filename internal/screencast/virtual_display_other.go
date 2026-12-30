//go:build (!darwin || ios) && !windows

package screencast

import (
	"fmt"
	"io"
)

func newVirtualDisplay(VirtualDisplaySpec) (VirtualDisplay, error) {
	return nil, errUnsupported
}

func NewDisplayController(uint32) Controller {
	return nil
}

func VirtualDisplayHelper(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "virtual displays are only supported on macOS")
	return 2
}

func HasVirtualDisplay() bool { return false }

func VirtualDisplayUsable(VirtualDisplay) bool { return false }
