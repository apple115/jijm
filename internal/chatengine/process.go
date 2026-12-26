package chatengine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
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

type process struct {
	cmd     *exec.Cmd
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
	if path == "" {
		var err error
		path, err = Find(id)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = opts.Cwd
	cmd.Stderr = opts.Stderr
	baseEnv := os.Environ()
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
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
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
	if waitErr := p.cmd.Wait(); err == nil {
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
				p.cancel()
			}
		}()
	})
	return nil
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
