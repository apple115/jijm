package localstore

import (
	"context"
	"jijm/internal/fileutil"
	"os"
	"sync"
	"time"
)

type AsyncFileWriter struct {
	mu      sync.Mutex
	delay   time.Duration
	pending map[string]asyncFileWrite
	writing bool
	waiters []chan error
	lastErr error
	onErr   func(path string, err error)
	timer   *time.Timer
	wake    chan struct{}
	started bool
}

type asyncFileWrite struct {
	data []byte
	opts fileutil.AtomicWriteOptions
}

func NewAsyncFileWriter(delay time.Duration) *AsyncFileWriter {
	if delay <= 0 {
		delay = 150 * time.Millisecond
	}
	return &AsyncFileWriter{
		delay:   delay,
		pending: make(map[string]asyncFileWrite),
		wake:    make(chan struct{}, 1),
	}
}

func (w *AsyncFileWriter) SetErrorHandler(fn func(path string, err error)) {
	w.mu.Lock()
	w.onErr = fn
	w.mu.Unlock()
}

func (w *AsyncFileWriter) Write(path string, data []byte, opts fileutil.AtomicWriteOptions, urgent bool) {
	if path == "" {
		return
	}
	copied := append([]byte(nil), data...)
	w.mu.Lock()
	w.pending[path] = asyncFileWrite{data: copied, opts: opts}
	if !w.started {
		w.started = true
		go w.loop()
	}
	if urgent {
		if w.timer != nil {
			w.timer.Stop()
			w.timer = nil
		}
		w.mu.Unlock()
		w.signal()
		return
	}
	if w.timer == nil {
		w.timer = time.AfterFunc(w.delay, w.signal)
	}
	w.mu.Unlock()
}

func (w *AsyncFileWriter) ReadPendingOrDisk(path string) ([]byte, error) {
	w.mu.Lock()
	if item, ok := w.pending[path]; ok {
		out := append([]byte(nil), item.data...)
		w.mu.Unlock()
		return out, nil
	}
	w.mu.Unlock()
	return os.ReadFile(path)
}

func (w *AsyncFileWriter) Flush(ctx context.Context) error {
	ch := make(chan error, 1)
	w.mu.Lock()
	if len(w.pending) == 0 && !w.writing {
		err := w.lastErr
		w.lastErr = nil
		w.mu.Unlock()
		return err
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.waiters = append(w.waiters, ch)
	w.mu.Unlock()
	w.signal()

	if ctx == nil {
		return <-ch
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *AsyncFileWriter) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *AsyncFileWriter) loop() {
	for range w.wake {
		for {
			w.mu.Lock()
			if len(w.pending) == 0 {
				w.writing = false
				waiters := w.waiters
				w.waiters = nil
				err := w.lastErr
				w.lastErr = nil
				w.mu.Unlock()
				for _, ch := range waiters {
					ch <- err
					close(ch)
				}
				break
			}
			batch := w.pending
			w.pending = make(map[string]asyncFileWrite)
			w.writing = true
			if w.timer != nil {
				w.timer.Stop()
				w.timer = nil
			}
			onErr := w.onErr
			w.mu.Unlock()

			var batchErr error
			for path, item := range batch {
				if err := fileutil.WriteFileAtomic(path, item.data, item.opts); err != nil {
					if batchErr == nil {
						batchErr = err
					}
					if onErr != nil {
						onErr(path, err)
					}
				}
			}
			if batchErr != nil {
				w.mu.Lock()
				w.lastErr = batchErr
				w.mu.Unlock()
			}
		}
	}
}
