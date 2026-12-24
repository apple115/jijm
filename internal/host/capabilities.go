package host

import (
	"context"
	"jijm/internal/model"
)

type ChatControl interface {
	Restart(ctx context.Context, chatID string) error
	CanRestart() bool
}

type FilesSearchResult = model.FilesSearchResult

type FileSearch interface {
	SearchFiles(ctx context.Context, project ProjectRef, query string, limit int) (FilesSearchResult, error)
	CanSearch() bool
}
