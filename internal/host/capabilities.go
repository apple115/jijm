package host

import "context"

type ChatControl interface {
	Restart(ctx context.Context, chatID string) error
	CanRestart() bool
}

type FilesSearchResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated,omitempty"`
}

type FileSearch interface {
	SearchFiles(ctx context.Context, project ProjectRef, query string, limit int) (FilesSearchResult, error)
	CanSearch() bool
}
