package hc

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"jijm/internal/fileutil"
)

type Transport interface {
	Connect(ctx context.Context) (io.ReadWriteCloser, error)
}

var (
	fileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	lookupPath  = exec.LookPath
	userHomeDir = os.UserHomeDir
)

func FindPath() string {
	path, _ := Find("")
	return path
}

func Find(configured string) (string, error) {
	return fileutil.FindExecutable(fileutil.ExecutableSpec{
		Name:        "hc",
		EnvVar:      "JIJM_HC",
		Configured:  configured,
		FileExists:  fileExists,
		LookPath:    lookupPath,
		UserHomeDir: userHomeDir,
		MissingEnvError: func(p, _ string) error {
			return fmt.Errorf("%w: JIJM_HC=%s 不存在；请在设置里指定 hc 路径（%s）", ErrHCPath, p, hcSearched())
		},
		MissingConfiguredError: func(p, _ string) error {
			return fmt.Errorf("%w: 设置里的 hc 路径 %s 不存在；请在设置里指定 hc 路径（%s）", ErrHCPath, p, hcSearched())
		},
		NotFoundError: func(_ string) error {
			return fmt.Errorf("%w: 未找到 hc（%s）；请在设置里指定 hc 路径，或设置 JIJM_HC", ErrHCPath, hcSearched())
		},
	})
}

func hcSearched() string {
	return "已搜索：JIJM_HC、设置中的 hc 路径、PATH、" + strings.Join(hcCandidates(), "、")
}

func hcCandidates() []string {
	return fileutil.StandardExecutableCandidates("hc", userHomeDir, nil)
}

type ExecTransport struct {
	Path string
}

func (t ExecTransport) Connect(ctx context.Context) (io.ReadWriteCloser, error) {
	cmd := exec.CommandContext(ctx, t.Path, "connect")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("hc: connect stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("hc: connect stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("hc: connect stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("hc: start %s: %w", t.Path, err)
	}

	tail := &tailBuffer{limit: 4 << 10}
	go func() { _, _ = io.Copy(tail, stderr) }()

	return &procConn{cmd: cmd, stdin: stdin, stdout: stdout, tail: tail}, nil
}

type procConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	tail   *tailBuffer

	closeOnce sync.Once
}

func (p *procConn) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *procConn) Write(b []byte) (int, error) { return p.stdin.Write(b) }

func (p *procConn) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
	})
	return nil
}

func (p *procConn) StderrTail() string {
	if p.tail == nil {
		return ""
	}
	return strings.TrimSpace(p.tail.String())
}

type stderrTailer interface {
	StderrTail() string
}

type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
