//go:build (!darwin || ios) && !windows

package screencast

func MakeDisplayMain(uint32) (func() error, error) {
	return func() error { return nil }, nil
}
