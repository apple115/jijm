//go:build (!darwin || ios) && !linux

package platform

import "errors"

func WatchPaths([]string, func([]string, bool, error)) (func(), error) {
	return nil, errors.New("file watching unavailable on this platform")
}
