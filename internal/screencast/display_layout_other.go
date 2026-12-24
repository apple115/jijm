//go:build !darwin || ios

package screencast

func MakeDisplayMain(uint32) (func() error, error) {
	return func() error { return nil }, nil
}
