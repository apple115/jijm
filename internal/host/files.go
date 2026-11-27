package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The Files domain's own bounds, shared with the wire so a local read and a
// remote read cut their answers the same way.
const (
	// MaxFilesListEntries caps one listing. A larger directory still answers
	// with its first entries instead of an error.
	MaxFilesListEntries = 2000

	// MaxFilesReadBytes caps one file read's text. A longer file is cut and
	// marked Truncated.
	MaxFilesReadBytes = 1 << 20

	// FilesBinarySampleBytes is how much of a file decides whether it is
	// binary: a NUL byte or invalid UTF-8 in this prefix means no text.
	FilesBinarySampleBytes = 8 << 10

	// FilesEditLimit is the most a Files document may hold when it is saved.
	// It matches the file helper's own limit.
	FilesEditLimit = 128 * 1024

	// FilesImageBytes bounds one image preview's bytes. A larger picture
	// keeps the binary placeholder.
	FilesImageBytes = 5 << 20
)

// FilesTimeout is one Files command's budget: a directory listing, a read or
// the file helper.
const FilesTimeout = 20 * time.Second

// Files is the Files domain. Paths are project-relative and slash-separated,
// exactly as the wire names them; empty means the project root. Both
// implementations resolve and protect them against ProjectRef, so a panel
// never joins a local absolute path for a remote target.
//
// DirList names no project: it browses the host's own filesystem for the
// project picker, whose choice is where a project will live.
//
// Save writes one existing file's text through the same safety rules the read
// uses: the revision must match the bytes the editor opened, and the write
// replaces the file through a temporary file. CanWrite gates it: a host below
// the write version answers false, so its Files tab can never save into a
// file on this machine.
type Files interface {
	List(ctx context.Context, project ProjectRef, dir string) (FilesListResult, error)
	Read(ctx context.Context, project ProjectRef, path string) (FilesReadResult, error)
	Save(ctx context.Context, project ProjectRef, path, text, revision string) (FilesSaveResult, error)
	DirList(ctx context.Context, path string) (DirListResult, error)
	CanWrite() bool
}

// FilesSaveResult is one save's answer. Revision identifies the bytes now on
// disk, so the editor can save again without another read.
type FilesSaveResult struct {
	Revision string `json:"revision"`
}

// FilesListResult is one directory's listing. Path echoes the requested
// project-relative directory, empty for the project root. Entries is one
// level, dirs first and then by name on the wire; a panel sorts what it
// shows.
type FilesListResult struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// FileEntry is one row of a listing. Path is project-relative and
// slash-separated, so it can be passed unchanged to a later List dir or a
// Read path. Size is a file's size in bytes; it is zero for a directory.
type FileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// DirEntry is one row of a DirList result: a name inside the requested
// directory, whether it is a directory (a symlink to one counts), and a
// file's size. The name is a base name; the caller joins it.
type DirEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size,omitempty"`
}

// DirListResult is one directory listing of the host's own filesystem. Path
// echoes the resolved absolute directory: an empty request lists the host
// user's home and answers with it.
type DirListResult struct {
	Path    string     `json:"path"`
	Entries []DirEntry `json:"entries"`
}

// FilesReadResult is one file's content. Size is the file's size on disk.
// Binary means the sample held a NUL byte or was not valid UTF-8, in which
// case Text is empty. Truncated says the text was cut at MaxFilesReadBytes.
//
// Revision identifies the exact bytes read, so a save can refuse a file that
// changed underneath the editor. An empty revision means the file is not
// editable right now (a large, binary, linked or not-owned file).
//
// Image says the host read picture bytes; Data holds them. A remote host does
// not send bytes, so a remote image keeps the binary placeholder. ImageErr
// explains a picture whose bytes could not be recovered, so the panel can say
// why the thumbnail is missing.
type FilesReadResult struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	Binary         bool   `json:"binary"`
	Truncated      bool   `json:"truncated"`
	Text           string `json:"text"`
	Revision       string `json:"revision,omitempty"`
	ImageMediaType string `json:"image_media_type,omitempty"`
	ImageData      []byte `json:"image_data,omitempty"`
	Image          bool   `json:"-"`
	Data           []byte `json:"-"`
	ImageErr       string `json:"-"`
}

// FilesCommand is one command's answer from a FilesRunner. Code is nil when a
// signal ended the process.
type FilesCommand struct {
	Stdout    string
	Stderr    string
	Code      *int
	TimedOut  bool
	Truncated bool
}

// FilesRunner runs one command on the machine a target names. It is the
// machine.exec shape: stdin and a deadline, because the file helper reads its
// operation from stdin.
type FilesRunner interface {
	Exec(ctx context.Context, on, cwd string, argv []string, input []byte, timeout time.Duration) (FilesCommand, error)
}

