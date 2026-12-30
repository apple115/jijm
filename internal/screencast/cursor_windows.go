//go:build windows

package screencast

import "context"

func watchCursor(ctx context.Context, onChange func(CursorShape)) {
	if onChange == nil || !Available() {
		return
	}
	release := defaultSidecar.hold()
	defer release()
	if err := defaultSidecar.ensureRunning(); err != nil {
		return
	}
	defaultSidecar.mu.Lock()
	defaultSidecar.nextCur++
	id := defaultSidecar.nextCur
	defaultSidecar.cursors[id] = onChange
	defaultSidecar.mu.Unlock()

	defer func() {
		defaultSidecar.mu.Lock()
		delete(defaultSidecar.cursors, id)
		defaultSidecar.mu.Unlock()
	}()
	<-ctx.Done()
}
