package model

import (
	"errors"
	"time"
)

// Bounds shared by the host's Files/Terminal domains and their callers.
const (
	// ChatTerminalAddressPrefix prefixes a chat-owned terminal address.
	ChatTerminalAddressPrefix = "term:"
	// MaxFilesListEntries caps one listing.
	MaxFilesListEntries = 2000
	// MaxFilesReadBytes caps one file read's text.
	MaxFilesReadBytes = 1 << 20
	// FilesBinarySampleBytes is how much of a file decides binary-ness.
	FilesBinarySampleBytes = 8 << 10
	// FilesSearchMaxLimit caps returned search hits.
	FilesSearchMaxLimit = 200
	// FilesSearchScanLimit caps scanned entries per search.
	FilesSearchScanLimit = 6000
	// FilesSearchDeadline bounds one search scan.
	FilesSearchDeadline = time.Second
	// MaxTerminalCols and MaxTerminalRows bound an attachment size.
	MaxTerminalCols = 1000
	MaxTerminalRows = 500
	// DefaultTerminalCols and DefaultTerminalRows stand in for a view
	// that has not laid out yet.
	DefaultTerminalCols = 100
	DefaultTerminalRows = 30
	// MaxImagePixels caps decoded image size for wire normalization.
	MaxImagePixels = 40 << 20
)

// ErrTerminalUnavailable means the host has no screen to attach to now.
var ErrTerminalUnavailable = errors.New("host: terminal unavailable")

// ProjectRef is the target a panel reads from, not only a project id.
type ProjectRef struct {
	ProjectID       string
	RunID           string
	TerminalAddress string
	Machine         string
	Cwd             string
}

// FileEntry is one row of a listing. Path is project-relative and
// slash-separated; Size is zero for a directory.
type FileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// TerminalFrame is one framed VT chunk from a terminal attachment.
type TerminalFrame struct {
	Cols, Rows int
	Data       []byte
	Closed     bool
	ExitCode   *int
	Error      string
}
