//go:build darwin && !ios

package screencast

import (
	"sync"

	"github.com/ebitengine/purego/objc"
)

const frameworkApplicationServices = "/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices"

var (
	permissionOnce sync.Once
	permissionOK   bool

	cgPreflightScreenCaptureAccess func() bool
	cgRequestScreenCaptureAccess   func() bool
	axIsProcessTrusted             func() bool
	axIsProcessTrustedWithOptions  func(options objc.ID) bool
)

func loadPermissionAPI() bool {
	permissionOnce.Do(func() {
		cg, err := openFramework(frameworkCoreGraphics)
		if err != nil {
			return
		}
		ax, err := openFramework(frameworkApplicationServices)
		if err != nil {
			return
		}
		bindings := []struct {
			handle uintptr
			name   string
			target any
		}{
			{cg, "CGPreflightScreenCaptureAccess", &cgPreflightScreenCaptureAccess},
			{cg, "CGRequestScreenCaptureAccess", &cgRequestScreenCaptureAccess},
			{ax, "AXIsProcessTrusted", &axIsProcessTrusted},
			{ax, "AXIsProcessTrustedWithOptions", &axIsProcessTrustedWithOptions},
		}
		for _, b := range bindings {
			if bindFunc(b.handle, b.name, b.target) != nil {
				return
			}
		}
		permissionOK = true
	})
	return permissionOK
}

func screenRecordingAllowed() bool {
	return loadPermissionAPI() && cgPreflightScreenCaptureAccess()
}

func accessibilityAllowed() bool {
	return loadPermissionAPI() && axIsProcessTrusted()
}

func requestScreenRecordingAccess() bool {
	if screenRecordingAllowed() {
		return true
	}
	return loadPermissionAPI() && cgRequestScreenCaptureAccess()
}

func requestAccessibilityAccess() bool {
	if accessibilityAllowed() {
		return true
	}
	if !loadPermissionAPI() {
		return false
	}
	granted := false
	withPool(func() {
		opts := objc.ID(objc.GetClass("NSDictionary")).Send(
			objc.RegisterName("dictionaryWithObject:forKey:"),
			objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithBool:"), true),
			nsString("AXTrustedCheckOptionPrompt"),
		)
		granted = axIsProcessTrustedWithOptions(opts)
	})
	return granted
}