// ValidDirListPath reports whether raw is an acceptable DirList argument:
// empty (the host user's home) or an absolute path with no NUL bytes.
func ValidDirListPath(raw string) bool {
	if strings.IndexByte(raw, 0) >= 0 {
		return false
	}
	return raw == "" || filepath.IsAbs(raw)
}

// FilesRelPath validates one project-relative path from the wire or a panel.
// It refuses absolute paths, NUL bytes and any ".." component. The result is
// slash-separated and clean; empty means the project root.
func FilesRelPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	raw = filepath.ToSlash(raw)
	if strings.IndexByte(raw, 0) >= 0 || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", ErrFileInvalid
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", ErrFileInvalid
		}
	}
	clean := path.Clean(raw)
	if clean == "." {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", ErrFileInvalid
	}
	return clean, nil
}

// filesRealPath resolves root and rel through symlinks and reports the real
// path. A final target outside the project root is refused, so a symlink
// planted in a checkout cannot serve files from elsewhere on the host.
func filesRealPath(root, rel string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	full := realRoot
	if rel != "" {
		full = filepath.Join(realRoot, filepath.FromSlash(rel))
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if !filesPathWithin(realRoot, real) {
		return "", ErrFileInvalid
	}
	return real, nil
}

// filesPathWithin reports whether target, an absolute resolved path, is root
// or below it.
func filesPathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// filesRuneCut drops a partial rune at the end of a truncated read so the
// text stays valid UTF-8. At most utf8.UTFMax-1 bytes are lost.
func filesRuneCut(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	cut := len(data)
	for cut > 0 && !utf8.RuneStart(data[cut-1]) {
		cut--
	}
	return data[:cut]
}

// localFiles implements Files against this machine or one machine.exec
// target, from the same commands the desktop Files tab has always run.
type localFiles struct {
	host *LocalHost
}

// CanWrite reports that this machine's files are writable.
func (localFiles) CanWrite() bool { return true }

// List lists one project-relative directory. With a FilesRunner the read is
// the panel's own `test -d` plus `ls -1Ap[-L]`, so hidden entries and
// symlinks to directories behave as the desktop always has; without one, the
// host reads its own disk, which is what the wire asks a headless host for.
func (f localFiles) List(ctx context.Context, project ProjectRef, dir string) (FilesListResult, error) {
	rel, err := FilesRelPath(dir)
	if err != nil {
		return FilesListResult{}, err
	}
	target, err := f.host.filesTarget(ctx, project)
	if err != nil {
		return FilesListResult{}, err
	}
	runner := f.host.files
	if runner == nil {
		return listFilesOS(target.Cwd, rel)
	}
	abs := filepath.Join(target.Cwd, filepath.FromSlash(rel))
	entries, err := ListPathDir(ctx, runner, target.On, abs)
	if err != nil {
		return FilesListResult{}, err
	}
	result := FilesListResult{Path: rel, Entries: make([]FileEntry, 0, len(entries))}
	for _, entry := range entries {
		result.Entries = append(result.Entries, FileEntry{
			Name: entry.Name,
			Path: path.Join(rel, entry.Name),
			Dir:  entry.Dir,
		})
	}
	return result, nil
}

// listFilesOS lists one directory of this process's own filesystem, with the
// wire's caps and order.
func listFilesOS(root, rel string) (FilesListResult, error) {
	real, err := filesRealPath(root, rel)
	if err != nil {
		return FilesListResult{}, err
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return FilesListResult{}, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return entries[i].Name() < entries[j].Name()
	})
	result := FilesListResult{Path: rel, Entries: make([]FileEntry, 0, min(len(entries), MaxFilesListEntries))}
	for _, entry := range entries {
		if len(result.Entries) >= MaxFilesListEntries {
			break
		}
		item := FileEntry{Name: entry.Name(), Path: path.Join(rel, entry.Name()), Dir: entry.IsDir()}
		if !item.Dir {
			if info, infoErr := entry.Info(); infoErr == nil {
				item.Size = info.Size()
			}
		}
		result.Entries = append(result.Entries, item)
	}
	return result, nil
}

// Read reads one project-relative file for a preview. A picture comes back as
// bytes when the host can send them; everything else is text or a binary
// placeholder.
func (f localFiles) Read(ctx context.Context, project ProjectRef, file string) (FilesReadResult, error) {
	rel, err := FilesRelPath(file)
	if err != nil || rel == "" {
		return FilesReadResult{}, ErrFileInvalid
	}
	target, err := f.host.filesTarget(ctx, project)
	if err != nil {
		return FilesReadResult{}, err
	}
	abs := filepath.Join(target.Cwd, filepath.FromSlash(rel))
	if isFilesImage(rel) {
		return readFilesImage(ctx, f.host.files, target.On, abs)
	}
	if f.host.files != nil {
		return readFilesHelper(ctx, f.host.files, target.On, target.Cwd, abs, rel)
	}
	return readFilesOS(target.Cwd, rel)
}

