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
	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxFilesListEntries = model.MaxFilesListEntries

	MaxFilesReadBytes = model.MaxFilesReadBytes

	FilesBinarySampleBytes = model.FilesBinarySampleBytes

	FilesEditLimit = 128 * 1024

	FilesImageBytes = 5 << 20
)

const FilesTimeout = model.FilesTimeout

type Files = core.FilesPort

type FilesSaveResult = model.FilesSaveResult

type FilesListResult = model.FilesListResult

type FileEntry = model.FileEntry

type DirEntry = model.DirEntry

type DirListResult = model.DirListResult

type FilesReadResult = model.FilesReadResult

type FilesCommand struct {
	Stdout    string
	Stderr    string
	Code      *int
	TimedOut  bool
	Truncated bool
}

type FilesRunner interface {
	Exec(ctx context.Context, on, cwd string, argv []string, input []byte, timeout time.Duration) (FilesCommand, error)
}

var ValidDirListPath = model.ValidDirListPath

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
	if !fileutil.PathWithin(realRoot, real) {
		return "", ErrFileInvalid
	}
	return real, nil
}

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

type localFiles struct {
	host *LocalHost
}

func (localFiles) CanWrite() bool { return true }

func (f localFiles) List(ctx context.Context, project ProjectRef, dir string) (FilesListResult, error) {
	rel, err := FilesRelPath(dir)
	if err != nil {
		return FilesListResult{}, err
	}
	target, err := f.host.filesTarget(ctx, project)
	if err != nil {
		return FilesListResult{}, err
	}
	if strings.TrimSpace(target.On) == "" && f.host.envFiles.List != nil {
		if res, handled, err := f.host.envFiles.List(ctx, target.Env, target.Cwd, rel); handled {
			return res, err
		}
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

func (f localFiles) Read(ctx context.Context, project ProjectRef, file string) (FilesReadResult, error) {
	rel, err := FilesRelPath(file)
	if err != nil || rel == "" {
		return FilesReadResult{}, ErrFileInvalid
	}
	target, err := f.host.filesTarget(ctx, project)
	if err != nil {
		return FilesReadResult{}, err
	}
	if strings.TrimSpace(target.On) == "" && f.host.envFiles.Read != nil {
		if res, handled, err := f.host.envFiles.Read(ctx, target.Env, target.Cwd, rel); handled {
			return res, err
		}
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

func isFilesImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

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
	if strings.TrimSpace(target.On) == "" && f.host.envFiles.Save != nil {
		if res, handled, err := f.host.envFiles.Save(ctx, target.Env, target.Cwd, rel, text, revision); handled {
			return res, err
		}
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

var (
	errFilesSaveContent  = errors.New("编辑内容超过 128 KiB 或包含 NUL")
	errFilesSaveConflict = errors.New("外部修改冲突：原文件已变化，请保留草稿或丢弃后重新打开")
	errFilesSaveSymlink  = errors.New("符号链接仅支持目录浏览，不支持文本编辑")
	errFilesSaveRegular  = errors.New("仅支持普通文件")
	errFilesSaveHardlink = errors.New("硬链接文件为只读")
	errFilesSaveOwned    = errors.New("仅支持当前用户拥有且可写的文件")
	errFilesSaveRaced    = errors.New("保存后文件再次变化，请重新打开核对")
)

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
	st, ok := filesStatPath(real, info)
	if !ok {
		return FilesSaveResult{}, errFilesSaveOwned
	}
	if st.nlink != 1 {
		return FilesSaveResult{}, errFilesSaveHardlink
	}
	if !filesOwnedByCurrentUser(st) || !filesWritable(real) {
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

	nowInfo, err := os.Stat(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	now, err := os.ReadFile(real)
	if err != nil {
		return FilesSaveResult{}, err
	}
	nowSt, ok := filesStatPath(real, nowInfo)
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
	afterSt, ok := filesStatPath(real, afterInfo)
	if !ok {
		return FilesSaveResult{}, errFilesSaveOwned
	}
	return FilesSaveResult{Revision: filesRevision(afterSt, after)}, nil
}

func filesRevision(st filesStat, data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d:%x",
		st.dev, st.ino, st.mtimeNS, st.ctimeNS, st.size, st.mode, st.nlink, sum)
}

func filesWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

type filesStat struct {
	dev, ino, mtimeNS, ctimeNS, size int64
	uid                              uint32
	nlink                            uint64
	mode                             uint32
}

func readFilesOS(root, rel string) (FilesReadResult, error) {
	real, err := filesRealPath(root, rel)
	if err != nil {
		return FilesReadResult{}, err
	}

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

	if !truncated && info.Size() <= FilesEditLimit {
		if st, ok := filesStatPath(real, info); ok && st.nlink == 1 &&
			filesOwnedByCurrentUser(st) && filesWritable(real) {
			result.Revision = filesRevision(st, data)
		}
	}
	return result, nil
}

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

type PathEntry struct {
	Name string
	Dir  bool
}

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

func dirListingOperand(path string) string {
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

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

type FilesOperation struct {
	Op       string `json:"op"`
	Root     string `json:"root"`
	Path     string `json:"path,omitempty"`
	Text     string `json:"text"`
	Revision string `json:"revision,omitempty"`
	Query    string `json:"query,omitempty"`
}

type FilesHit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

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
