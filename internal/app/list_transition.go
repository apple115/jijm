package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

type listExitTrack struct {
	prevKeys []string
	until    time.Time
}

// listExitTransition enables Position animations only when at least one key in
// listID disappeared since the previous frame, so insertions and section moves
// lay out immediately while deletions smoothly collapse and slide siblings up.
func (a *App) listExitTransition(c *ui.Context, listID string, keys []string, base ui.ElementTransition) ui.ElementTransition {
	now := c.Now()
	if a.listExits == nil {
		a.listExits = make(map[string]*listExitTrack)
	}
	tr, ok := a.listExits[listID]
	if !ok {
		a.listExits[listID] = &listExitTrack{prevKeys: slices.Clone(keys)}
		return exitOnlyTransition(base)
	}
	if hasRemovedKey(tr.prevKeys, keys) {
		dur := base.ExitDuration
		if dur <= 0 {
			dur = base.Duration
		}
		tr.until = now.Add(dur)
	}
	tr.prevKeys = append(tr.prevKeys[:0], keys...)
	if now.Before(tr.until) {
		return base
	}
	return exitOnlyTransition(base)
}

func exitOnlyTransition(base ui.ElementTransition) ui.ElementTransition {
	t := base
	t.Position = false
	t.Size = false
	t.Width = false
	t.Height = false
	t.Colors = false
	t.Shadows = true
	return t
}

func hasRemovedKey(prev, cur []string) bool {
	if len(prev) == 0 {
		return false
	}
	if len(cur) == 0 {
		return true
	}
	for _, k := range prev {
		if !slices.Contains(cur, k) {
			return true
		}
	}
	return false
}