// readFilesImage reads one picture's bytes. On this machine it reads the file
// directly; on another machine it runs base64, because a text read would
// corrupt the bytes before this side saw them.
func readFilesImage(ctx context.Context, runner FilesRunner, on, abs string) (FilesReadResult, error) {
	if strings.TrimSpace(on) == "" {
		info, err := os.Stat(abs)
		if err != nil {
			return FilesReadResult{}, err
		}
		if info.IsDir() {
			return FilesReadResult{}, ErrFileNotRegular
		}
		if info.Size() > FilesImageBytes {
			return FilesReadResult{Size: info.Size(), Binary: true, Image: true}, nil
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return FilesReadResult{}, err
		}
		return FilesReadResult{Size: int64(len(data)), Image: true, Data: data}, nil
	}
	if runner == nil {
		return FilesReadResult{}, ErrNotReady
	}
	imageErr := func(format string, args ...any) (FilesReadResult, error) {
		return FilesReadResult{Image: true, Binary: true, ImageErr: fmt.Sprintf(format, args...)}, nil
	}
	result, err := runner.Exec(ctx, on, "", []string{"base64", abs}, nil, FilesTimeout)
	if err != nil {
		return imageErr("远程图片读取失败：%s", err.Error())
	}
	switch {
	case result.TimedOut:
		return imageErr("远程图片读取超时")
	case result.Truncated:
		return imageErr("远程图片读取失败：%s", filesImageLargeText())
	case result.Code == nil:
		return imageErr("远程图片读取失败：base64 未返回退出码")
	case *result.Code != 0:
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return imageErr("远程图片读取失败：base64 退出 %d：%s", *result.Code, msg)
		}
		return imageErr("远程图片读取失败：base64 退出 %d", *result.Code)
	}
	encoded := strings.Join(strings.Fields(result.Stdout), "")
	if base64.StdEncoding.DecodedLen(len(encoded)) > FilesImageBytes {
		return imageErr("远程图片读取失败：%s", filesImageLargeText())
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return imageErr("远程图片读取失败：base64 输出无法解码")
	}
	if len(data) == 0 {
		return imageErr("远程图片读取失败：base64 输出为空")
	}
	return FilesReadResult{Size: int64(len(data)), Image: true, Data: data}, nil
}

func filesImageLargeText() string {
	return fmt.Sprintf("单张图片不能超过 %d MB", FilesImageBytes>>20)
}

// isFilesImage reports whether a name is one of the picture types the Files
// preview decodes.
func isFilesImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// readFilesHelper reads one text file through the file helper on the target
// machine. The helper supplies the size, binary sample, truncation and the
// revision a save needs.
func readFilesHelper(ctx context.Context, runner FilesRunner, on, root, abs, rel string) (FilesReadResult, error) {
	reply, err := RunFilesOperation(ctx, runner, on, root, FilesTimeout, FilesOperation{Op: "read", Path: abs})
	if err != nil {
		if reply.Kind == "dir" {
			return FilesReadResult{}, ErrFileNotRegular
		}
		return FilesReadResult{}, err
	}
	return FilesReadResult{
		Path:      rel,
		Size:      int64(reply.Size),
		Binary:    reply.Binary,
		Truncated: reply.Truncated,
		Text:      reply.Text,
		Revision:  reply.Revision,
	}, nil
}

// Save writes one existing file's text on this machine or on a machine.exec
// target. A helper-backed target runs the file helper's save, exactly as the
// desktop Files tab always has; a host without a runner writes its own disk
// with the same checks the helper makes.
func (f localFiles) Save(ctx context.Context, project ProjectRef, path, text, revision string) (FilesSaveResult, error) {
	rel, err := FilesRelPath(path)
	if err != nil || rel == "" {
		return FilesSaveResult{}, ErrFileInvalid
	}
	data := []byte(text)
	if len(data) > FilesEditLimit || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return FilesSaveResult{}, errFilesSaveContent
	}
	target, err := f.host.filesTarget(ctx, project)
	if err != nil {
		return FilesSaveResult{}, err
	}
	abs := filepath.Join(target.Cwd, filepath.FromSlash(rel))
	if f.host.files != nil {
		reply, err := RunFilesOperation(ctx, f.host.files, target.On, target.Cwd, FilesTimeout,
			FilesOperation{Op: "save", Path: abs, Text: text, Revision: revision})
		if err != nil {
			return FilesSaveResult{}, err
		}
		return FilesSaveResult{Revision: reply.Revision}, nil
	}
	return saveFilesOS(target.Cwd, rel, data, revision)
}

