//go:build windows

package screencast

func MakeDisplayMain(uint32) (func() error, error) {
	return func() error { return nil }, nil
}
