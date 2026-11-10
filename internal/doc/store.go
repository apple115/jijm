package doc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store owns one document directory: a snapshot plus a JSONL op log per
// document. Writes are atomic; the previous snapshot is kept as .bak.
type Store struct {
	dir string
}

// OpenStore creates dir when needed and returns a store rooted there.
func OpenStore(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("doc: empty store directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("doc: create store %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) workspaceSnapshotPath() string {
	return filepath.Join(s.dir, "workspace.snapshot.json")
}

func (s *Store) workspaceOpsPath() string {
	return filepath.Join(s.dir, "workspace.ops.jsonl")
}

func (s *Store) chatSnapshotPath(id string) string {
	return filepath.Join(s.dir, "chat-"+id+".snapshot.json")
}

func (s *Store) chatOpsPath(id string) string {
	return filepath.Join(s.dir, "chat-"+id+".ops.jsonl")
}

func validChatID(id string) bool {
	return id != "" && id != "." && id != ".." &&
		!strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

// SaveWorkspace writes the current materialized state. The previous snapshot
// is copied to .bak first.
func (s *Store) SaveWorkspace(w *Workspace) error {
	if w == nil {
		return errors.New("doc: nil workspace")
	}
	cp := w.Snapshot()
	data, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return fmt.Errorf("doc: marshal workspace: %w", err)
	}
	path := s.workspaceSnapshotPath()
	if err := backupFile(path); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

// LoadWorkspace reads the snapshot (falling back to .bak) and replays the op
// log. A missing snapshot starts an empty workspace.
func (s *Store) LoadWorkspace() (*Workspace, error) {
	w := NewWorkspace("", 0)
	path := s.workspaceSnapshotPath()
	data, err := readFileOrBackup(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else if err := json.Unmarshal(data, w); err != nil {
		bak, bakErr := os.ReadFile(path + ".bak")
		if bakErr != nil {
			return nil, fmt.Errorf("doc: decode workspace snapshot: %w", err)
		}
		w = NewWorkspace("", 0)
		if err := json.Unmarshal(bak, w); err != nil {
			return nil, fmt.Errorf("doc: decode workspace snapshot and backup: %w", err)
		}
	}
	ops, err := s.ReadWorkspaceOps()
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		if err := w.Apply(op); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// AppendWorkspaceOp appends one op to the workspace log.
func (s *Store) AppendWorkspaceOp(op Op) error {
	if op.Doc != "workspace" {
		return fmt.Errorf("doc: workspace log got document %q", op.Doc)
	}
	return appendOp(s.workspaceOpsPath(), op)
}

// ReadWorkspaceOps reads the workspace op log. A malformed last line is
// treated as a partial write and ignored.
func (s *Store) ReadWorkspaceOps() ([]Op, error) {
	return readOps(s.workspaceOpsPath())
}

// CompactWorkspace writes a fresh snapshot and clears the op log.
func (s *Store) CompactWorkspace(w *Workspace) error {
	if err := s.SaveWorkspace(w); err != nil {
		return err
	}
	return truncateFile(s.workspaceOpsPath())
}

// SaveChat writes one chat's materialized state.
func (s *Store) SaveChat(c *ChatDoc) error {
	if c == nil {
		return errors.New("doc: nil chat")
	}
	if !validChatID(c.ChatID) {
		return fmt.Errorf("doc: invalid chat id %q", c.ChatID)
	}
	cp := c.Snapshot()
	data, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return fmt.Errorf("doc: marshal chat %s: %w", c.ChatID, err)
	}
	path := s.chatSnapshotPath(c.ChatID)
	if err := backupFile(path); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

// LoadChat reads one chat snapshot and replays its op log.
func (s *Store) LoadChat(id string) (*ChatDoc, error) {
	if !validChatID(id) {
		return nil, fmt.Errorf("doc: invalid chat id %q", id)
	}
	c := NewChatDoc(id)
	path := s.chatSnapshotPath(id)
	data, err := readFileOrBackup(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else if err := json.Unmarshal(data, c); err != nil {
		bak, bakErr := os.ReadFile(path + ".bak")
		if bakErr != nil {
			return nil, fmt.Errorf("doc: decode chat %s snapshot: %w", id, err)
		}
		c = NewChatDoc(id)
		if err := json.Unmarshal(bak, c); err != nil {
			return nil, fmt.Errorf("doc: decode chat %s snapshot and backup: %w", id, err)
		}
	}
	ops, err := s.ReadChatOps(id)
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		if err := c.Apply(op); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// AppendChatOp appends one op to a chat log.
func (s *Store) AppendChatOp(id string, op Op) error {
	if !validChatID(id) {
		return fmt.Errorf("doc: invalid chat id %q", id)
	}
	if op.Doc != "chat-"+id {
		return fmt.Errorf("doc: chat %s log got document %q", id, op.Doc)
	}
	return appendOp(s.chatOpsPath(id), op)
}

// ReadChatOps reads one chat's op log.
func (s *Store) ReadChatOps(id string) ([]Op, error) {
	if !validChatID(id) {
		return nil, fmt.Errorf("doc: invalid chat id %q", id)
	}
	return readOps(s.chatOpsPath(id))
}

// CompactChat writes a fresh chat snapshot and clears its op log.
func (s *Store) CompactChat(c *ChatDoc) error {
	if err := s.SaveChat(c); err != nil {
		return err
	}
	return truncateFile(s.chatOpsPath(c.ChatID))
}

func readFileOrBackup(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.ReadFile(path + ".bak")
}

func backupFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return writeFileAtomic(path+".bak", data, 0600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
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

func appendOp(path string, op Op) error {
	data, err := json.Marshal(op)
	if err != nil {
		return fmt.Errorf("doc: marshal op: %w", err)
	}
	data = append(data, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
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

func readOps(path string) ([]Op, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	last := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if len(bytes.TrimSpace(lines[i])) > 0 {
			last = i
			break
		}
	}
	var ops []Op
	for i, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var op Op
		if err := json.Unmarshal(line, &op); err != nil {
			if i == last {
				// A crash can leave a partial final line; the snapshot plus
				// the earlier ops are still a consistent state.
				continue
			}
			return nil, fmt.Errorf("doc: read %s line %d: %w", path, i+1, err)
		}
		ops = append(ops, op)
	}
	return ops, nil
}

func truncateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}
