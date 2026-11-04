package hc

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// Transport starts one `hc connect` process and returns its stdio.
// Tests replace it with in-memory pipes.
type Transport interface {
	Connect(ctx context.Context) (io.ReadWriteCloser, error)
}

// FindPath resolves hc from PATH. An empty string means it is not
// installed; the GUI shows that instead of starting a server.
func FindPath() string {
	path, err := exec.LookPath("hc")
	if err != nil {
		return ""
	}
	return path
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
