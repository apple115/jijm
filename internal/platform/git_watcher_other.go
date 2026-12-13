//go:build !darwin

package platform

import "errors"

func WatchPaths([]string, func([]string, bool, error)) (func(), error) {
	return nil, errors.New("FSEvents unavailable")
}
