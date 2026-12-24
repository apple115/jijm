//go:build !darwin || ios

package screencast

func KeepDisplayAwake() (func(), error) {
	return func() {}, nil
}
