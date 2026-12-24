//go:build linux

package gitwatch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux watches are inotify watches, one per directory. The walk skips the
// heavyweight Git object/log directories and nested .git directories because
// the caller watches the repository's git dir and common dir explicitly.
const linuxWatchMask = unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE |
	unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO |
	unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR

type linuxWatch struct {
	fd       int
	stopR    int
	stopW    int
	send     func([]string, bool, error)
	roots    map[string]bool
	dirs     map[int]string
	pathWD   map[string]int
	closed   atomic.Bool
	stopOnce sync.Once
	closeMu  sync.Mutex
	closedFD bool
}

// WatchPaths starts a recursive inotify watcher for the given directories.
// It reports absolute paths of changed entries; moved, deleted or overflowed
// events also set rescan when the watched tree can no longer be trusted.
func WatchPaths(roots []string, send func([]string, bool, error)) (func(), error) {
	if len(roots) == 0 {
		return nil, errors.New("inotify: no paths")
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("inotify: init: %w", err)
	}
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("inotify: stop pipe: %w", err)
	}
	w := &linuxWatch{
		fd: fd, stopR: pipe[0], stopW: pipe[1], send: send,
		roots: make(map[string]bool), dirs: make(map[int]string), pathWD: make(map[string]int),
	}
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" || !filepath.IsAbs(root) {
			w.closeFDs()
			return nil, fmt.Errorf("inotify: invalid root %q", root)
		}
		info, err := os.Stat(root)
		if err != nil {
			w.closeFDs()
			return nil, err
		}
		if !info.IsDir() {
			w.closeFDs()
			return nil, fmt.Errorf("inotify: %q is not a directory", root)
		}
		w.roots[root] = true
		if err := w.addTree(root); err != nil {
			w.closeFDs()
			return nil, err
		}
	}
	go w.loop()
	return func() {
		w.stopOnce.Do(func() {
			w.closed.Store(true)
			_, _ = unix.Write(w.stopW, []byte{1})
		})
	}, nil
}

func (w *linuxWatch) closeFDs() {
	w.closeMu.Lock()
	defer w.closeMu.Unlock()
	if w.closedFD {
		return
	}
	w.closedFD = true
	for wd := range w.dirs {
		_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
	}
	_ = unix.Close(w.fd)
	_ = unix.Close(w.stopR)
	_ = unix.Close(w.stopW)
	w.dirs = nil
	w.pathWD = nil
}

func (w *linuxWatch) addTree(root string) error {
	gitDir := false
	if _, err := os.Stat(filepath.Join(root, "HEAD")); err == nil {
		if info, err := os.Stat(filepath.Join(root, "objects")); err == nil && info.IsDir() {
			gitDir = true
		}
	}
	if filepath.Base(root) == ".git" {
		gitDir = true
	}
	rootGitDir := gitDir
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root {
			name := d.Name()
			if !rootGitDir && name == ".git" {
				// A normal checkout keeps its git dir inside the worktree. Watch
				// that metadata directory explicitly (without objects/logs) and
				// skip it in the worktree walk so refs and index events arrive.
				_ = w.addTree(path)
				return filepath.SkipDir
			}
			if rootGitDir && (name == "objects" || name == "logs" || name == "hooks" || name == "lfs") {
				return filepath.SkipDir
			}
		}
		if err := w.addDir(path); err != nil {
			if path == root {
				return err
			}
			// A directory that vanished or denied a watch is reported as a
			// rescan-worthy gap rather than aborting the whole tree.
			return nil
		}
		return nil
	})
}

func (w *linuxWatch) addDir(path string) error {
	path = filepath.Clean(path)
	if _, ok := w.pathWD[path]; ok {
		return nil
	}
	wd, err := unix.InotifyAddWatch(w.fd, path, linuxWatchMask)
	if err != nil {
		return err
	}
	w.dirs[wd] = path
	w.pathWD[path] = wd
	return nil
}

func (w *linuxWatch) removeTree(path string) {
	prefix := path + string(filepath.Separator)
	remove := make([]int, 0)
	for wd, dir := range w.dirs {
		if dir == path || strings.HasPrefix(dir, prefix) {
			remove = append(remove, wd)
		}
	}
	for _, wd := range remove {
		if dir, ok := w.dirs[wd]; ok {
			delete(w.pathWD, dir)
			delete(w.dirs, wd)
		}
		_, _ = unix.InotifyRmWatch(w.fd, uint32(wd))
	}
}

func (w *linuxWatch) loop() {
	defer w.closeFDs()
	buf := make([]byte, 64<<10)
	poll := []unix.PollFd{
		{Fd: int32(w.fd), Events: unix.POLLIN},
		{Fd: int32(w.stopR), Events: unix.POLLIN},
	}
	for {
		if w.closed.Load() {
			return
		}
		poll[0].Revents, poll[1].Revents = 0, 0
		_, err := unix.Poll(poll, -1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			if !w.closed.Load() {
				w.deliver(nil, false, fmt.Errorf("inotify: poll: %w", err))
			}
			return
		}
		if poll[1].Revents != 0 {
			return
		}
		if poll[0].Revents&(unix.POLLIN|unix.POLLERR|unix.POLLHUP) == 0 {
			continue
		}
		names := make([]string, 0)
		rescan := false
		for {
			n, err := unix.Read(w.fd, buf)
			if n < 0 {
				if err == unix.EAGAIN || err == unix.EWOULDBLOCK || err == unix.EINTR {
					break
				}
				if !w.closed.Load() {
					w.deliver(nil, false, fmt.Errorf("inotify: read: %w", err))
				}
				return
			}
			if n == 0 {
				break
			}
			offset := 0
			for offset+unix.SizeofInotifyEvent <= n {
				raw := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
				nameLen := int(raw.Len)
				if offset+unix.SizeofInotifyEvent+nameLen > n {
					rescan = true
					break
				}
				nameBytes := buf[offset+unix.SizeofInotifyEvent : offset+unix.SizeofInotifyEvent+nameLen]
				if i := strings.IndexByte(string(nameBytes), 0); i >= 0 {
					nameBytes = nameBytes[:i]
				}
				name := string(nameBytes)
				offset += unix.SizeofInotifyEvent + nameLen

				mask := raw.Mask
				if mask&unix.IN_Q_OVERFLOW != 0 {
					rescan = true
					continue
				}
				dir, ok := w.dirs[int(raw.Wd)]
				if mask&unix.IN_IGNORED != 0 {
					if ok {
						delete(w.dirs, int(raw.Wd))
						delete(w.pathWD, dir)
					}
					continue
				}
				if !ok || dir == "" {
					rescan = true
					continue
				}
				path := dir
				if name != "" {
					path = filepath.Join(dir, name)
				}
				if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 && w.roots[dir] {
					w.deliver([]string{path}, true, fmt.Errorf("inotify: watched path moved or removed (%s)", path))
					return
				}
				names = append(names, path)
				if mask&unix.IN_ISDIR != 0 {
					if mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
						if err := w.addTree(path); err != nil {
							rescan = true
						}
					}
					if mask&(unix.IN_DELETE|unix.IN_MOVED_FROM) != 0 {
						w.removeTree(path)
					}
				}
			}
		}
		if len(names) > 0 || rescan {
			w.deliver(names, rescan, nil)
		}
	}
}

func (w *linuxWatch) deliver(names []string, rescan bool, err error) {
	if w.closed.Load() {
		return
	}
	w.send(names, rescan, err)
}
