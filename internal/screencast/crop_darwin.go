//go:build darwin && !ios

package screencast

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"unsafe"
)

type cropAPI struct {
	create func(unsafe.Pointer, int, int, uint32, unsafe.Pointer, *unsafe.Pointer) int32
	lock   func(unsafe.Pointer, uint64) int32
	unlock func(unsafe.Pointer, uint64) int32
	plane  func(unsafe.Pointer, int) unsafe.Pointer
	stride func(unsafe.Pointer, int) int
}

var loadCrop = sync.OnceValues(func() (*cropAPI, error) {
	handle, err := openFramework(frameworkCoreVideo)
	if err != nil {
		return nil, err
	}
	api := new(cropAPI)
	for _, binding := range []struct {
		name string
		fn   any
	}{
		{"CVPixelBufferCreate", &api.create},
		{"CVPixelBufferLockBaseAddress", &api.lock},
		{"CVPixelBufferUnlockBaseAddress", &api.unlock},
		{"CVPixelBufferGetBaseAddressOfPlane", &api.plane},
		{"CVPixelBufferGetBytesPerRowOfPlane", &api.stride},
	} {
		if err := bindFunc(handle, binding.name, binding.fn); err != nil {
			return nil, err
		}
	}
	return api, nil
})

type windowCropper struct {
	api     *cropAPI
	capture *captureAPI
	buffer  pixelFrame
}

func newWindowCropper(capture *captureAPI) (*windowCropper, error) {
	api, err := loadCrop()
	if err != nil {
		return nil, err
	}
	return &windowCropper{api: api, capture: capture}, nil
}

func (c *windowCropper) close() {
	if c.buffer.buffer != nil {
		c.capture.release(c.buffer.buffer)
		c.buffer = pixelFrame{}
	}
}

func (c *windowCropper) crop(frame pixelFrame, region Region) (pixelFrame, *Region, error) {
	// NV12 has one chroma row per two luma rows. Round outward to keep
	// the requested area and preserve even origins for both planes.
	x := int(region.X*float64(frame.width)) &^ 1
	y := int(region.Y*float64(frame.height)) &^ 1
	endX := min(frame.width&^1, (int(math.Ceil((region.X+region.Width)*float64(frame.width)))+1)&^1)
	endY := min(frame.height&^1, (int(math.Ceil((region.Y+region.Height)*float64(frame.height)))+1)&^1)
	width, height := endX-x, endY-y
	if width < 16 || height < 16 {
		return pixelFrame{}, nil, errors.New("screen cast crop is too small")
	}
	if c.buffer.width != width || c.buffer.height != height {
		c.close()
		var buffer unsafe.Pointer
		if status := c.api.create(nil, width, height, pixelFormatNV12, nil, &buffer); status != 0 || buffer == nil {
			return pixelFrame{}, nil, fmt.Errorf("allocate screen cast crop: %d", status)
		}
		c.buffer = pixelFrame{buffer: buffer, width: width, height: height}
	}
	const readOnly = 1
	if status := c.api.lock(frame.buffer, readOnly); status != 0 {
		return pixelFrame{}, nil, fmt.Errorf("read screen cast source: %d", status)
	}
	defer c.api.unlock(frame.buffer, readOnly)
	if status := c.api.lock(c.buffer.buffer, 0); status != 0 {
		return pixelFrame{}, nil, fmt.Errorf("write screen cast crop: %d", status)
	}
	defer c.api.unlock(c.buffer.buffer, 0)
	for plane := 0; plane < 2; plane++ {
		src, dst := c.api.plane(frame.buffer, plane), c.api.plane(c.buffer.buffer, plane)
		srcStride, dstStride := c.api.stride(frame.buffer, plane), c.api.stride(c.buffer.buffer, plane)
		if src == nil || dst == nil || srcStride < endX || dstStride < width {
			return pixelFrame{}, nil, errors.New("invalid NV12 planes for screen cast crop")
		}
		for row := 0; row < height>>plane; row++ {
			from := unsafe.Add(src, ((y>>plane)+row)*srcStride+x)
			to := unsafe.Add(dst, row*dstStride)
			copy(unsafe.Slice((*byte)(to), width), unsafe.Slice((*byte)(from), width))
		}
	}
	actual := Region{
		X: float64(x) / float64(frame.width), Y: float64(y) / float64(frame.height),
		Width: float64(width) / float64(frame.width), Height: float64(height) / float64(frame.height),
	}
	return c.buffer, &actual, nil
}
