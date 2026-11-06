# Runs through the captured machine's argv runner; never imports project code.
import difflib
import hashlib
import json
import os
import selectors
import signal
import stat
import subprocess
import sys
import time

REQ = json.loads(sys.argv[1])
FILE_LIMIT = 128 * 1024
TOTAL_LIMIT = 1024 * 1024
MANIFEST_LIMIT = 512 * 1024
FILE_COUNT = 128
PATCH_LINES = 2000
DEADLINE = time.monotonic() + 40
ACTIVE = None
GIT = ['git', '--no-pager', '--literal-pathspecs', '--no-optional-locks', '-c', 'color.ui=false',
       '-c', 'core.quotePath=true', '-c', 'core.fsmonitor=false']


def stop_child(p):
    if p is not None and p.poll() is None:
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()


def deadline_signal(_signum, _frame):
    stop_child(ACTIVE)
    raise TimeoutError('Review capture deadline exceeded')


signal.signal(signal.SIGTERM, deadline_signal)
signal.signal(signal.SIGALRM, deadline_signal)
signal.setitimer(signal.ITIMER_REAL, 40)


def command(args, limit=MANIFEST_LIMIT, allow=(), input_data=None):
    global ACTIVE
    if time.monotonic() >= DEADLINE:
        raise TimeoutError('Review capture deadline exceeded')
    p = subprocess.Popen(GIT + args, stdin=subprocess.PIPE if input_data is not None else subprocess.DEVNULL,
                         stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                         start_new_session=True)
    ACTIVE = p
    streams = selectors.DefaultSelector()
    streams.register(p.stdout, selectors.EVENT_READ, 'out')
    streams.register(p.stderr, selectors.EVENT_READ, 'err')
    sent = 0
    if input_data is not None:
        if input_data:
            os.set_blocking(p.stdin.fileno(), False)
            streams.register(p.stdin, selectors.EVENT_WRITE, 'in')
        else:
            p.stdin.close()
    data = {'out': bytearray(), 'err': bytearray()}
    deadline = min(DEADLINE, time.monotonic() + 10)
    try:
        while streams.get_map():
            if time.monotonic() > deadline:
                raise ValueError('Git read timed out')
            for key, _ in streams.select(0.1):
                if key.data == 'in':
                    sent += os.write(p.stdin.fileno(), input_data[sent:sent + 4096])
                    if sent == len(input_data):
                        streams.unregister(p.stdin)
                        p.stdin.close()
                    continue
                chunk = os.read(key.fileobj.fileno(), 65536)
                if not chunk:
                    streams.unregister(key.fileobj)
                    continue
                target = data[key.data]
                target.extend(chunk)
                if len(target) > (limit if key.data == 'out' else 8192):
                    raise ValueError('Git output exceeded capture limit; no complete manifest')
        code = p.wait(timeout=1)
        if code != 0 and code not in allow:
            raise ValueError(data['err'].decode('utf-8', 'replace').strip() or 'Git read failed: ' + str(code))
        return bytes(data['out']), code
    finally:
        stop_child(p)
        p.wait()
        ACTIVE = None
        streams.close()
        p.stdout.close()
        p.stderr.close()
        if p.stdin is not None:
            p.stdin.close()


def git(args, limit=MANIFEST_LIMIT):
    return command(args, limit)[0]


def text(b):
    return b.decode('utf-8')


def digest(b):
    return hashlib.sha256(b).hexdigest()


def safe_path(path):
    if not path or path.startswith('/') or any(p in ('', '.', '..') for p in path.split('/')):
        raise ValueError('Invalid repository path')
    return path


def version(path='', mode='', blob=''):
    return dict(path=path, mode=mode, blobID=blob, content='', hash=digest(b''),
                size=0, complete=not path, binary=False, omission='')


def omitted(v, reason):
    v['complete'] = False
    v['hash'] = ''
    v['omission'] = reason
    return v


def fill(v, data):
    v['size'] = len(data)
    v['hash'] = digest(data)
    v['complete'] = True
    try:
        v['content'] = text(data)
        if b'\x00' in data:
            raise ValueError('binary')
    except (UnicodeError, ValueError):
        v['binary'] = True
        v['content'] = ''
        v['omission'] = 'binary or non-UTF-8 content'
    return v


