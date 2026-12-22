//go:build darwin && !ios

package screencast

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
)

// Applications lists launchable apps: installed bundles plus running regular
// apps that may not live in the standard application folders. Apps without an
// open window are included so the phone can ask macOS to reopen them.
func Applications(ctx context.Context) ([]App, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !Available() {
		return nil, errors.New("Mac GUI requires Screen Recording permission")
	}
	apps := make(map[string]App)
	withPool(func() {
		workspace := objc.ID(objc.GetClass("NSWorkspace")).Send(objc.RegisterName("sharedWorkspace"))
		if workspace == 0 {
			return
		}
		home, _ := os.UserHomeDir()
		roots := []string{"/Applications", "/System/Applications"}
		if home != "" {
			roots = append(roots, filepath.Join(home, "Applications"))
		}
		for _, root := range roots {
			_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if walkErr != nil {
					if entry != nil && entry.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				if !entry.IsDir() {
					return nil
				}
				if strings.HasSuffix(entry.Name(), ".app") {
					if app, ok := appBundleInfo(path); ok {
						if _, exists := apps[app.BundleID]; !exists {
							apps[app.BundleID] = app
						}
					}
					return fs.SkipDir
				}
				if path != root && strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
				return nil
			})
		}

		running := workspace.Send(objc.RegisterName("runningApplications"))
		if running != 0 {
			count := objc.Send[uint64](running, objc.RegisterName("count"))
			for i := uint64(0); i < count; i++ {
				app := running.Send(objc.RegisterName("objectAtIndex:"), i)
				if app == 0 || objc.Send[int64](app, objc.RegisterName("activationPolicy")) != 0 {
					continue
				}
				bundleID := objcString(app.Send(objc.RegisterName("bundleIdentifier")))
				if bundleID == "" {
					continue
				}
				if existing, ok := apps[bundleID]; ok {
					existing.Running = true
					apps[bundleID] = existing
					continue
				}
				name := objcString(app.Send(objc.RegisterName("localizedName")))
				path := ""
				if url := app.Send(objc.RegisterName("bundleURL")); url != 0 {
					path = objcString(url.Send(objc.RegisterName("path")))
				}
				if name == "" && path != "" {
					name = strings.TrimSuffix(filepath.Base(path), ".app")
				}
				if name == "" {
					name = bundleID
				}
				apps[bundleID] = App{BundleID: bundleID, Name: name, Running: true}
			}
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	list := make([]App, 0, len(apps))
	for _, app := range apps {
		list = append(list, app)
	}
	sort.Slice(list, func(i, j int) bool {
		left, right := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if left == right {
			return list[i].BundleID < list[j].BundleID
		}
		return left < right
	})
	return list, nil
}

func appBundleInfo(path string) (App, bool) {
	bundle := objc.ID(objc.GetClass("NSBundle")).Send(
		objc.RegisterName("bundleWithPath:"), nsString(path),
	)
	if bundle == 0 {
		return App{}, false
	}
	bundleID := objcString(bundle.Send(objc.RegisterName("bundleIdentifier")))
	if bundleID == "" || len(bundleID) > 256 {
		return App{}, false
	}
	info := bundle.Send(objc.RegisterName("infoDictionary"))
	if info == 0 {
		return App{}, false
	}
	value := func(key string) objc.ID {
		return info.Send(objc.RegisterName("objectForKey:"), nsString(key))
	}
	flag := func(key string) bool {
		v := value(key)
		if v == 0 || !objc.Send[bool](v, objc.RegisterName("respondsToSelector:"), objc.RegisterName("boolValue")) {
			return false
		}
		return objc.Send[bool](v, objc.RegisterName("boolValue"))
	}
	if flag("LSUIElement") || flag("LSBackgroundOnly") {
		return App{}, false
	}
	name := objcString(value("CFBundleDisplayName"))
	if name == "" {
		name = objcString(value("CFBundleName"))
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".app")
	}
	return App{BundleID: bundleID, Name: name}, true
}

func runningAppPID(bundleID string) int32 {
	var pid int32
	withPool(func() {
		class := objc.ID(objc.GetClass("NSRunningApplication"))
		list := class.Send(
			objc.RegisterName("runningApplicationsWithBundleIdentifier:"), nsString(bundleID),
		)
		if list == 0 {
			return
		}
		count := objc.Send[uint64](list, objc.RegisterName("count"))
		for i := uint64(0); i < count; i++ {
			app := list.Send(objc.RegisterName("objectAtIndex:"), i)
			if app == 0 || objc.Send[int64](app, objc.RegisterName("activationPolicy")) != 0 {
				continue
			}
			pid = objc.Send[int32](app, objc.RegisterName("processIdentifier"))
			if pid > 0 {
				return
			}
		}
	})
	return pid
}

func launchAppBundle(bundleID string) error {
	output, err := exec.Command("/usr/bin/open", "-b", bundleID).CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(output))
		if text != "" {
			return fmt.Errorf("cannot open %s: %s", bundleID, text)
		}
		return fmt.Errorf("cannot open %s: %w", bundleID, err)
	}
	return nil
}

// openApp launches or reopens the app matching bundleID and moves its first
// normal window onto this controller's virtual display.
func (c *screenController) openApp(bundleID string) error {
	if ScreenLocked() {
		return errors.New("unlock the Mac before opening apps")
	}
	if c.window != nil {
		return errors.New("opening apps requires a virtual display")
	}
	if err := launchAppBundle(bundleID); err != nil {
		return err
	}
	input, err := loadInput()
	if err != nil {
		return err
	}
	capture, err := loadCapture()
	if err != nil {
		return err
	}
	mainBounds := input.bounds(capture.mainDisplayID())
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		pid := runningAppPID(bundleID)
		if pid > 0 {
			// Already the selected app: just keep its existing window focused.
			if c.moved != nil && c.moved.pid == pid {
				if target := newWindowInput(c.moved.id); target != nil {
					bounds := target.currentBounds()
					if bounds.Width > 1 && bounds.Height > 1 {
						focusWindow(pid, c.moved.id)
						return nil
					}
				}
				c.moved = nil
			}
			if windowID, ok := windowForPIDOnDisplay(pid, mainBounds); ok {
				if c.moved != nil && c.moved.id != windowID {
					_ = restoreMovedWindow(*c.moved)
					c.moved = nil
				}
				if c.moved != nil && c.moved.id == windowID {
					focusWindow(pid, windowID)
					return nil
				}
				record, err := showWindowOnDisplay(windowID, c.bounds)
				if err == nil {
					c.moved = record
					focusWindow(record.pid, windowID)
					return nil
				}
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
	if pid := runningAppPID(bundleID); pid > 0 {
		return fmt.Errorf("opened app %s but no window appeared", bundleID)
	}
	return fmt.Errorf("opened app %s but it did not start", bundleID)
}

func nsString(value string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(
		objc.RegisterName("stringWithUTF8String:"), value,
	)
}
