//go:build darwin && !ios

package gitwatch

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// One process-wide trampoline. FSEvents copies the integer context, never a
// pointer into Go's heap. A callback racing teardown can only reach its own sink.
var eventSinks sync.Map
var eventID atomic.Uint64

type fileEvents struct {
	stringCreate           func(uintptr, string, uint32) uintptr
	arrayCreate            func(uintptr, *uintptr, int, uintptr) uintptr
	arrayCallbacks         uintptr
	release                func(uintptr)
	create                 func(uintptr, uintptr, *[5]uintptr, uintptr, uint64, float64, uint32) uintptr
	queue                  func(string, uintptr) uintptr
	setQueue               func(uintptr, uintptr)
	releaseQueue           func(uintptr)
	start                  func(uintptr) bool
	stop, invalidate, drop func(uintptr)
	callback               uintptr
}

var nativeEvents = sync.OnceValues(func() (*fileEvents, error) {
	f := new(fileEvents)
	for library, symbols := range map[string]map[string]any{
		"/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation": {"CFStringCreateWithCString": &f.stringCreate, "CFArrayCreate": &f.arrayCreate, "CFRelease": &f.release},
		"/System/Library/Frameworks/CoreServices.framework/CoreServices":     {"FSEventStreamCreate": &f.create, "FSEventStreamSetDispatchQueue": &f.setQueue, "FSEventStreamStart": &f.start, "FSEventStreamStop": &f.stop, "FSEventStreamInvalidate": &f.invalidate, "FSEventStreamRelease": &f.drop},
		"/usr/lib/libSystem.B.dylib":                                         {"dispatch_queue_create": &f.queue, "dispatch_release": &f.releaseQueue},
	} {
		h, err := purego.Dlopen(library, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return nil, err
		}
		if _, cf := symbols["CFArrayCreate"]; cf {
			f.arrayCallbacks, err = purego.Dlsym(h, "kCFTypeArrayCallBacks")
			if err != nil {
				return nil, err
			}
		}
		for name, fn := range symbols {
			addr, err := purego.Dlsym(h, name)
			if err != nil {
				return nil, err
			}
			purego.RegisterFunc(fn, addr)
		}
	}
	f.callback = purego.NewCallback(deliverFileEvents)
	return f, nil
})

func deliverFileEvents(_ uintptr, key uintptr, n uintptr, paths **byte, flags *uint32, _ *uint64) {
	value, ok := eventSinks.Load(key)
	if !ok {
		return
	}
	send := value.(func([]string, bool, error))
	const (
		mustScan      = 1
		userDropped   = 2
		kernelDropped = 4
		idsWrapped    = 8
		rootChanged   = 0x20
		unmount       = 0x80
	)
	names := unsafe.Slice(paths, n)
	batch := make([]string, 0, n)
	rescan := false
	for i, flag := range unsafe.Slice(flags, n) {
		path := unix.BytePtrToString(names[i])
		if flag&(rootChanged|unmount) != 0 {
			send(nil, false, fmt.Errorf("FSEvents: watched path moved or unmounted (%s)", path))
			return
		}
		if flag&(mustScan|userDropped|kernelDropped|idsWrapped) != 0 {
			rescan = true
		}
		batch = append(batch, path)
	}
	send(batch, rescan, nil)
}

// WatchPaths starts a recursive, file-level FSEvents stream. The returned
// stop function must be called once, outside the delivery queue.
func WatchPaths(roots []string, send func([]string, bool, error)) (func(), error) {
	f, err := nativeEvents()
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, errors.New("FSEvents: no paths")
	}
	paths := make([]uintptr, len(roots))
	for i, path := range roots {
		paths[i] = f.stringCreate(0, path, 0x08000100) // UTF-8
		if paths[i] == 0 {
			return nil, fmt.Errorf("FSEvents: invalid path %q", path)
		}
		defer f.release(paths[i])
	}
	array := f.arrayCreate(0, &paths[0], len(paths), f.arrayCallbacks)
	if array == 0 {
		return nil, errors.New("FSEvents: path array creation failed")
	}
	defer f.release(array)
	key := uintptr(eventID.Add(1))
	ctx := [5]uintptr{0, key}
	const watchRootAndFiles = 0x04 | 0x10
	stream := f.create(0, f.callback, &ctx, array, ^uint64(0), 0.04, watchRootAndFiles)
	if stream == 0 {
		return nil, errors.New("FSEvents: stream creation failed")
	}
	q := f.queue("jijm.git.events", 0)
	if q == 0 {
		f.drop(stream)
		return nil, errors.New("FSEvents: queue creation failed")
	}
	f.setQueue(stream, q)
	eventSinks.Store(key, send)
	release := func() { eventSinks.Delete(key); f.invalidate(stream); f.drop(stream); f.releaseQueue(q) }
	if !f.start(stream) {
		release()
		return nil, errors.New("FSEvents: stream start failed")
	}
	return func() { f.stop(stream); release() }, nil
}
