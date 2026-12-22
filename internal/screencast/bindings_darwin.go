//go:build darwin && !ios

package screencast

import (
	"fmt"

	"github.com/ebitengine/purego"
)

const (
	frameworkCoreFoundation   = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	frameworkCoreMedia        = "/System/Library/Frameworks/CoreMedia.framework/CoreMedia"
	frameworkCoreVideo        = "/System/Library/Frameworks/CoreVideo.framework/CoreVideo"
	frameworkCoreGraphics     = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	frameworkAppKit           = "/System/Library/Frameworks/AppKit.framework/AppKit"
	frameworkScreenCaptureKit = "/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit"
	cfStringEncodingUTF8      = 0x08000100
)

func openFramework(path string) (uintptr, error) {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, fmt.Errorf("load %s: %w", path, err)
	}
	return handle, nil
}

func bindFunc(handle uintptr, name string, fn any) error {
	address, err := purego.Dlsym(handle, name)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", name, err)
	}
	purego.RegisterFunc(fn, address)
	return nil
}
