package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

// writeFileAtomic writes data to path through a temporary file in the same
// directory and a rename. The temporary file is 0600 before any data is
// written, so a partially written file is never visible under path.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		f.Close()
		os.Remove(tmp)
	}
	if err := f.Chmod(filePerm); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJSONAtomic(path string, v any) error {
	data, err := encodeJSON(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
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

// readJSONLines reads one JSON value per line. A truncated or otherwise
// unreadable line is skipped: an append that was cut short by a crash must not
// make the whole log unusable. This also covers the case where a later append
// isolates the truncated line on its own line.
func readJSONLines[T any](path string) ([]T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	lines := bytes.Split(data, []byte{'\n'})
	out := make([]T, 0, len(lines))
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(line, &v); err != nil {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// appendJSONLine appends one JSON value and fsyncs it. If the file was cut off
// mid-line by an earlier crash, a newline is written first so the truncated
// remainder stays isolated on its own ignored line.
func appendJSONLine(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, filePerm)
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	if statErr == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			data = append([]byte{'\n'}, data...)
		}
	}
	data = append(data, '\n')
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
