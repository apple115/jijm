//go:build !darwin || ios

package screencast

import "context"

func watchCursor(context.Context, func(CursorShape)) {}
