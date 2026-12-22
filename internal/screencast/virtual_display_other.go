//go:build !darwin || ios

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

// VirtualDisplayUsable reports whether a running virtual display helper can
// still be reused; non-macOS builds never create one.
func VirtualDisplayUsable(VirtualDisplay) bool { return false }