def blob_cache(files, mode):
    sides = ('old',) if mode == 'workspace' else ('old', 'new')
    ids = sorted(set(f[s]['blobID'] for f in files[:FILE_COUNT] for s in sides
                     if f[s]['path'] and f[s]['mode'] in ('100644', '100755') and f[s]['blobID'].strip('0')))
    if not ids:
        return {}, {}
    raw, _ = command(['cat-file', '--batch-check'], input_data=('\n'.join(ids) + '\n').encode())
    sizes = {}
    for row in text(raw).splitlines():
        fields = row.split()
        if len(fields) != 3 or fields[1] != 'blob':
            raise ValueError('Missing or invalid captured blob')
        sizes[fields[0]] = int(fields[2])
    if set(sizes) != set(ids):
        raise ValueError('Incomplete blob manifest')
    chosen, budget = [], TOTAL_LIMIT
    for oid in ids:
        size = sizes[oid]
        if size <= FILE_LIMIT and size <= budget:
            chosen.append(oid)
            budget -= size
    contents = {}
    if chosen:
        raw, _ = command(['cat-file', '--batch'], limit=TOTAL_LIMIT + 65536,
                         input_data=('\n'.join(chosen) + '\n').encode())
        offset = 0
        for oid in chosen:
            end = raw.find(b'\n', offset)
            fields = text(raw[offset:end]).split()
            if end < 0 or fields != [oid, 'blob', str(sizes[oid])]:
                raise ValueError('Incomplete blob response')
            offset = end + 1
            contents[oid] = raw[offset:offset + sizes[oid]]
            offset += sizes[oid]
            if raw[offset:offset + 1] != b'\n' or len(contents[oid]) != sizes[oid]:
                raise ValueError('Incomplete blob content')
            offset += 1
        if offset != len(raw):
            raise ValueError('Unexpected blob response')
    return sizes, contents


def read_blob(v, budget, cache):
    if not v['path']:
        return v
    if v['mode'] not in ('100644', '100755'):
        return omitted(v, 'symlink, submodule or special file')
    sizes, contents = cache
    size = sizes.get(v['blobID'])
    if size is None:
        return omitted(v, 'missing blob (unresolved conflict or intent-to-add)')
    v['size'] = size
    if size > FILE_LIMIT or size > budget[0] or v['blobID'] not in contents:
        return omitted(v, 'file or total content budget exceeded')
    budget[0] -= size
    return fill(v, contents[v['blobID']])


