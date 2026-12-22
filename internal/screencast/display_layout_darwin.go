//go:build darwin && !ios

package screencast

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"
)

type displayLayoutAPI struct {
	mainDisplayID func() uint32
	displayIsMain func(uint32) uint32
	bounds        func(uint32) cgRect
	begin         func(*unsafe.Pointer) int32
	configure     func(unsafe.Pointer, uint32, int32, int32) int32
	complete      func(unsafe.Pointer, uint32) int32
	cancel        func(unsafe.Pointer) int32
}

var displayLayoutMu sync.Mutex

var loadDisplayLayout = sync.OnceValues(func() (*displayLayoutAPI, error) {
	api := &displayLayoutAPI{}
	cg, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		return nil, err
	}
	for name, target := range map[string]any{
		"CGMainDisplayID":                &api.mainDisplayID,
		"CGDisplayIsMain":                &api.displayIsMain,
		"CGDisplayBounds":                &api.bounds,
		"CGBeginDisplayConfiguration":    &api.begin,
		"CGConfigureDisplayOrigin":       &api.configure,
		"CGCompleteDisplayConfiguration": &api.complete,
		"CGCancelDisplayConfiguration":   &api.cancel,
	} {
		if err := bindFunc(cg, name, target); err != nil {
			return nil, err
		}
	}
	return api, nil
})

// MakeDisplayMain moves the selected display to origin (0, 0) so macOS treats
// it as the main display. The returned restore function puts both displays
// back where they were. Making the virtual display main is what lets the
// loginwindow lock screen (clock, avatar and password field) render on the
// virtual desktop while the Mac is locked.
func MakeDisplayMain(displayID uint32) (func() error, error) {
	api, err := loadDisplayLayout()
	if err != nil {
		return nil, err
	}
	if displayID == 0 || (displayID == api.mainDisplayID() && api.displayIsMain(displayID) != 0) {
		return func() error { return nil }, nil
	}
	previousMain := api.mainDisplayID()
	if previousMain == 0 {
		return nil, errors.New("main display is unavailable")
	}
	targetBounds := api.bounds(displayID)
	previousBounds := api.bounds(previousMain)
	if targetBounds.Width <= 0 || targetBounds.Height <= 0 {
		return nil, errors.New("virtual display bounds are unavailable")
	}

	displayLayoutMu.Lock()
	if displayID != api.mainDisplayID() || api.displayIsMain(displayID) == 0 {
		err = applyDisplayOrigin(api, displayID, 0, 0, previousMain, int32(targetBounds.Width), 0)
	}
	if err == nil {
		// WindowServer applies display configurations asynchronously on some
		// macOS builds. Wait until it actually reports the virtual display as
		// main, and retry once if the first request was dropped while a mode
		// change was still settling.
		deadline := time.Now().Add(800 * time.Millisecond)
		for api.displayIsMain(displayID) == 0 && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if api.displayIsMain(displayID) == 0 {
			if retryErr := applyDisplayOrigin(api, displayID, 0, 0, previousMain, int32(targetBounds.Width), 0); retryErr != nil {
				err = retryErr
			} else {
				deadline = time.Now().Add(800 * time.Millisecond)
				for api.displayIsMain(displayID) == 0 && time.Now().Before(deadline) {
					time.Sleep(25 * time.Millisecond)
				}
				if api.displayIsMain(displayID) == 0 {
					err = errors.New("display did not become main")
				}
			}
		}
	}
	displayLayoutMu.Unlock()
	if err != nil {
		return nil, err
	}

	var once sync.Once
	restore := func() error {
		var restoreErr error
		once.Do(func() {
			displayLayoutMu.Lock()
			defer displayLayoutMu.Unlock()
			// If the user changed the main display while casting, leave their
			// arrangement alone instead of fighting it on disconnect.
			if api.mainDisplayID() != displayID || api.displayIsMain(displayID) == 0 {
				return
			}
			// Put the previous main display back at its own origin and move
			// the virtual display beside it. Passing the virtual display's
			// pre-cast origin is not safe: a newly created display often
			// reports (0, 0), which would overlap the restored main display
			// and leave the virtual display as main.
			restoreX := int32(previousBounds.X + previousBounds.Width)
			restoreY := int32(previousBounds.Y)
			restoreErr = applyDisplayOrigin(api, previousMain,
				int32(previousBounds.X), int32(previousBounds.Y),
				displayID, restoreX, restoreY)
			if restoreErr == nil && !waitDisplayIsMain(api, previousMain, 800*time.Millisecond) {
				restoreErr = applyDisplayOrigin(api, previousMain,
					int32(previousBounds.X), int32(previousBounds.Y),
					displayID, restoreX, restoreY)
				if restoreErr == nil && !waitDisplayIsMain(api, previousMain, 800*time.Millisecond) {
					restoreErr = errors.New("previous main display did not become main")
				}
			}
		})
		return restoreErr
	}
	return restore, nil
}

func waitDisplayIsMain(api *displayLayoutAPI, displayID uint32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if api.displayIsMain(displayID) != 0 {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return api.displayIsMain(displayID) != 0
}

func applyDisplayOrigin(api *displayLayoutAPI, first uint32, firstX, firstY int32,
	second uint32, secondX, secondY int32) error {
	var config unsafe.Pointer
	if code := api.begin(&config); code != 0 || config == nil {
		return fmt.Errorf("CGBeginDisplayConfiguration failed (%d)", code)
	}
	if code := api.configure(config, first, firstX, firstY); code != 0 {
		api.cancel(config)
		return fmt.Errorf("CGConfigureDisplayOrigin failed (%d)", code)
	}
	if second != 0 {
		if code := api.configure(config, second, secondX, secondY); code != 0 {
			api.cancel(config)
			return fmt.Errorf("CGConfigureDisplayOrigin failed (%d)", code)
		}
	}
	if code := api.complete(config, 1); code != 0 { // kCGConfigureForSession
		api.cancel(config)
		return fmt.Errorf("CGCompleteDisplayConfiguration failed (%d)", code)
	}
	return nil
}
