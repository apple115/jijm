//go:build !darwin || ios

package screencast

// KeepDisplayAwake is a no-op off macOS.
func KeepDisplayAwake() (func(), error) {
	return func() {}, nil
}
