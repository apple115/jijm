package doc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"jijm/internal/fileutil"
	"log"
	"os"
	"path/filepath"
	"strings"

	moegojson "github.com/MoeForge/moego/json"
)

var ErrCorrupt = errors.New("doc: snapshot and backup are unreadable")

type Store struct {
	dir string
}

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

func (s *Store) SaveWorkspace(w *Workspace) error {
	return s.saveWorkspace(w, false)
}

func (s *Store) saveWorkspace(w *Workspace, backupNew bool) error {
	if w == nil {
		return errors.New("doc: nil workspace")
	}
	cp := w.Snapshot()
	data, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return fmt.Errorf("doc: marshal workspace: %w", err)
	}
	data, err = encodeSnapshot(data)
	if err != nil {
		return fmt.Errorf("doc: compress workspace snapshot: %w", err)
	}
	return writeSnapshot(s.workspaceSnapshotPath(), data, backupNew)
}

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

func (s *Store) AppendWorkspaceOp(op Op) error {
	if op.Doc != "workspace" {
		return fmt.Errorf("doc: workspace log got document %q", op.Doc)
	}
	return appendOp(s.workspaceOpsPath(), op)
}

func (s *Store) AppendWorkspaceOps(ops []Op) error {
	if len(ops) == 0 {
		return nil
	}
	for _, op := range ops {
		if op.Doc != "workspace" {
			return fmt.Errorf("doc: workspace log got document %q", op.Doc)
		}
	}
	return appendOps(s.workspaceOpsPath(), ops)
}

func (s *Store) ReadWorkspaceOps() ([]Op, error) {
	return readOps(s.workspaceOpsPath())
}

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
		if err := moegojson.Unmarshal(line, &op); err != nil {
			continue
		}
		ops = append(ops, op)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return ops, nil
}

func (s *Store) CompactWorkspace(w *Workspace) error {
	return s.CompactWorkspaceWithPending(w, w.PendingOps())
}

func (s *Store) CompactWorkspaceWithPending(w *Workspace, pending []Op) error {
	if err := s.saveWorkspace(w, true); err != nil {
		return err
	}
	return writeOps(s.workspaceOpsPath(), pending)
}

func (s *Store) SaveChat(c *ChatDoc) error {
	return s.saveChat(c, false)
}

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
	data, err = encodeSnapshot(data)
	if err != nil {
		return fmt.Errorf("doc: compress chat %s snapshot: %w", c.ChatID, err)
	}
	return writeSnapshot(s.chatSnapshotPath(c.ChatID), data, backupNew)
}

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

func (s *Store) AppendChatOp(id string, op Op) error {
	if !validChatID(id) {
		return fmt.Errorf("doc: invalid chat id %q", id)
	}
	if op.Doc != "chat-"+id {
		return fmt.Errorf("doc: chat %s log got document %q", id, op.Doc)
	}
	return appendOp(s.chatOpsPath(id), op)
}

func (s *Store) AppendChatOps(id string, ops []Op) error {
	if len(ops) == 0 {
		return nil
	}
	if !validChatID(id) {
		return fmt.Errorf("doc: invalid chat id %q", id)
	}
	wantDoc := "chat-" + id
	for _, op := range ops {
		if op.Doc != wantDoc {
			return fmt.Errorf("doc: chat %s log got document %q", id, op.Doc)
		}
	}
	return appendOps(s.chatOpsPath(id), ops)
}

func (s *Store) ChatSnapshotPath(id string) string {
	return s.chatSnapshotPath(id)
}

func (s *Store) ChatOpsPath(id string) string {
	return s.chatOpsPath(id)
}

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

func (s *Store) ReadChatOps(id string) ([]Op, error) {
	if !validChatID(id) {
		return nil, fmt.Errorf("doc: invalid chat id %q", id)
	}
	return readOps(s.chatOpsPath(id))
}

func (s *Store) CompactChat(c *ChatDoc) error {
	return s.CompactChatWithPending(c, c.PendingOps())
}

func (s *Store) CompactChatWithPending(c *ChatDoc, pending []Op) error {
	if err := s.saveChat(c, true); err != nil {
		return err
	}
	return writeOps(s.chatOpsPath(c.ChatID), pending)
}

func (s *Store) loadSnapshot(path string, decode func([]byte) error) (bool, error) {
	decodeFile := func(data []byte) error {
		plain, err := decodeSnapshot(data)
		if err != nil {
			return err
		}
		return decode(plain)
	}
	primary, err := os.ReadFile(path)
	if err == nil {
		primaryErr := decodeFile(primary)
		if primaryErr == nil {
			return true, nil
		}
		bak, bakErr := os.ReadFile(path + ".bak")
		if bakErr == nil && decodeFile(bak) == nil {
			if err := preserveCorrupt(path); err != nil {
				return false, err
			}
			log.Printf("doc: %s: %v; recovered from backup", path, primaryErr)
			return true, nil
		}
		return false, fmt.Errorf("doc: %s: %w", path, ErrCorrupt)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	bak, bakErr := os.ReadFile(path + ".bak")
	if bakErr == nil {
		if decodeFile(bak) == nil {
			log.Printf("doc: %s: snapshot missing; recovered from backup", path)
			return true, nil
		}
		return false, fmt.Errorf("doc: %s: %w", path, ErrCorrupt)
	}
	if !errors.Is(bakErr, os.ErrNotExist) {
		return false, bakErr
	}
	return false, nil
}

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

func writeSnapshot(path string, data []byte, backupNew bool) error {
	if !backupNew {
		if err := backupFile(path); err != nil {
			return err
		}
	}
	if err := fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{Perm: 0o600, Fixed: true}); err != nil {
		return err
	}
	if backupNew {
		return fileutil.WriteFileAtomic(path+".bak", data, fileutil.AtomicWriteOptions{Perm: 0o600, Fixed: true})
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
	return fileutil.WriteFileAtomic(path+".bak", data, fileutil.AtomicWriteOptions{Perm: 0o600, Fixed: true})
}

func appendOp(path string, op Op) error {
	return fileutil.AppendJSONLine(path, op, fileutil.TailTruncate)
}

func appendOps(path string, ops []Op) error {
	return fileutil.AppendJSONLines(path, ops, fileutil.TailTruncate)
}

func readOps(path string) ([]Op, error) {
	ops, err := fileutil.ReadJSONLinesWithDecoder[Op](path, fileutil.TailTruncate, moegojson.Unmarshal)
	if err != nil {
		return nil, fmt.Errorf("doc: %w", err)
	}
	return ops, nil
}

func repairOpLog(path string) error {
	return fileutil.RepairTail(path, fileutil.TailTruncate)
}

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
	return fileutil.WriteFileAtomic(path, buf.Bytes(), fileutil.AtomicWriteOptions{Perm: 0o600, Fixed: true})
}

func truncateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}
