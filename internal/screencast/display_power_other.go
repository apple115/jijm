//go:build (!darwin || ios) && !windows

package screencast

func KeepDisplayAwake() (func(), error) {
	return func() {}, nil
}
