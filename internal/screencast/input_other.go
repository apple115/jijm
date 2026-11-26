//go:build !darwin

package screencast

func CanControl() bool                { return false }
func NewController(uint32) Controller { return nil }

func RequestControl() bool { return false }