// The save failures a person reads, in the file helper's own words so a
// target with a runner and one without answer the same way.
var (
	errFilesSaveContent  = errors.New("编辑内容超过 128 KiB 或包含 NUL")
	errFilesSaveConflict = errors.New("外部修改冲突：原文件已变化，请保留草稿或丢弃后重新打开")
	errFilesSaveSymlink  = errors.New("符号链接仅支持目录浏览，不支持文本编辑")
	errFilesSaveRegular  = errors.New("仅支持普通文件")
	errFilesSaveHardlink = errors.New("硬链接文件为只读")
	errFilesSaveOwned    = errors.New("仅支持当前用户拥有且可写的文件")
	errFilesSaveRaced    = errors.New("保存后文件再次变化，请重新打开核对")
)

// saveFilesOS writes one file of this process's own filesystem. The file must
// still be the one the editor read (same revision), the new bytes go to a
// temporary file in the same directory, and the replacement is a rename, so a
// reader never sees a half-written file.
func saveFilesOS(root, rel string, data []byte, revision string) (FilesSaveResult, error) {
	joined := filepath.Join(root, filepath.FromSlash(rel))
	link, err := os.Lstat(joined)
	if err != nil {
		return FilesSaveResult{}, err
	}
	if link.Mode()&os.ModeSymlink != 0 {
		return FilesSaveResult{}, errFilesSaveSymlink
	}
	real, err := filesRealPath(root, rel)
	if err != nil {
		return FilesSaveResult{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	if !info.Mode().IsRegular() {
		return FilesSaveResult{}, errFilesSaveRegular
	}
	st, ok := filesStatOf(info)
	if !ok {
		return FilesSaveResult{}, errFilesSaveOwned
	}
	if st.nlink != 1 {
		return FilesSaveResult{}, errFilesSaveHardlink
	}
	if st.uid != uint32(os.Geteuid()) || !filesWritable(real) {
		return FilesSaveResult{}, errFilesSaveOwned
	}
	old, err := os.ReadFile(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	if len(old) > FilesEditLimit || revision == "" || info.Size() > FilesEditLimit ||
		filesRevision(st, old) != revision {
		return FilesSaveResult{}, errFilesSaveConflict
	}
	tmp, err := os.CreateTemp(filepath.Dir(real), ".jijm-save-")
	if err != nil {
		return FilesSaveResult{}, err
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return FilesSaveResult{}, err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return FilesSaveResult{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return FilesSaveResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return FilesSaveResult{}, err
	}
	// The file must still be the one the editor opened when the replacement
	// lands, exactly as the helper re-checks.
	nowInfo, err := os.Stat(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	now, err := os.ReadFile(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	nowSt, ok := filesStatOf(nowInfo)
	if !ok || filesRevision(nowSt, now) != revision {
		return FilesSaveResult{}, errFilesSaveConflict
	}
	if err := os.Rename(tmpPath, real); err != nil {
		return FilesSaveResult{}, err
	}
	renamed = true
	after, err := os.ReadFile(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	if !bytes.Equal(after, data) {
		return FilesSaveResult{}, errFilesSaveRaced
	}
	afterInfo, err := os.Stat(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	afterSt, ok := filesStatOf(afterInfo)
	if !ok {
		return FilesSaveResult{}, errFilesSaveOwned
	}
	return FilesSaveResult{Revision: filesRevision(afterSt, after)}, nil
}

// filesRevision identifies one exact file state. The format is the host's
// own, shared by every read and save on this process, exactly as the helper's
// format is shared on a target with a runner; it is never compared across
// hosts.
func filesRevision(st filesStat, data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d:%x",
		st.dev, st.ino, st.mtimeNS, st.ctimeNS, st.size, st.mode, st.nlink, sum)
}

// filesWritable reports whether this user may write the file. Opening it for
// writing without truncation is the check the kernel already makes for the
// eventual save.
func filesWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// filesStat is the identity a revision records: the fields the file helper's
// revision uses, so a save can tell "the file the editor opened" from "the
// file now".
type filesStat struct {
	dev, ino, mtimeNS, ctimeNS, size int64
	uid                              uint32
	nlink                            uint64
	mode                             uint32
}

// readFilesOS reads one file of this process's own filesystem with the wire's
// limits.
func readFilesOS(root, rel string) (FilesReadResult, error) {
	real, err := filesRealPath(root, rel)
	if err != nil {
		return FilesReadResult{}, err
	}
	// Stat before opening: os.Open on a FIFO blocks until a writer appears.
	info, err := os.Stat(real)
	if err != nil {
		return FilesReadResult{}, err
	}
	if !info.Mode().IsRegular() {
		return FilesReadResult{}, ErrFileNotRegular
	}
	f, err := os.Open(real)
	if err != nil {
		return FilesReadResult{}, err
	}
	defer f.Close()
	// Re-stat through the open handle so the size matches the bytes read.
	if handleInfo, statErr := f.Stat(); statErr == nil {
		if !handleInfo.Mode().IsRegular() {
			return FilesReadResult{}, ErrFileInvalid
		}
		info = handleInfo
	}
	limit := int64(MaxFilesReadBytes)
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return FilesReadResult{}, err
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	result := FilesReadResult{Path: rel, Size: info.Size(), Truncated: truncated}
	sample := data
	if len(sample) > FilesBinarySampleBytes {
		sample = sample[:FilesBinarySampleBytes]
	}
	if bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample) {
		result.Binary = true
		return result, nil
	}
	if truncated {
		data = filesRuneCut(data)
	}
	result.Text = string(data)
	// A save needs the revision of the exact bytes the editor will show. A
	// large, linked or foreign file is readable but never a save target, and
	// carries none.
	if !truncated && info.Size() <= FilesEditLimit {
		if st, ok := filesStatOf(info); ok && st.nlink == 1 &&
			st.uid == uint32(os.Geteuid()) && filesWritable(real) {
			result.Revision = filesRevision(st, data)
		}
	}
	return result, nil
}

// DirList lists one directory of the host's own filesystem for a paired
// client choosing where a project will live, or on a machine.exec runner
// when WithFiles is configured. path is absolute; empty means this user's
// home, and the answer carries the resolved directory. A symlink to a
// directory is a directory, so the picker can enter it.
func (f localFiles) DirList(ctx context.Context, dir string) (DirListResult, error) {
	if !ValidDirListPath(dir) {
		return DirListResult{}, ErrFileInvalid
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DirListResult{}, err
		}
		dir = home
	}
	dir = filepath.Clean(dir)
	if f.host != nil && f.host.files != nil {
		entries, err := ListPathDir(ctx, f.host.files, f.host.id, dir)
		if err != nil {
			return DirListResult{}, err
		}
		out := make([]DirEntry, 0, len(entries))
		for _, entry := range entries {
			out = append(out, DirEntry{Name: entry.Name, Dir: entry.Dir})
		}
		return DirListResult{Path: dir, Entries: out}, nil
	}
	raw, err := os.ReadDir(dir)
	if err != nil {
		return DirListResult{}, err
	}
	entries := make([]DirEntry, 0, min(len(raw), MaxFilesListEntries))
	for _, entry := range raw {
		item := DirEntry{Name: entry.Name(), Dir: entry.IsDir()}
		if !item.Dir {
			// os.Stat follows a symlink, so a link to a directory is
			// browsable and a link to a file reports the target's size. A
			// broken link stays a plain entry.
			if info, statErr := os.Stat(filepath.Join(dir, entry.Name())); statErr == nil {
				item.Dir = info.IsDir()
				if !item.Dir {
					item.Size = info.Size()
				}
			}
		}
		entries = append(entries, item)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	if len(entries) > MaxFilesListEntries {
		entries = entries[:MaxFilesListEntries]
	}
	return DirListResult{Path: dir, Entries: entries}, nil
}

// PathEntry is one child of a directory the Files panel lists. Name is the
// base name without the trailing slash ls adds for a directory.
type PathEntry struct {
	Name string
	Dir  bool
}

// ListPathDir lists one absolute directory on the target machine through the
// runner, never through this process's filesystem. The project picker uses
// the same read as the Files tab.
//
// ls -p marks a real directory with a trailing slash but leaves a symlink to
// one unmarked, so a second listing follows links to tell the two apart.
// Following links also hides a symlink that points nowhere (BSD ls), so the
// plain listing is the one returned and the followed listing only upgrades
// entries it still shows; if following fails, the plain answer stands.
func ListPathDir(ctx context.Context, runner FilesRunner, on, path string) ([]PathEntry, error) {
	if runner == nil {
		return nil, ErrNotReady
	}
	if err := checkPathDir(ctx, runner, on, path); err != nil {
		return nil, err
	}
	result, err := runner.Exec(ctx, on, "", []string{"ls", "-1Ap", "--", path}, nil, FilesTimeout)
	entries, err := parseDirEntries(result, err)
	if err != nil {
		return nil, filesListingError(err)
	}
	unmarked := false
	for _, entry := range entries {
		if !entry.Dir {
			unmarked = true
			break
		}
	}
	if !unmarked {
		return entries, nil
	}
	result, err = runner.Exec(ctx, on, "", []string{"ls", "-1ApL", "--", path}, nil, FilesTimeout)
	followed, ferr := parseDirEntries(result, err)
	if ferr != nil {
		return entries, nil
	}
	dirs := make(map[string]struct{}, len(followed))
	for _, entry := range followed {
		if entry.Dir {
			dirs[entry.Name] = struct{}{}
		}
	}
	for i := range entries {
		if _, ok := dirs[entries[i].Name]; ok {
			entries[i].Dir = true
		}
	}
	return entries, nil
}

// checkPathDir proves path is a directory before its contents are listed.
// `ls` also succeeds and prints a regular file's name, so the listing alone
// says nothing about the operand's type. `test -d` is silent on success;
// unexpected output means the check did not run as a plain directory probe,
// so the answer is not trusted.
func checkPathDir(ctx context.Context, runner FilesRunner, on, path string) error {
	result, err := runner.Exec(ctx, on, "", []string{"test", "-d", path}, nil, FilesTimeout)
	if err != nil {
		return err
	}
	switch {
	case result.TimedOut:
		return errors.New("检查目录超时")
	case result.Code == nil:
		return errors.New("test 未返回退出码")
	case strings.TrimSpace(result.Stdout) != "" || strings.TrimSpace(result.Stderr) != "":
		return errors.New("无法确认路径是目录")
	case *result.Code == 0:
		return nil
	}
	result, err = runner.Exec(ctx, on, "", []string{"ls", "-1Ap", "--", dirListingOperand(path)}, nil, FilesTimeout)
	if err != nil {
		return err
	}
	if _, lerr := parseDirEntries(result, err); lerr != nil {
		return filesListingError(lerr)
	}
	return errors.New("路径不是目录")
}

// dirListingOperand adds the trailing separator that makes ls require a
// directory. The root already has one.
func dirListingOperand(path string) string {
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

// parseDirEntries reads ls -1Ap's or -1ApL's answer. Names ending in "/" are
// directories; the slash is dropped for display.
func parseDirEntries(result FilesCommand, err error) ([]PathEntry, error) {
	if err != nil {
		return nil, err
	}
	if result.TimedOut {
		return nil, errors.New("列出目录超时")
	}
	if result.Code == nil {
		return nil, errors.New("ls 未返回退出码")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return nil, fmt.Errorf("ls 退出 %d: %s", *result.Code, msg)
		}
		return nil, fmt.Errorf("ls 退出 %d", *result.Code)
	}
	entries := make([]PathEntry, 0, strings.Count(result.Stdout, "\n")+1)
	for _, line := range strings.Split(result.Stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		dir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if name == "" {
			continue
		}
		entries = append(entries, PathEntry{Name: name, Dir: dir})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// filesListingError names the common reasons ls cannot list a directory, so a
// path that does not exist or cannot be read says so plainly.
func filesListingError(err error) error {
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "no such file or directory"):
		return fmt.Errorf("路径不存在：%s", msg)
	case strings.Contains(lower, "permission denied"):
		return fmt.Errorf("没有访问权限：%s", msg)
	case strings.Contains(lower, "not a directory"):
		return fmt.Errorf("路径不是目录：%s", msg)
	}
	return err
}

// FilesOperation is one request to the file helper. Op is read, stat, save,
// search or find.
type FilesOperation struct {
	Op       string `json:"op"`
	Root     string `json:"root"`
	Path     string `json:"path,omitempty"`
	Text     string `json:"text"`
	Revision string `json:"revision,omitempty"`
	Query    string `json:"query,omitempty"`
}

// FilesHit is one search or fallback hit. Path is absolute on the target
// machine and Name is relative to the project root.
type FilesHit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// FilesReply is the file helper's answer. Kind is "dir" when a read or stat
// found a directory, so the panel can browse it instead of showing an error.
type FilesReply struct {
	Text      string     `json:"text"`
	Size      int        `json:"size"`
	Binary    bool       `json:"binary"`
	Truncated bool       `json:"truncated"`
	Revision  string     `json:"revision"`
	Hits      []FilesHit `json:"hits"`
	Limited   bool       `json:"limited"`
	Skipped   int        `json:"skipped"`
	Error     string     `json:"error"`
	Kind      string     `json:"kind"`
}

// RunFilesOperation runs one file helper operation on the target machine. It
// is the same helper the Files read uses; the app's save and search go
// through it so the safety rules live in one place.
func RunFilesOperation(ctx context.Context, runner FilesRunner, on, root string, timeout time.Duration, op FilesOperation) (FilesReply, error) {
	if runner == nil {
		return FilesReply{}, errors.New("hc 未连接")
	}
	if timeout <= 0 {
		timeout = FilesTimeout
	}
	op.Root = root
	input, err := json.Marshal(op)
	if err != nil {
		return FilesReply{}, err
	}
	result, err := runner.Exec(ctx, on, "", []string{"python3", "-I", "-c", FilesHelper}, input, timeout)
	if err != nil {
		return FilesReply{}, err
	}
	if result.TimedOut || result.Truncated || result.Code == nil || *result.Code != 0 {
		return FilesReply{}, fmt.Errorf("文件操作失败（目标机器需 Python 3；超时=%t，输出截断=%t）：%s", result.TimedOut, result.Truncated, strings.TrimSpace(result.Stderr))
	}
	var reply FilesReply
	if err := json.Unmarshal([]byte(result.Stdout), &reply); err != nil {
		return reply, fmt.Errorf("文件操作返回无效数据：%w", err)
	}
	if reply.Error != "" {
		return reply, fmt.Errorf("%s", reply.Error)
	}
	return reply, nil
}

// FilesHelper is the bounded file operation the Files tab runs on the target
// machine. It never resolves a path on the GUI's filesystem.
const FilesHelper = `import os, sys, json, stat, hashlib, tempfile, fcntl, shutil
LIMIT = 131072
EXCLUDED = ('.git', 'node_modules', 'vendor', '.venv', 'dist', 'build')
r = json.load(sys.stdin)
root = os.path.realpath(r['root'])
def inside(p):
    return os.path.commonpath([root, os.path.realpath(p)]) == root
def walkerror(e):
    raise e
def revision(st, data):
    return ':'.join(str(v) for v in (st.st_dev, st.st_ino, st.st_mtime_ns, st.st_ctime_ns, st.st_size, st.st_mode)) + ':' + hashlib.sha256(data).hexdigest()
def read(p):
    if not inside(p): raise ValueError('文件位于项目目录之外')
    if os.path.isdir(p): raise IsADirectoryError('是一个目录')
    if os.path.islink(p): raise ValueError('符号链接仅支持目录浏览，不支持文本编辑')
    fd = os.open(p, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, 'rb') as f:
        st = os.fstat(f.fileno())
        if not stat.S_ISREG(st.st_mode): raise ValueError('仅支持普通文件')
        data = f.read(LIMIT + 1)
        if revision(st, data) != revision(os.fstat(f.fileno()), data): raise ValueError('文件正在变化，请刷新')
    return st, data
try:
    op = r['op']
    if op == 'read':
        st, data = read(r['path'])
        large = st.st_size > LIMIT or len(data) > LIMIT
        binary = b'\x00' in data
        text = ''
        try: text = data[:LIMIT].decode('utf-8' if not large else 'utf-8-sig')
        except UnicodeDecodeError:
            if large:
                try: text = data[:LIMIT].decode('utf-8')
                except UnicodeDecodeError as e:
                    if e.start >= LIMIT - 3: text = data[:e.start].decode('utf-8')
                    else: binary = True
            else: binary = True
        print(json.dumps(dict(text='' if binary else text, size=st.st_size, binary=binary, truncated=large, revision='' if large or binary or st.st_nlink > 1 or st.st_uid != os.geteuid() or not os.access(r['path'], os.W_OK) else revision(st, data))))
    elif op == 'stat':
        p = r['path']
        if not inside(p): raise ValueError('文件位于项目目录之外')
        st = os.stat(p)
        print(json.dumps(dict(kind='dir' if stat.S_ISDIR(st.st_mode) else 'file')))
    elif op == 'save':
        p = r['path']
        data = r['text'].encode('utf-8')
        if len(data) > LIMIT or b'\x00' in data: raise ValueError('编辑内容超过 128 KiB 或包含 NUL')
        st, old = read(p)
        if st.st_nlink != 1: raise ValueError('硬链接文件为只读')
        if st.st_uid != os.geteuid() or not os.access(p, os.W_OK): raise ValueError('仅支持当前用户拥有且可写的文件')
        if revision(st, old) != r['revision']: raise ValueError('外部修改冲突：原文件已变化，请保留草稿或丢弃后重新打开')
        tmp = None
        fd = os.open(p, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, 'rb') as original:
            fcntl.flock(original, fcntl.LOCK_EX | fcntl.LOCK_NB)
            try:
                outfd, tmp = tempfile.mkstemp(prefix='.jijm-save-', dir=os.path.dirname(p))
                with os.fdopen(outfd, 'wb') as out:
                    os.fchmod(out.fileno(), stat.S_IMODE(st.st_mode))
                    out.write(data)
                    out.flush()
                    os.fsync(out.fileno())
                shutil.copystat(p, tmp, follow_symlinks=False)
                now, current = read(p)
                if revision(now, current) != r['revision']: raise ValueError('外部修改冲突：保存前文件已变化')
                os.replace(tmp, p)
                tmp = None
                saved, current = read(p)
                if current != data: raise ValueError('保存后文件再次变化，请重新打开核对')
                print(json.dumps(dict(revision=revision(saved, current))))
            finally:
                if tmp is not None: os.unlink(tmp)
    elif op == 'search':
        query = r['query'].casefold()
        if not query: raise ValueError('请输入搜索内容')
        hits, count, total, skipped = [], 0, 0, 0
        limited = False
        if not os.path.isdir(root): raise ValueError('项目目录不存在')
        for base, dirs, names in os.walk(r['root'], followlinks=False, onerror=walkerror):
            count += 1
            if count > 5000:
                limited = True
                break
            dirs[:] = sorted(d for d in dirs if d not in EXCLUDED and not os.path.islink(os.path.join(base, d)))
            for name in sorted(names):
                p = os.path.join(base, name)
                if os.path.islink(p): continue
                count += 1
                if count > 5000 or total >= 16 * 1024 * 1024:
                    limited = True
                    break
                rel = os.path.relpath(p, r['root'])
                if query in rel.casefold():
                    hits.append(dict(path=p, name=rel, line=0, snippet=''))
                try:
                    st = os.stat(p, follow_symlinks=False)
                    if not stat.S_ISREG(st.st_mode):
                        pass
                    elif st.st_size > LIMIT:
                        skipped += 1
                    else:
                        st, data = read(p)
                        total += len(data)
                        if len(data) > LIMIT or b'\x00' in data:
                            skipped += 1
                        else:
                            text = data.decode('utf-8')
                            for line, value in enumerate(text.splitlines(), 1):
                                if query in value.casefold():
                                    hits.append(dict(path=p, name=rel, line=line, snippet=value.strip()[:180]))
                                    if len(hits) >= 200: break
                except (OSError, ValueError, UnicodeError):
                    skipped += 1
                if len(hits) >= 200:
                    limited = True
                    break
            if limited: break
        print(json.dumps(dict(hits=hits, limited=limited, skipped=skipped)))
    elif op == 'find':
        # A chat link may be written against a repository root deeper than
        # the project root. Match the relative path suffix first, then the
        # basename; never read contents, leave the root, or follow symlinks.
        ref = r['query'].strip().replace('\\', '/').strip('/')
        if not ref: raise ValueError('请输入搜索内容')
        if '..' in ref.split('/'): raise ValueError('路径无效')
        if not os.path.isdir(root): raise ValueError('项目目录不存在')
        hits, fallback, count, limited = [], [], 0, False
        for base, dirs, names in os.walk(r['root'], followlinks=False, onerror=walkerror):
            count += 1
            if count > 5000:
                limited = True
                break
            dirs[:] = sorted(d for d in dirs if d not in EXCLUDED and not os.path.islink(os.path.join(base, d)))
            for name in sorted(names):
                p = os.path.join(base, name)
                if os.path.islink(p): continue
                count += 1
                if count > 5000:
                    limited = True
                    break
                try: st = os.stat(p, follow_symlinks=False)
                except OSError: continue
                if not stat.S_ISREG(st.st_mode): continue
                rel = os.path.relpath(p, r['root']).replace(os.sep, '/')
                if rel == ref or rel.endswith('/' + ref):
                    hits.append(dict(path=p, name=rel, line=0, snippet=''))
                    if len(hits) >= 200:
                        limited = True
                        break
                elif not hits and os.path.basename(rel) == os.path.basename(ref):
                    fallback.append(dict(path=p, name=rel, line=0, snippet=''))
                    if len(fallback) >= 200:
                        limited = True
                        break
            if limited: break
        print(json.dumps(dict(hits=hits or fallback, limited=limited, skipped=0)))
    else: raise ValueError('未知文件操作')
except IsADirectoryError:
    print(json.dumps(dict(error='是一个目录', kind='dir')))
except NotADirectoryError:
    print(json.dumps(dict(error='路径不是目录')))
except FileNotFoundError:
    print(json.dumps(dict(error='路径不存在')))
except PermissionError:
    print(json.dumps(dict(error='没有访问权限')))
except Exception as e:
    print(json.dumps(dict(error=str(e))))
`
