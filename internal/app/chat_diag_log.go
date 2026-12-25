package app

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jijm/internal/diag"
)

const (
	chatDiagLogFileName = "chat-pagination.log.jsonl"
	chatDiagLogMaxBytes = 2 << 20
)

type rotatingLogWriter struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	file    *os.File
	size    int64
}

func (w *rotatingLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
			return 0, err
		}
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 0, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return 0, err
		}
		w.file = f
		w.size = info.Size()
	}
	if w.maxSize > 0 && w.size+int64(len(p)) > w.maxSize {
		_ = w.file.Close()
		w.file = nil
		_ = os.Rename(w.path, w.path+".1")
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return 0, err
		}
		w.file = f
		w.size = 0
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

var (
	chatDiagMu     sync.Mutex
	chatDiagLogger *diag.Logger
	chatDiagPath   string
)

func chatDiagLogPath() string {
	dir := guiCacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, chatDiagLogFileName)
}

func getChatDiagLogger() *diag.Logger {
	chatDiagMu.Lock()
	defer chatDiagMu.Unlock()
	if chatDiagLogger != nil && chatDiagPath == "" && testing.Testing() {
		return chatDiagLogger
	}
	if testing.Testing() {
		return nil
	}
	path := chatDiagLogPath()
	if path == "" {
		return nil
	}
	if chatDiagLogger == nil || chatDiagPath != path {
		chatDiagPath = path
		chatDiagLogger = diag.NewLogger(&rotatingLogWriter{
			path:    path,
			maxSize: chatDiagLogMaxBytes,
		})
	}
	return chatDiagLogger
}

func logChatDiag(event string, fields map[string]any) {
	logger := getChatDiagLogger()
	if logger == nil {
		return
	}
	_ = logger.Info(event, fields)
}

func logChatDiagWarn(event string, fields map[string]any) {
	logger := getChatDiagLogger()
	if logger == nil {
		return
	}
	_ = logger.Warn(event, fields)
}

func chatItemBounds(items []ChatItem) (first, last string) {
	if len(items) == 0 {
		return "", ""
	}
	first = chatItemDiagID(items[0])
	last = chatItemDiagID(items[len(items)-1])
	return first, last
}

func chatItemDiagID(it ChatItem) string {
	if it.DocID != "" {
		return it.DocID
	}
	return it.ID
}

func chatDiagDocMismatch(c *chatState) bool {
	if c == nil || c.docTotal <= 0 || c.docHasMoreBefore {
		return false
	}
	return len(c.items) < c.docTotal
}
