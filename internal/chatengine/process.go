package chatengine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"jijm/internal/fileutil"
)

func Find(id ID) (string, error) {
	if id != Agy && id != Codex && id != Pi {
		return "", fmt.Errorf("unknown executable for %s", id.Name())
	}
	return fileutil.FindExecutable(fileutil.ExecutableSpec{Name: string(id), LookPath: exec.LookPath, UserHomeDir: os.UserHomeDir, FileExists: func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir() && info.Mode().IsRegular()
	}})
}

// ExternalProcess describes an engine subprocess hosted outside local os/exec
// (for example, inside WSL via the embedded Linux executor).
type ExternalProcess struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Wait   func() error
	Close  func() error
}

// ExternalLauncher optionally spawns chatengine processes in an external
// environment (such as WSL on Windows).
type ExternalLauncher func(ctx context.Context, id ID, path string, args []string, opts OpenOptions) (*ExternalProcess, bool, error)

var (
	externalLauncherMu sync.RWMutex
	externalLauncher   ExternalLauncher
	nativeCmdHook      func(*exec.Cmd) func()
)

func SetExternalLauncher(fn ExternalLauncher, cmdHook func(*exec.Cmd) func()) {
	externalLauncherMu.Lock()
	externalLauncher = fn
	nativeCmdHook = cmdHook
	externalLauncherMu.Unlock()
}

type process struct {
	cmd     *exec.Cmd
	waitFn  func() error
	closeFn func() error
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	events  chan Event
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	once    sync.Once
	writeMu sync.Mutex
	eventMu sync.RWMutex
}

func startProcess(ctx context.Context, id ID, path string, args []string, opts OpenOptions) (*process, error) {
	ctx, cancel := context.WithCancel(ctx)
	externalLauncherMu.RLock()
	launcher := externalLauncher
	cmdHook := nativeCmdHook
	externalLauncherMu.RUnlock()
	if launcher != nil {
		ext, handled, err := launcher(ctx, id, path, args, opts)
		if err != nil {
			cancel()
			return nil, err
		}
		if handled && ext != nil {
			return &process{
				waitFn:  ext.Wait,
				closeFn: ext.Close,
				stdin:   ext.Stdin,
				stdout:  ext.Stdout,
				events:  make(chan Event, 128),
				ctx:     ctx,
				cancel:  cancel,
				done:    make(chan struct{}),
			}, nil
		}
	}
	if path == "" {
		var err error
		path, err = Find(id)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = opts.Cwd
	cmd.Stderr = opts.Stderr
	baseEnv := os.Environ()
	baseEnv = withStandardPath(baseEnv)
	if id == Agy {
		baseEnv = agyEnv(baseEnv)
	}
	env := withEnvVar(baseEnv, "JIJM_CLIENT", "1")
	if v := strings.TrimSpace(opts.ChatID); v != "" {
		env = withEnvVar(env, "JIJM_CHAT_ID", v)
	}
	if v := strings.TrimSpace(opts.BoardSocketPath); v != "" {
		env = withEnvVar(env, "JIJM_BOARD_SOCKET", v)
	}
	cmd.Env = env
	var cleanupHook func()
	if cmdHook != nil {
		cleanupHook = cmdHook(cmd)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if cleanupHook != nil {
			cleanupHook()
		}
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if cleanupHook != nil {
			cleanupHook()
		}
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if cleanupHook != nil {
			cleanupHook()
		}
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	if cleanupHook != nil {
		cleanupHook()
	}
	return &process{cmd: cmd, stdin: stdin, stdout: stdout, events: make(chan Event, 128), ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}

func (p *process) run(read func([]byte), finished func(error)) {
	defer func() {
		p.cancel()
		p.eventMu.Lock()
		close(p.events)
		p.eventMu.Unlock()
		close(p.done)
	}()
	scanner := bufio.NewScanner(p.stdout)
	scanner.Buffer(make([]byte, 65536), 16*1024*1024)
	for scanner.Scan() {
		read(scanner.Bytes())
	}
	err := scanner.Err()
	if err != nil {
		p.cancel()
	}
	var waitErr error
	if p.waitFn != nil {
		waitErr = p.waitFn()
	} else if p.cmd != nil {
		waitErr = p.cmd.Wait()
	}
	if err == nil {
		err = waitErr
	}
	finished(err)
}

func (p *process) emit(event Event) {
	p.eventMu.RLock()
	defer p.eventMu.RUnlock()
	if p.ctx.Err() != nil {
		return
	}
	select {
	case p.events <- event:
	case <-p.ctx.Done():
	}
}

func (p *process) write(message any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-p.ctx.Done():
		return ErrClosed
	default:
	}
	return json.NewEncoder(p.stdin).Encode(message)
}

func (p *process) Events() <-chan Event { return p.events }

func (p *process) Close() error {
	p.once.Do(func() {
		_ = p.stdin.Close()
		go func() {
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-p.done:
			case <-timer.C:
				if p.closeFn != nil {
					_ = p.closeFn()
				}
				p.cancel()
			}
		}()
	})
	return nil
}

func withStandardPath(env []string) []string {
	if runtime.GOOS == "windows" {
		return env
	}
	dirs := make([]string, 0, 6)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".bun", "bin"),
		)
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	for i, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if key != "PATH" {
			continue
		}
		parts := filepath.SplitList(value)
		present := make(map[string]bool, len(parts)+len(dirs))
		for _, part := range parts {
			present[part] = true
		}
		added := make([]string, 0, len(dirs))
		for _, dir := range dirs {
			if !present[dir] {
				present[dir] = true
				added = append(added, dir)
			}
		}
		if len(added) == 0 {
			return env
		}
		out := append([]string(nil), env...)
		out[i] = "PATH=" + strings.Join(append(added, parts...), string(os.PathListSeparator))
		return out
	}
	return append(env, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

func agyEnv(base []string) []string {
	env := make([]string, 0, len(base)+1)
	hasGoDebug := false
	for _, entry := range base {
		if value, ok := strings.CutPrefix(entry, "GODEBUG="); ok {
			hasGoDebug = true
			if !strings.Contains(value, "http2client=") {
				if value == "" {
					entry = "GODEBUG=http2client=0"
				} else {
					entry = "GODEBUG=" + value + ",http2client=0"
				}
			}
		}
		env = append(env, entry)
	}
	if !hasGoDebug {
		env = append(env, "GODEBUG=http2client=0")
	}
	return env
}

func withEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}
