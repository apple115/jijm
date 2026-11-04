package hc

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Transport starts one `hc connect` process and returns its stdio.
// Tests replace it with in-memory pipes.
type Transport interface {
	Connect(ctx context.Context) (io.ReadWriteCloser, error)
}

// Lookup seams; tests replace them to describe a machine without touching
// the real filesystem, PATH or HOME.
var (
	fileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	lookupPath  = exec.LookPath
	userHomeDir = os.UserHomeDir
)

// FindPath resolves hc with no configured path. An empty string means it is
// not installed; the GUI shows that instead of starting a server.
func FindPath() string {
	path, _ := Find("")
	return path
}

// Find resolves hc. JIJM_HC wins, then the path saved in settings, then
// PATH, then the directories a Finder- or launchd-started app does not have
// on PATH (/opt/homebrew/bin and friends). The error names every location
// searched, so the sidebar can tell the person what to install or set.
func Find(configured string) (string, error) {
	if p := strings.TrimSpace(os.Getenv("JIJM_HC")); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: JIJM_HC=%s 不存在；请在设置里指定 hc 路径（%s）", ErrHCPath, p, hcSearched())
	}
	if p := strings.TrimSpace(configured); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: 设置里的 hc 路径 %s 不存在；请在设置里指定 hc 路径（%s）", ErrHCPath, p, hcSearched())
	}
	if p, err := lookupPath("hc"); err == nil && p != "" {
		return p, nil
	}
	for _, p := range hcCandidates() {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w: 未找到 hc（%s）；请在设置里指定 hc 路径，或设置 JIJM_HC",
		ErrHCPath, hcSearched())
}

// hcSearched names every location Find tries, for error messages.
func hcSearched() string {
	return "已搜索：JIJM_HC、设置中的 hc 路径、PATH、" + strings.Join(hcCandidates(), "、")
}

// hcCandidates is where a graphical launch may find hc without a login
// shell's PATH.
func hcCandidates() []string {
	out := []string{
		"/opt/homebrew/bin/hc",
		"/usr/local/bin/hc",
	}
	if home, err := userHomeDir(); err == nil && home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", "hc"),
			filepath.Join(home, "bin", "hc"),
		)
	}
	return append(out, "/usr/bin/hc")
}

// ExecTransport runs `hc connect` (docs/architecture.md 4.2). It is used
// for both the RPC and the events connection.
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

// procConn is the stdio of one hc connect process.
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

// StderrTail returns the end of the process's stderr, for the connection
// status the sidebar shows.
func (p *procConn) StderrTail() string {
	if p.tail == nil {
		return ""
	}
	return strings.TrimSpace(p.tail.String())
}

// stderrTailer lets the client include a failed hc's message in its
// status instead of a bare EOF.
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
