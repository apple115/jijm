package core

import (
	"context"

	"jijm/internal/fileutil"
)

type AsyncFileWriter interface {
	Write(path string, data []byte, opts fileutil.AtomicWriteOptions, urgent bool)
	ReadPendingOrDisk(path string) ([]byte, error)
	Flush(ctx context.Context) error
	SetErrorHandler(fn func(path string, err error))
}
