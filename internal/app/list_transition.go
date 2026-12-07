package app

import (
	s "github.com/egoist/mygo/style"
)

// listExitTransition is the style of a row that collapses and fades as it
// leaves, while its siblings take its room.
func (a *App) listExitTransition(listID string, keys []string, base s.Attr) s.Attr {
	return base
}

func hasRemovedKey(prev, cur []string) bool {
	if len(prev) == 0 {
		return false
	}
	if len(cur) == 0 {
		return true
	}
	for _, k := range prev {
		found := false
		for _, c := range cur {
			if c == k {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}
