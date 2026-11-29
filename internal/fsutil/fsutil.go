package fsutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// TailRepairStrategy controls how RepairTail, AppendJSONLine, and ReadJSONLines
// handle a partial or malformed line in a JSONL file.
type TailRepairStrategy int

const (
	// TailIsolate (used by bot) skips malformed lines on read and prepends a
	// newline before appending if the file does not end with '\n', isolating any
	// crash-truncated remainder on its own ignored line.
	TailIsolate TailRepairStrategy = iota

	// TailTruncate (used by doc) drops a partial final line (when the file does
	// not end with '\n') on read or before appending, while returning an error
	// on any complete line that fails to unmarshal.
	TailTruncate
)

// AtomicWriteOptions configures atomic file and JSON writes.
type AtomicWriteOptions struct {
	Perm    fs.FileMode
	DirPerm fs.FileMode // If non-zero, creates parent directories with os.MkdirAll.
	Fixed   bool        // Use path+".tmp" instead of os.CreateTemp in the parent dir.
	NoSync  bool        // Skip f.Sync() before close/rename when caller intentionally omits fsync.
}

// WriteFileAtomic writes data to path via a sibling temporary file and renames
// it into place. By default it creates a temp file in filepath.Dir(path), sets
// mode 0600 (or opts.Perm), fsyncs, closes, and renames.
func WriteFileAtomic(path string, data []byte, opts AtomicWriteOptions) error {
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(path)
	if opts.DirPerm != 0 {
		if err := os.MkdirAll(dir, opts.DirPerm); err != nil {
			return err
		}
	}
	if opts.Fixed {
		tmp := path + ".tmp"
		if opts.NoSync {
			if err := os.WriteFile(tmp, data, perm); err != nil {
				return err
			}
			if err := os.Rename(tmp, path); err != nil {
				_ = os.Remove(tmp)
				return err
			}
			return nil
		}
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}

	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if !opts.NoSync {
		if err := f.Sync(); err != nil {
			cleanup()
			return err
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// EncodeJSON marshals v as indented JSON with a trailing newline and HTML
// escaping disabled.
func EncodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteJSONAtomic encodes v as indented JSON and writes it atomically to path
// with fsync enabled.
func WriteJSONAtomic(path string, perm fs.FileMode, v any) error {
	return WriteJSONAtomicWithOptions(path, v, AtomicWriteOptions{
		Perm:    perm,
		DirPerm: 0o700,
	})
}

// WriteJSONAtomicWithOptions encodes v as indented JSON and writes it atomically
// to path using opts.
func WriteJSONAtomicWithOptions(path string, v any, opts AtomicWriteOptions) error {
	data, err := EncodeJSON(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, opts)
}

// RepairTail repairs a crash-interrupted tail of a JSONL file according to strategy:
//   - TailTruncate truncates any trailing line that does not end with '\n'.
//   - TailIsolate appends a '\n' if the file is non-empty and does not end with '\n'.
func RepairTail(path string, strategy TailRepairStrategy) error {
	switch strategy {
	case TailTruncate:
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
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
	case TailIsolate:
		f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || info.Size() == 0 {
			return err
		}
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil || last[0] == '\n' {
			return nil
		}
		if _, err := f.Write([]byte{'\n'}); err != nil {
			return err
		}
		return f.Sync()
	default:
		return fmt.Errorf("fsutil: unknown tail repair strategy %d", strategy)
	}
}

// ReadJSONLines reads one JSON value per line from path. Missing files return
// (nil, nil). Behavior on malformed lines depends on strategy:
//   - TailIsolate skips any line that fails to unmarshal.
//   - TailTruncate ignores a malformed final line only when the file does not
//     end with '\n', and returns an error on any other malformed line.
func ReadJSONLines[T any](path string, strategy TailRepairStrategy) ([]T, error) {
	return ReadJSONLinesWithDecoder[T](path, strategy, json.Unmarshal)
}

func ReadJSONLinesWithDecoder[T any](path string, strategy TailRepairStrategy, decode func([]byte, any) error) ([]T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	endsWithNewline := data[len(data)-1] == '\n'
	lines := bytes.Split(data, []byte{'\n'})
	last := -1
	if strategy == TailTruncate {
		for i := len(lines) - 1; i >= 0; i-- {
			if len(bytes.TrimSpace(lines[i])) > 0 {
				last = i
				break
			}
		}
	}
	out := make([]T, 0, len(lines))
	for i, line := range lines {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var v T
		if err := decode(trimmed, &v); err != nil {
			if strategy == TailIsolate {
				continue
			}
			if i == last && !endsWithNewline {
				continue
			}
			return nil, fmt.Errorf("read %s line %d: %w", path, i+1, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// AppendJSONLine appends a single JSON value to path, repairing any partial
// tail according to strategy, and fsyncs the file before closing.
func AppendJSONLine(path string, v any, strategy TailRepairStrategy) error {
	return AppendJSONLines(path, []any{v}, strategy)
}

func AppendJSONLines[T any](path string, values []T, strategy TailRepairStrategy) error {
	if len(values) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, v := range values {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	payload := buf.Bytes()
	switch strategy {
	case TailTruncate:
		if err := RepairTail(path, TailTruncate); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.Write(payload); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	case TailIsolate:
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		info, statErr := f.Stat()
		if statErr == nil && info.Size() > 0 {
			var last [1]byte
			if _, err := f.ReadAt(last[:], info.Size()-1); err == nil && last[0] != '\n' {
				payload = append([]byte{'\n'}, payload...)
			}
		}
		if _, err := f.Write(payload); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	default:
		return fmt.Errorf("fsutil: unknown tail repair strategy %d", strategy)
	}
}

// ExecutableSpec describes how FindExecutable locates a binary across
// environment variables, user settings, PATH, and standard macOS/Unix install
// directories.
type ExecutableSpec struct {
	Name       string
	EnvVar     string
	Configured string

	// ExtraCandidates returns additional candidate paths (e.g. nvm/fnm for node)
	// given the user's home directory.
	ExtraCandidates func(home string) []string

	// Optional error customizers; if nil, sensible defaults are used.
	MissingEnvError        func(envVal, searched string) error
	MissingConfiguredError func(configured, searched string) error
	NotFoundError          func(searched string) error

	// Test seams; when nil, os.Stat / exec.LookPath / os.UserHomeDir are used.
	FileExists  func(string) bool
	LookPath    func(string) (string, error)
	UserHomeDir func() (string, error)
}

// StandardExecutableCandidates returns the standard fallback paths for a
// graphical launch (/opt/homebrew/bin, /usr/local/bin, ~/.local/bin, ~/bin, /usr/bin)
// plus any ExtraCandidates.
func StandardExecutableCandidates(name string, homeDir func() (string, error), extra func(home string) []string) []string {
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	out := []string{
		filepath.Join("/opt/homebrew/bin", name),
		filepath.Join("/usr/local/bin", name),
	}
	home, err := homeDir()
	if err == nil && home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", name),
			filepath.Join(home, "bin", name),
		)
	}
	out = append(out, filepath.Join("/usr/bin", name))
	if extra != nil && err == nil && home != "" {
		out = append(out, extra(home)...)
	}
	return out
}

// FindExecutable resolves a binary according to spec:
//  1. EnvVar (if set; missing file is an immediate error)
//  2. Configured path (if non-empty; missing file is an immediate error)
//  3. LookPath(Name)
//  4. StandardExecutableCandidates
func FindExecutable(spec ExecutableSpec) (string, error) {
	exists := spec.FileExists
	if exists == nil {
		exists = func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && !info.IsDir()
		}
	}
	lookPath := spec.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	homeDir := spec.UserHomeDir
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}

	candidates := func() []string {
		return StandardExecutableCandidates(spec.Name, homeDir, spec.ExtraCandidates)
	}

	if spec.EnvVar != "" {
		if p := strings.TrimSpace(os.Getenv(spec.EnvVar)); p != "" {
			if exists(p) {
				return filepath.Clean(p), nil
			}
			cands := strings.Join(candidates(), "、")
			if spec.MissingEnvError != nil {
				return "", spec.MissingEnvError(p, cands)
			}
			return "", fmt.Errorf("%s=%s 不存在（已搜索：%s）", spec.EnvVar, p, cands)
		}
	}

	if p := strings.TrimSpace(spec.Configured); p != "" {
		if exists(p) {
			return filepath.Clean(p), nil
		}
		cands := strings.Join(candidates(), "、")
		if spec.MissingConfiguredError != nil {
			return "", spec.MissingConfiguredError(p, cands)
		}
		return "", fmt.Errorf("设置的 %s 路径 %s 不存在（已搜索：%s）", spec.Name, p, cands)
	}

	if p, err := lookPath(spec.Name); err == nil && p != "" {
		return p, nil
	}

	cands := candidates()
	for _, p := range cands {
		if exists(p) {
			return filepath.Clean(p), nil
		}
	}

	joined := strings.Join(cands, "、")
	if spec.NotFoundError != nil {
		return "", spec.NotFoundError(joined)
	}
	return "", fmt.Errorf("未找到 %s；已搜索：PATH、%s", spec.Name, joined)
}
