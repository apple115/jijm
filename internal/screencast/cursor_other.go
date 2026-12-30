//go:build (!darwin || ios) && !windows

package screencast

import "context"

func watchCursor(context.Context, func(CursorShape)) {}
