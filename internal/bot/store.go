package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"jijm/internal/fileutil"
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

func writeJSONAtomic(path string, v any) error {
	return fileutil.WriteJSONAtomic(path, filePerm, v)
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
	return fileutil.ReadJSONLines[T](path, fileutil.TailIsolate)
}

func appendJSONLine(path string, v any) error {
	return fileutil.AppendJSONLine(path, v, fileutil.TailIsolate)
}

// store is the durable backing for one Engine. The in-memory algorithms in
// Inbox, Timers, Outbox and Runs are shared by every backend, so the file and
// SQLite implementations preserve the same runtime semantics.
type store interface {
	loadInbox() ([]Event, inboxState, error)
	appendEvent(Event) error
	saveInboxState(inboxState) error
	loadTimers() ([]Timer, error)
	saveTimers([]Timer) error
	loadOutbox() (outboxFile, error)
	saveOutbox(outboxFile) error
	loadRuns() ([]RunRecord, error)
	appendRun(RunRecord) error
	close() error
}

// fileStore is the historical JSON/JSONL layout. Engine.Open keeps it for
// tests and for reading state written by older builds; production opens the
// SQLite store instead.
type fileStore struct {
	root string
}

func (s *fileStore) loadInbox() ([]Event, inboxState, error) {
	events, err := readJSONLines[Event](inboxPath(s.root))
	if err != nil {
		return nil, inboxState{}, err
	}
	var state inboxState
	if err := readJSONFile(inboxStatePath(s.root), &state); err != nil {
		return nil, inboxState{}, err
	}
	return events, state, nil
}

func (s *fileStore) appendEvent(e Event) error {
	return appendJSONLine(inboxPath(s.root), e)
}

func (s *fileStore) saveInboxState(state inboxState) error {
	return writeJSONAtomic(inboxStatePath(s.root), state)
}

func (s *fileStore) loadTimers() ([]Timer, error) {
	var file timersFile
	if err := readJSONFile(timersPath(s.root), &file); err != nil {
		return nil, err
	}
	return file.Timers, nil
}

func (s *fileStore) saveTimers(timers []Timer) error {
	if timers == nil {
		timers = []Timer{}
	}
	return writeJSONAtomic(timersPath(s.root), timersFile{Version: 1, Timers: timers})
}

func (s *fileStore) loadOutbox() (outboxFile, error) {
	var file outboxFile
	if err := readJSONFile(outboxPath(s.root), &file); err != nil {
		return outboxFile{}, err
	}
	return file, nil
}

func (s *fileStore) saveOutbox(file outboxFile) error {
	file.Version = 1
	if file.Messages == nil {
		file.Messages = []Outbound{}
	}
	return writeJSONAtomic(outboxPath(s.root), file)
}

func (s *fileStore) loadRuns() ([]RunRecord, error) {
	return readJSONLines[RunRecord](runsPath(s.root))
}

func (s *fileStore) appendRun(rec RunRecord) error {
	return appendJSONLine(runsPath(s.root), rec)
}

func (s *fileStore) close() error { return nil }
