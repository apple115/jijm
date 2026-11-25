package app

import (
	"context"
	"fmt"
	"io"
	"sync"

	"jijm/internal/core"
	"jijm/internal/mobilehost"
)

// headlessNoticeSink turns the app's notices into log lines. A window drains
// a.notices through its toast row; a headless host has no frame, so notices
// written to the queue would be invisible and grow without bound.
type headlessNoticeSink struct {
	mu     sync.Mutex
	writer io.Writer
}

// SetHeadlessNoticeWriter sends notices to w, prefixed "jijm-host: ", instead
// of the window's notice queue. Call it before StartHeadless.
func (a *App) SetHeadlessNoticeWriter(w io.Writer) {
	a.headlessNotices.mu.Lock()
	a.headlessNotices.writer = w
	a.headlessNotices.mu.Unlock()
}

// write reports whether this sink consumed the notice.
func (n *headlessNoticeSink) write(text string, isErr bool) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.writer == nil {
		return false
	}
	if isErr {
		fmt.Fprintf(n.writer, "jijm-host: error: %s\n", text)
	} else {
		fmt.Fprintf(n.writer, "jijm-host: %s\n", text)
	}
	return true
}

// headlessQueueSize bounds the work waiting for the headless executor. The
// window's Update queue is unbounded, but a headless host has no frame to
// drain it and a bounded queue makes a runaway producer visible instead of
// growing without limit.
const headlessQueueSize = 1024

// StartHeadless runs the app core with no window. The window normally owns
// the UI thread that submit posts to; here a single goroutine runs those
// callbacks in order, so hc events, document reads and the mobile publish
// tick still reach the state. Stop ends that goroutine.
func (a *App) StartHeadless(parent context.Context) {
	if a.headlessLoop != nil || a.hc != nil {
		return
	}
	if a.post != nil || a.win != nil {
		// A test installed its own poster, or a window is attached: the
		// normal submit path already works.
		a.Start(parent)
		return
	}

	loop := core.NewLoop(headlessQueueSize)
	a.headlessLoop = loop
	a.headlessOwnsPost = true
	a.post = loop.Post

	// Start before the loop runs: its synchronous setup owns the state and
	// must not race with callbacks queued during it.
	a.Start(parent)
	go loop.Run()
}

// stopHeadless ends the executor and waits for the callback in flight.
// Queued callbacks are abandoned: Stop is closing what they would touch.
func (a *App) stopHeadless() {
	loop := a.headlessLoop
	if loop == nil {
		return
	}
	a.headlessLoop = nil
	loop.Stop()
	if a.headlessOwnsPost {
		a.post = nil
		a.headlessOwnsPost = false
	}
}

// onStateLoop runs fn where the app state is owned. With a headless executor
// it queues and waits; otherwise the caller already runs on the UI thread
// (or is the only user of a not-yet-started App) and fn runs directly.
func (a *App) onStateLoop(fn func()) {
	if a.post == nil {
		fn()
		return
	}
	done := make(chan struct{})
	a.post(func() {
		defer close(done)
		fn()
	})
	<-done
}

// MobileState reports the listener and paired devices without starting it.
// A stopped app still reports the persisted switch and port.
func (a *App) MobileState() MobileState {
	var state MobileState
	a.onStateLoop(func() { state = a.mobileState() })
	return state
}

func (a *App) CreatePairingDevice(name string) (string, error) {
	var uri string
	var err error
	a.onStateLoop(func() { uri, err = a.createPairingDevice(name) })
	return uri, err
}

func (a *App) createPairingDevice(name string) (string, error) {
	if a.localDocs == nil {
		if err := a.openLocalDocuments(); err != nil {
			return "", mobilehost.PairingDocumentError(err)
		}
	}
	device, uri, err := a.mobileHost.CreatePairingDevice(name)
	if err != nil {
		return "", err
	}
	a.mobilePairing.deviceID = device.ID
	a.mobilePairing.uri = uri
	a.mobilePairing.err = ""
	return uri, nil
}
