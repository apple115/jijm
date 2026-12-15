//go:build !darwin

package screencast

func newVirtualDisplay(VirtualDisplaySpec) (VirtualDisplay, error) {
	return nil, errUnsupported
}

func NewDisplayController(uint32) Controller {
	return nil
}
