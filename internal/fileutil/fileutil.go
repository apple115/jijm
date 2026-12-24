package fileutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type TailRepairStrategy int

const (
	TailIsolate TailRepairStrategy = iota

	TailTruncate
)

type AtomicWriteOptions struct {
	Perm    fs.FileMode
	DirPerm fs.FileMode
	Fixed   bool
	NoSync  bool
}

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
	var f *os.File
	var err error
	if opts.Fixed {
		f, err = os.OpenFile(path+".tmp", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	} else {
		f, err = os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	}
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if !opts.Fixed {
		if err := f.Chmod(perm); err != nil {
			cleanup()
			return err
		}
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

func WriteJSONAtomic(path string, perm fs.FileMode, v any) error {
	return WriteJSONAtomicWithOptions(path, v, AtomicWriteOptions{
		Perm:    perm,
		DirPerm: 0o700,
	})
}

func WriteJSONAtomicWithOptions(path string, v any, opts AtomicWriteOptions) error {
	data, err := EncodeJSON(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, opts)
}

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
