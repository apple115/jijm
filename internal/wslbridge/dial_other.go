//go:build !windows

package wslbridge

import (
	"context"
	"errors"
)

func DialDistro(_ context.Context, _ string) (*Client, error) {
	return nil, errors.New("wslbridge: WSL is only available on Windows")
}

func listWindowsDrives() []string {
	return nil
}
