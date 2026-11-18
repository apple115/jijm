package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"jijm/internal/fsutil"
)

const (
	dirPerm  fs.FileMode = 0700
	filePerm fs.FileMode = 0600
)

func ensureRoot(root string) error {
	if root == "" {
		return errors.New("bot: empty root directory")
	}
	if err := os.MkdirAll(root, dirPerm); err != nil {
		return err
	}
	return os.Chmod(root, dirPerm)
}

func inboxPath(root string) string { return filepath.Join(root, "inbox.jsonl") }
func inboxStatePath(root string) string {
	return filepath.Join(root, "inbox.state.json")
}
func runsPath(root string) string   { return filepath.Join(root, "runs.jsonl") }
func timersPath(root string) string { return filepath.Join(root, "timers.json") }
func outboxPath(root string) string { return filepath.Join(root, "outbox.json") }

func writeJSONAtomic(path string, v any) error {
	return fsutil.WriteJSONAtomic(path, filePerm, v)
}

func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	// A snapshot cut off by a crash or a manual edit must not make the bot
	// unopenable. The caller starts from empty state; append-only logs are
	// handled by readJSONLines instead.
	if err := json.Unmarshal(data, v); err != nil {
		return nil
	}
	return nil
}

func readJSONLines[T any](path string) ([]T, error) {
	return fsutil.ReadJSONLines[T](path, fsutil.TailIsolate)
}

func appendJSONLine(path string, v any) error {
	return fsutil.AppendJSONLine(path, v, fsutil.TailIsolate)
}
