//go:build !darwin || ios

package screencast

// MakeDisplayMain makes the selected display main. Other platforms do not
// create macOS virtual displays.
func MakeDisplayMain(uint32) (func() error, error) {
	return func() error { return nil }, nil
}
