package doc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrCorrupt reports that a snapshot exists but neither it nor its backup can
// be decoded. The store refuses to load rather than start empty: the op log may
// have been compacted, and saving an empty document would overwrite the only
// remaining bytes with a fresh one.
var ErrCorrupt = errors.New("doc: snapshot and backup are unreadable")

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
	return s.saveWorkspace(w, false)
}

// saveWorkspace writes one workspace snapshot. backupNew also writes the new
// bytes as the backup; compaction asks for that because it truncates the op
// log right after, leaving the snapshot as the only copy of the applied ops.
func (s *Store) saveWorkspace(w *Workspace, backupNew bool) error {
	if w == nil {
		return errors.New("doc: nil workspace")
	}
	cp := w.Snapshot()
	data, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return fmt.Errorf("doc: marshal workspace: %w", err)
	}
	return writeSnapshot(s.workspaceSnapshotPath(), data, backupNew)
}

// LoadWorkspace reads the snapshot (falling back to .bak) and replays the op
// log. A missing snapshot starts an empty workspace.
func (s *Store) LoadWorkspace() (*Workspace, error) {
	w := NewWorkspace("", 0)
	path := s.workspaceSnapshotPath()
	found, err := s.loadSnapshot(path, func(data []byte) error {
		next := NewWorkspace("", 0)
		if err := json.Unmarshal(data, next); err != nil {
			return err
		}
		w = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !found {
		w = NewWorkspace("", 0)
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

// ReadWorkspaceOpsTail reads at most the last maxBytes of the workspace op
// log, streaming line by line. It is the bounded history scan the project
// binding repair uses, not the state load: a window that starts inside a line
// drops that fragment, and a malformed line is skipped rather than failing
// the read. maxBytes <= 0 reads the whole log.
func (s *Store) ReadWorkspaceOpsTail(maxBytes int64) ([]Op, error) {
	f, err := os.Open(s.workspaceOpsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	skipPartial := false
	if maxBytes > 0 {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if start := info.Size() - maxBytes; start > 0 {
			// A byte read before the window says whether the window begins on
			// a line boundary; only a mid-line start drops its first line.
			if _, err := f.Seek(start-1, io.SeekStart); err != nil {
				return nil, err
			}
			var prev [1]byte
			if _, err := io.ReadFull(f, prev[:]); err != nil {
				return nil, err
			}
			skipPartial = prev[0] != '\n'
		}
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var ops []Op
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if skipPartial {
			skipPartial = false
			continue
		}
		if len(line) == 0 {
			continue
		}
		var op Op
		if err := json.Unmarshal(line, &op); err != nil {
			continue
		}
		ops = append(ops, op)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return ops, nil
}

// CompactWorkspace writes a fresh snapshot and clears the applied op log.
// Ops still waiting on a sequence gap stay in the log so replay can buffer
// them again.
//
// Both the snapshot and its backup are written before the log is truncated.
// After truncation the snapshot is the only copy of every applied op, so the
// backup must be at least as new as it; otherwise a corrupt primary would
// recover an older backup and lose the writes the truncated log held. The
// order is crash-safe: primary, then backup, then log. A crash before the
// truncation leaves the full log, so either the new primary or the old backup
// replays to the same state; a crash after it leaves two copies of the state
// the truncated log depends on.
func (s *Store) CompactWorkspace(w *Workspace) error {
	if err := s.saveWorkspace(w, true); err != nil {
		return err
	}
	return writeOps(s.workspaceOpsPath(), w.PendingOps())
}

// SaveChat writes one chat's materialized state.
func (s *Store) SaveChat(c *ChatDoc) error {
	return s.saveChat(c, false)
}

// saveChat writes one chat snapshot; see saveWorkspace for backupNew.
func (s *Store) saveChat(c *ChatDoc, backupNew bool) error {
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
	return writeSnapshot(s.chatSnapshotPath(c.ChatID), data, backupNew)
}

// LoadChat reads one chat snapshot and replays its op log.
func (s *Store) LoadChat(id string) (*ChatDoc, error) {
	if !validChatID(id) {
		return nil, fmt.Errorf("doc: invalid chat id %q", id)
	}
	c := NewChatDoc(id)
	path := s.chatSnapshotPath(id)
	found, err := s.loadSnapshot(path, func(data []byte) error {
		next := NewChatDoc(id)
		if err := json.Unmarshal(data, next); err != nil {
			return err
		}
		c = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !found {
		c = NewChatDoc(id)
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

// DeleteChat removes one chat document's snapshot, backup and op log. A
// missing file is not an error, so deletion can be retried after a partial
// removal.
func (s *Store) DeleteChat(id string) error {
	if !validChatID(id) {
		return fmt.Errorf("doc: invalid chat id %q", id)
	}
	snapshot := s.chatSnapshotPath(id)
	var firstErr error
	for _, path := range []string{snapshot, snapshot + ".bak", s.chatOpsPath(id)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ReadChatOps reads one chat's op log.
func (s *Store) ReadChatOps(id string) ([]Op, error) {
	if !validChatID(id) {
		return nil, fmt.Errorf("doc: invalid chat id %q", id)
	}
	return readOps(s.chatOpsPath(id))
}

// CompactChat writes a fresh chat snapshot and clears the applied op log.
// Ops still waiting on a sequence gap stay in the log so replay can buffer
// them again. The primary and backup are written before the truncation; see
// CompactWorkspace for the ordering argument.
func (s *Store) CompactChat(c *ChatDoc) error {
	if err := s.saveChat(c, true); err != nil {
		return err
	}
	return writeOps(s.chatOpsPath(c.ChatID), c.PendingOps())
}

// loadSnapshot decodes path through decode, falling back to the .bak copy. It
// reports found=false only when neither file exists (a fresh document). A
// corrupt primary with a readable backup is renamed to .corrupt before the
// backup is used, so the next save cannot copy it over the good backup.
func (s *Store) loadSnapshot(path string, decode func([]byte) error) (bool, error) {
	primary, err := os.ReadFile(path)
	if err == nil {
		if decode(primary) == nil {
			return true, nil
		}
		bak, bakErr := os.ReadFile(path + ".bak")
		if bakErr == nil && decode(bak) == nil {
			if err := preserveCorrupt(path); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, fmt.Errorf("doc: %s: %w", path, ErrCorrupt)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	bak, bakErr := os.ReadFile(path + ".bak")
	if bakErr == nil {
		if decode(bak) == nil {
			return true, nil
		}
		return false, fmt.Errorf("doc: %s: %w", path, ErrCorrupt)
	}
	if !errors.Is(bakErr, os.ErrNotExist) {
		return false, bakErr
	}
	return false, nil
}

// preserveCorrupt moves a snapshot that failed to decode aside instead of
// letting the next save use it as the backup.
func preserveCorrupt(path string) error {
	corrupt := path + ".corrupt"
	if err := os.Remove(corrupt); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("doc: preserve corrupt snapshot: %w", err)
	}
	if err := os.Rename(path, corrupt); err != nil {
		return fmt.Errorf("doc: preserve corrupt snapshot: %w", err)
	}
	return nil
}

// writeSnapshot writes one document snapshot. backupNew makes the new bytes
// the backup too, ordered after the primary so a crash between the two writes
// still leaves the previous backup beside the new primary and the untruncated
// log. The ordinary path copies the previous primary to .bak first.
func writeSnapshot(path string, data []byte, backupNew bool) error {
	if !backupNew {
		if err := backupFile(path); err != nil {
			return err
		}
	}
	if err := writeFileAtomic(path, data, 0600); err != nil {
		return err
	}
	if backupNew {
		return writeFileAtomic(path+".bak", data, 0600)
	}
	return nil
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
	if err := repairOpLog(path); err != nil {
		return err
	}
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
	endsWithNewline := data[len(data)-1] == '\n'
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
			if i == last && !endsWithNewline {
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

// repairOpLog drops a partial final line before the next append. Without
// this, the new op would be concatenated onto the partial JSON.
func repairOpLog(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return nil
	}
	if idx := bytes.LastIndexByte(data, '\n'); idx >= 0 {
		return os.Truncate(path, int64(idx+1))
	}
	return os.Truncate(path, 0)
}

// writeOps atomically replaces an op log with the given ops.
func writeOps(path string, ops []Op) error {
	if len(ops) == 0 {
		return truncateFile(path)
	}
	var buf bytes.Buffer
	for _, op := range ops {
		data, err := json.Marshal(op)
		if err != nil {
			return fmt.Errorf("doc: marshal op: %w", err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	return writeFileAtomic(path, buf.Bytes(), 0600)
}

func truncateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}
