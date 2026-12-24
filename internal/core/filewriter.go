package core

import (
	"context"

	"jijm/internal/fileutil"
)

// AsyncFileWriter is the debounced file writer hostcore uses for
// document-adjacent writes. *localstore.AsyncFileWriter implements it.
type AsyncFileWriter interface {
	Write(path string, data []byte, opts fileutil.AtomicWriteOptions, urgent bool)
	ReadPendingOrDisk(path string) ([]byte, error)
	Flush(ctx context.Context) error
	SetErrorHandler(fn func(path string, err error))
}
