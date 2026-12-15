//go:build darwin

package screencast

import (
	"errors"
	"time"

	"github.com/ebitengine/purego/objc"
)

type cgPoint struct {
	X, Y float64
}

type cgSize struct {
	Width, Height float64
}

type darwinVirtualDisplay struct {
	display   objc.ID
	queue     objc.ID
	displayID uint32
}

func (d *darwinVirtualDisplay) DisplayID() uint32 {
	if d == nil {
		return 0
	}
	return d.displayID
}

func (d *darwinVirtualDisplay) Close() {
	if d == nil {
		return
	}
	withPool(func() {
		releaseObject(d.display)
		releaseObject(d.queue)
		d.display = 0
		d.queue = 0
		d.displayID = 0
	})
}

func newVirtualDisplay(spec VirtualDisplaySpec) (VirtualDisplay, error) {
	spec = spec.normalized()
	if !spec.Valid() {
		return nil, errors.New("invalid virtual display specification")
	}
	api, err := loadCapture()
	if err != nil {
		return nil, err
	}
	// Ensure CoreGraphics / SkyLight CGS connection is initialized before
	// creating a CGVirtualDisplay in a headless host process.
	_ = api.mainDisplayID()

	var vd *darwinVirtualDisplay
	withPool(func() {
		descClass := objc.GetClass("CGVirtualDisplayDescriptor")
		dispClass := objc.GetClass("CGVirtualDisplay")
		settingsClass := objc.GetClass("CGVirtualDisplaySettings")
		modeClass := objc.GetClass("CGVirtualDisplayMode")
		if descClass == 0 || dispClass == 0 || settingsClass == 0 || modeClass == 0 {
			err = errors.New("CGVirtualDisplay is unavailable on this macOS version")
			return
		}

		queue := api.queueCreate("jijm.screencast.virtual_display", 0)
		if queue == 0 {
			err = errors.New("cannot create virtual display dispatch queue")
			return
		}

		desc := objc.ID(descClass).Send(selNew)
		if desc == 0 {
			releaseObject(queue)
			err = errors.New("cannot create CGVirtualDisplayDescriptor")
			return
		}
		defer releaseObject(desc)

		pixelW := uint32(spec.Width * spec.Scale)
		pixelH := uint32(spec.Height * spec.Scale)
		name := objc.ID(objc.GetClass("NSString")).Send(
			objc.RegisterName("stringWithUTF8String:"), "jijm Display",
		)
		desc.Send(objc.RegisterName("setName:"), name)
		desc.Send(objc.RegisterName("setMaxPixelsWide:"), pixelW)
		desc.Send(objc.RegisterName("setMaxPixelsHigh:"), pixelH)
		// Model ~100 logical points per inch (200 PPI at 2x HiDPI).
		desc.Send(objc.RegisterName("setSizeInMillimeters:"), cgSize{
			Width:  float64(spec.Width) * 0.254,
			Height: float64(spec.Height) * 0.254,
		})
		desc.Send(objc.RegisterName("setVendorID:"), uint32(0x4A4A))
		desc.Send(objc.RegisterName("setProductID:"), uint32(0x0001))
		desc.Send(objc.RegisterName("setSerialNum:"), uint32(1))
		desc.Send(objc.RegisterName("setQueue:"), queue)
		// Standard sRGB / Rec.709 primaries and D65 white point.
		desc.Send(objc.RegisterName("setRedPrimary:"), cgPoint{X: 0.64, Y: 0.33})
		desc.Send(objc.RegisterName("setGreenPrimary:"), cgPoint{X: 0.30, Y: 0.60})
		desc.Send(objc.RegisterName("setBluePrimary:"), cgPoint{X: 0.15, Y: 0.06})
		desc.Send(objc.RegisterName("setWhitePoint:"), cgPoint{X: 0.3127, Y: 0.3290})

		display := objc.ID(dispClass).Send(selAlloc).Send(
			objc.RegisterName("initWithDescriptor:"), desc,
		)
		if display == 0 {
			releaseObject(queue)
			err = errors.New("CGVirtualDisplay creation failed")
			return
		}

		mode := objc.ID(modeClass).Send(selAlloc).Send(
			objc.RegisterName("initWithWidth:height:refreshRate:"),
			uint(spec.Width), uint(spec.Height), float64(60),
		)
		if mode == 0 {
			releaseObject(display)
			releaseObject(queue)
			err = errors.New("cannot create CGVirtualDisplayMode")
			return
		}
		defer releaseObject(mode)

		modes := objc.ID(objc.GetClass("NSArray")).Send(
			objc.RegisterName("arrayWithObject:"), mode,
		)
		settings := objc.ID(settingsClass).Send(selNew)
		if settings == 0 {
			releaseObject(display)
			releaseObject(queue)
			err = errors.New("cannot create CGVirtualDisplaySettings")
			return
		}
		defer releaseObject(settings)

		hiDPI := uint(0)
		if spec.Scale >= 2 {
			hiDPI = 1
		}
		settings.Send(objc.RegisterName("setHiDPI:"), hiDPI)
		settings.Send(objc.RegisterName("setModes:"), modes)

		if !objc.Send[bool](display, objc.RegisterName("applySettings:"), settings) {
			releaseObject(display)
			releaseObject(queue)
			err = errors.New("CGVirtualDisplay applySettings failed")
			return
		}

		displayID := objc.Send[uint32](display, objc.RegisterName("displayID"))
		if displayID == 0 {
			releaseObject(display)
			releaseObject(queue)
			err = errors.New("CGVirtualDisplay returned empty display ID")
			return
		}

		vd = &darwinVirtualDisplay{
			display:   display,
			queue:     queue,
			displayID: displayID,
		}
	})
	if err != nil {
		return nil, err
	}

	// Wait briefly for WindowServer to publish the new display bounds so
	// ScreenCaptureKit and pointer bounds see it immediately.
	if inAPI, inErr := loadInput(); inErr == nil {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			bounds := inAPI.bounds(vd.displayID)
			if bounds.Width >= 16 && bounds.Height >= 16 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	return vd, nil
}