def read_work(v, root, budget):
    if not v['path']:
        return v
    # Walk directory descriptors without following any symlink component.
    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
    try:
        parts = safe_path(v['path']).split('/')
        for part in parts[:-1]:
            child = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = child
        child = os.open(parts[-1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
        with os.fdopen(child, 'rb') as f:
            before = os.fstat(f.fileno())
            v['size'] = before.st_size
            if not stat.S_ISREG(before.st_mode):
                return omitted(v, 'special file')
            v['mode'] = '100755' if before.st_mode & 0o111 else '100644'
            if before.st_size > FILE_LIMIT or before.st_size > budget[0]:
                return omitted(v, 'file or total content budget exceeded')
            data = f.read(FILE_LIMIT + 1)
            after = os.fstat(f.fileno())
            if (before.st_size, before.st_mtime_ns, before.st_ctime_ns) != (after.st_size, after.st_mtime_ns, after.st_ctime_ns) or len(data) != before.st_size:
                raise ValueError('File changed during capture')
            budget[0] -= len(data)
            return fill(v, data)
    except OSError as e:
        return omitted(v, 'cannot safely read file: ' + e.strerror)
    finally:
        os.close(fd)


def parse_raw(raw):
    if raw and not raw.endswith(b'\x00'):
        raise ValueError('Incomplete Git manifest')
    fields = raw.split(b'\x00')
    files = []
    i = 0
    while i < len(fields) and fields[i]:
        meta = text(fields[i]).split()
        i += 1
        if len(meta) != 5 or not meta[0].startswith(':') or i >= len(fields):
            raise ValueError('Invalid Git manifest')
        old_mode, new_mode, old_id, new_id, status = meta
        old_mode = old_mode[1:]
        old_path = new_path = safe_path(text(fields[i]))
        i += 1
        if status[0] in 'RC':
            new_path = safe_path(text(fields[i]))
            i += 1
        if status[0] == 'A':
            old_path, old_mode, old_id = '', '', ''
        if status[0] == 'D':
            new_path, new_mode, new_id = '', '', ''
        files.append(dict(id=digest((old_path + '\x00' + new_path).encode()), status=status,
                          old=version(old_path, old_mode, old_id), new=version(new_path, new_mode, new_id),
                          indexBlobID='', indexStatus='', workStatus='', patch='', hunks=[],
                          patchComplete=True, omission=''))
    return files


def select_path(f):
    paths = REQ.get('paths') or []
    return not paths or any(f[side]['path'] == p or f[side]['path'].startswith(p.rstrip('/') + '/')
                            for p in paths for side in ('old', 'new'))


def snapshot():
    root = text(git(['rev-parse', '--show-toplevel'])).rstrip('\n')
    common = text(git(['rev-parse', '--path-format=absolute', '--git-common-dir'])).rstrip('\n')
    os.chdir(root)
    mode = REQ['mode']
    first_parent = False
    if mode == 'range':
        base = text(git(['rev-parse', '--verify', '--end-of-options', REQ['base'] + '^{commit}'])).strip()
        target = text(git(['rev-parse', '--verify', '--end-of-options', REQ['target'] + '^{commit}'])).strip()
        if REQ.get('mergeBase'):
            bases = text(git(['merge-base', '--all', base, target])).split()
            if len(bases) != 1:
                raise ValueError('Comparison needs one unambiguous merge base')
            base = bases[0]
    elif mode == 'commit':
        target = text(git(['rev-parse', '--verify', '--end-of-options', REQ['commit'] + '^{commit}'])).strip()
        parents = text(git(['rev-list', '--parents', '-n', '1', target])).split()
        first_parent = len(parents) > 2
        base = parents[1] if len(parents) > 1 else text(git(['hash-object', '-t', 'tree', '--stdin'])).strip()
    else:
        head, code = command(['rev-parse', '--verify', '--quiet', 'HEAD^{commit}'], 256, (1,))
        base = text(head).strip() if code == 0 else text(git(['hash-object', '-t', 'tree', '--stdin'])).strip()
        target = ''
    args = ['diff', '--raw', '-z', '--no-abbrev', '--no-ext-diff', '--no-textconv', '-M']
    if mode == 'staged':
        args.append('--cached')
    args.append(base)
    if target:
        args.append(target)
    args.append('--')
    files = parse_raw(git(args))
    status = {}
    untracked = []
    if mode in ('workspace', 'staged'):
        fields = git(['status', '--porcelain=v1', '-z', '--untracked-files=all']).split(b'\x00')
        i = 0
        while i < len(fields) and fields[i]:
            field = text(fields[i])
            i += 1
            xy, path = field[:2], safe_path(field[3:])
            if 'R' in xy or 'C' in xy:
                i += 1
            if xy == '??':
                untracked.append(path)
                status.setdefault(path, xy)
            else:
                status[path] = xy
    revived = set()
    if mode == 'workspace' and untracked:
        # Index deletion plus an untracked worktree file is one net change:
        # HEAD still has the path and the final worktree content is that same
        # path, so compare it as a modification instead of a delete plus add.
        deleted = {f['old']['path']: f for f in files if f['status'].startswith('D') and not f['new']['path']}
        for path in untracked:
            f = deleted.pop(path, None)
            if f is None:
                files.append(dict(id=digest(('\x00' + path).encode()), status='?', old=version(),
                                  new=version(path, '100644'), indexBlobID='', indexStatus='?', workStatus='?',
                                  patch='', hunks=[], patchComplete=True, omission=''))
                continue
            f['new']['path'] = path
            f['new']['mode'] = '100644'
            f['status'] = 'M'
            f['id'] = digest((f['old']['path'] + '\x00' + path).encode())
            revived.add(f['id'])
    files = sorted((f for f in files if select_path(f)), key=lambda f: (f['new']['path'] or f['old']['path']))
    if len(files) > 2048:
        raise ValueError('Review file manifest exceeds 2048 files; choose a smaller scope')
    paths = sorted(set(f[s]['path'] for f in files for s in ('old', 'new') if f[s]['path']))
    index = {}
    if mode in ('workspace', 'staged') and paths:
        for entry in git(['ls-files', '--stage', '-z', '--'] + paths).split(b'\x00'):
            if not entry:
                continue
            meta, path = text(entry).split('\t', 1)
            index.setdefault(path, []).append(meta)
    budget = [TOTAL_LIMIT]
    cache = blob_cache(files, mode)
    normalize_eol = mode == 'workspace' and eol_conversion()
    dropped = set()
    for n, f in enumerate(files):
        path = f['new']['path'] or f['old']['path']
        xy = status.get(path, '  ')
        f['indexStatus'], f['workStatus'] = xy
        if f['id'] in revived:
            f['workStatus'] = '?'
        f['indexBlobID'] = '|'.join(index.get(path, []))
        if n >= FILE_COUNT:
            f['omission'] = 'capture limited to 128 files; choose a smaller scope'
        elif f['status'][0] == 'U' or 'U' in xy or xy in ('AA', 'DD'):
            f['omission'] = 'unresolved conflict'
        if f['omission']:
            for side in ('old', 'new'):
                if f[side]['path']:
                    omitted(f[side], f['omission'])
            f['patchComplete'] = False
            continue
        f['old'] = read_blob(f['old'], budget, cache)
        f['new'] = read_work(f['new'], root, budget) if mode == 'workspace' else read_blob(f['new'], budget, cache)
        if f['id'] in revived and same_content(f['old'], f['new'], normalize_eol):
            # Net content is unchanged; refund capture budget to retained files.
            budget[0] += f['old']['size'] + f['new']['size']
            dropped.add(f['id'])
            continue
        reasons = sorted(set(v['omission'] for v in (f['old'], f['new']) if v['omission']))
        if reasons:
            f['omission'] = '; '.join(reasons)
            f['patchComplete'] = False
    if dropped:
        files = [f for f in files if f['id'] not in dropped]
    return dict(request=dict(REQ, owner=dict(REQ['owner'], repo=common, worktree=root)),
                baseSHA=base, targetSHA=target, firstParent=first_parent, files=files)


def fingerprint(s):
    # Source-of-change labels are useful metadata, but staging an identical
    # final file must not expire a workspace review (nor a work edit an index review).
    files = []
    for f in s['files']:
        files.append(dict(id=f['id'], old={k: f['old'][k] for k in ('path', 'mode', 'hash', 'size', 'complete', 'binary', 'omission')},
                          new={k: f['new'][k] for k in ('path', 'mode', 'hash', 'size', 'complete', 'binary', 'omission')}))
    value = dict(request=s['request'], baseSHA=s['baseSHA'], targetSHA=s['targetSHA'], files=files)
    return digest(json.dumps(value, sort_keys=True, ensure_ascii=False).encode())


def eol_conversion():
    # core.autocrlf makes checkout write CRLF for LF blobs (and the clean filter
    # hide it again), so raw worktree bytes differ from the frozen blob by line
    # endings alone. Compare and display them with the same normalization Git
    # applies; the captured Version bytes themselves stay untouched.
    raw, _ = command(['config', '--get', 'core.autocrlf'], 4096, (1,))
    return text(raw).strip().lower() in ('true', 'input')


def same_content(a, b, normalize_eol=False):
    if not (a['complete'] and b['complete']) or a['mode'] != b['mode']:
        return False
    if a['binary'] or b['binary']:
        return a['binary'] == b['binary'] and a['hash'] == b['hash']
    left, right = a['content'], b['content']
    if normalize_eol:
        left, right = left.replace('\r\n', '\n'), right.replace('\r\n', '\n')
    return left == right


def make_patch(f, normalize_eol=False):
    if f['omission']:
        return
    a, b = f['old'], f['new']
    old_name = 'a/' + a['path'] if a['path'] else '/dev/null'
    new_name = 'b/' + b['path'] if b['path'] else '/dev/null'
    # JSON quoting is compatible with Git's quoted UTF-8 path syntax here.
    quote = lambda s: json.dumps(s, ensure_ascii=False) if any(c in s for c in '\t\n\r"\\') else s
    def lines(content):
        if normalize_eol:
            content = content.replace('\r\n', '\n')
        parts = content.split('\n')
        return [line + '\n' for line in parts[:-1]] + ([parts[-1]] if parts[-1] else [])
    rows = list(difflib.unified_diff(lines(a['content']), lines(b['content']),
                                   quote(old_name), quote(new_name), n=3))
    output = []
    for row in rows:
        if row.endswith('\n'):
            output.append(row)
        else:
            output.extend([row + '\n', '\\ No newline at end of file\n'])
    if len(output) > PATCH_LINES:
        output = output[:PATCH_LINES]
        f['patchComplete'] = False
        f['patchOmission'] = 'patch exceeds 2000 lines; complete source retained'
    f['patch'] = ''.join(output)


try:
    for path in REQ.get('paths') or []:
        safe_path(path.rstrip('/'))
    if REQ['mode'] not in ('workspace', 'staged', 'commit', 'range'):
        raise ValueError('Unsupported review comparison')
    for attempt in range(2):
        first = snapshot()
        second = first if REQ['mode'] in ('commit', 'range') else snapshot()
        canonical = lambda s: json.dumps(s, sort_keys=True, ensure_ascii=False).encode()
        if canonical(first) == canonical(second):
            result = first
            result['fingerprint'] = fingerprint(first)
            normalize_eol = REQ['mode'] == 'workspace' and eol_conversion()
            for f in result['files']:
                make_patch(f, normalize_eol)
            print(json.dumps(result, ensure_ascii=False))
            break
    else:
        raise ValueError('Repository kept changing during capture; retry')
except Exception as e:
    print(json.dumps(dict(error=str(e))))
    sys.exit(1)
