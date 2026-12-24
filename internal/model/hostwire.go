package model

import (
	"errors"
	"time"
)

const (
	ChatTerminalAddressPrefix = "term:"

	MaxFilesListEntries = 2000

	MaxFilesReadBytes = 1 << 20

	FilesBinarySampleBytes = 8 << 10

	FilesSearchMaxLimit = 200

	FilesSearchScanLimit = 6000

	FilesSearchDeadline = time.Second

	MaxTerminalCols = 1000
	MaxTerminalRows = 500

	DefaultTerminalCols = 100
	DefaultTerminalRows = 30

	MaxImagePixels = 40 << 20
)

var ErrTerminalUnavailable = errors.New("host: terminal unavailable")

type ProjectRef struct {
	ProjectID       string
	RunID           string
	TerminalAddress string
	Machine         string
	Cwd             string
}

type FileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

type TerminalFrame struct {
	Cols, Rows int
	Data       []byte
	Closed     bool
	ExitCode   *int
	Error      string
}
