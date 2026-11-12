package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/hc"
)

const filesEditLimit = 128 * 1024

// All operations run on the captured target through machine.exec, including
// local targets. No remote path is ever resolved on the GUI's filesystem.
// file.write has no conditional-write primitive; the small helper checks the
// original revision before replacing an existing regular file.
const filesHelper = `import os, sys, json, stat, hashlib, tempfile, fcntl, shutil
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

type filesOperation struct {
	Op       string `json:"op"`
	Root     string `json:"root"`
	Path     string `json:"path,omitempty"`
	Text     string `json:"text"`
	Revision string `json:"revision,omitempty"`
	Query    string `json:"query,omitempty"`
}

type filesHit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

type filesReply struct {
	Text      string     `json:"text"`
	Size      int        `json:"size"`
	Binary    bool       `json:"binary"`
	Truncated bool       `json:"truncated"`
	Revision  string     `json:"revision"`
	Hits      []filesHit `json:"hits"`
	Limited   bool       `json:"limited"`
	Skipped   int        `json:"skipped"`
	Error     string     `json:"error"`
	// Kind is "dir" when a read or stat found a directory, so the panel can
	// browse it instead of showing a file error.
	Kind string `json:"kind"`
}

func runFilesOperation(ctx context.Context, client filesRPC, target filesTarget, op filesOperation) (filesReply, error) {
	if client == nil {
		return filesReply{}, fmt.Errorf("hc 未连接")
	}
	op.Root = target.root
	input, err := json.Marshal(op)
	if err != nil {
		return filesReply{}, err
	}
	result, err := client.Exec(ctx, hc.ExecSpec{On: target.on, Argv: []string{"python3", "-I", "-c", filesHelper}, Input: input, Timeout: filesTimeout})
	if err != nil {
		return filesReply{}, err
	}
	if result.TimedOut || result.Truncated || result.Code == nil || *result.Code != 0 {
		return filesReply{}, fmt.Errorf("文件操作失败（目标机器需 Python 3；超时=%t，输出截断=%t）：%s", result.TimedOut, result.Truncated, strings.TrimSpace(result.Stderr))
	}
	var reply filesReply
	if err := json.Unmarshal([]byte(result.Stdout), &reply); err != nil {
		return reply, fmt.Errorf("文件操作返回无效数据：%w", err)
	}
	if reply.Error != "" {
		return reply, fmt.Errorf("%s", reply.Error)
	}
	return reply, nil
}
