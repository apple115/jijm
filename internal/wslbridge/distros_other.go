//go:build !windows

package wslbridge

import "context"

func ListDistros(_ context.Context) []DistroInfo {
	return nil
}
