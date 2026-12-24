package host

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
)

type ChatControl interface {
	Restart(ctx context.Context, chatID string) error
	CanRestart() bool
}

type FilesSearchResult = model.FilesSearchResult

// FileSearch is defined in internal/core; aliased here.
type FileSearch = core.FileSearchPort
