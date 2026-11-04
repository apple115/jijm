// Package claude owns the Claude Agent SDK sidecar process.
//
// The Go side speaks a minimal line-delimited JSON protocol with a Node
// sidecar (sidecar/main.mjs) that wraps the official
// @anthropic-ai/claude-agent-sdk. The sidecar forwards every SDK message
// verbatim; mapping those messages to UI items happens in package app
// (docs/architecture.md 4.3).
package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable says the sidecar cannot start: no Node, no script, or no
// SDK dependency installed.
var ErrUnavailable = errors.New("claude sidecar unavailable")

// ErrClosed is returned by commands sent after Close.
var ErrClosed = errors.New("claude session closed")

// Message is one frame from the sidecar.
type Message struct {
	Type      string          `json:"type"` // ready / event / turn_end / error / closed
	PID       int             `json:"pid,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Event     json.RawMessage `json:"event,omitempty"`
	Subtype   string          `json:"subtype,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type command struct {
	Type         string `json:"type"`
	Cwd          string `json:"cwd,omitempty"`
	Resume       string `json:"resume,omitempty"`
	SystemPrompt string `json:"system_prompt,omitempty"`
	Model        string `json:"model,omitempty"`
	Text         string `json:"text,omitempty"`
}

// Options configures a session.
type Options struct {
	// Cwd is the orchestrator's working directory and the default project
	// for workers it starts.
	Cwd string
	// Resume continues a previous SDK session id.
	Resume string
	// SystemPrompt is appended to the claude_code preset.
	SystemPrompt string
	// Model overrides the CLI's configured model when set.
	Model string
	// NodePath is the Node executable; empty means find "node" in PATH.
	NodePath string
	// SidecarPath is sidecar/main.mjs; empty means Find.
	SidecarPath string
	// Stderr receives the sidecar's logs; nil means os.Stderr.
	Stderr io.Writer
}

// Session is one long-lived Claude Agent SDK query.
type Session struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	events chan Message
	doneCh chan struct{}

	mu        sync.Mutex
	closed    bool
	sessionID string
	closeOnce sync.Once
}

// Find locates sidecar/main.mjs. JIJM_SIDECAR wins; then the executable's
// bundle layout; then the current directory (go run / dev builds).
func Find() (string, error) {
	if p := os.Getenv("JIJM_SIDECAR"); p != "" {
		if fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("%w: JIJM_SIDECAR=%s", ErrUnavailable, p)
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "sidecar", "main.mjs"),
			filepath.Join(dir, "..", "Resources", "sidecar", "main.mjs"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, walkUp(wd, "sidecar/main.mjs")...)
	}
	for _, p := range candidates {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w: sidecar/main.mjs not found", ErrUnavailable)
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// walkUp looks for rel in dir and its parents, so a dev build finds the
// sidecar when started from a subdirectory.
func walkUp(dir, rel string) []string {
	var out []string
	for i := 0; i < 4; i++ {
		out = append(out, filepath.Join(dir, rel))
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}

// Start spawns the sidecar and sends start. The session stays alive until
// Close or until the SDK process ends; Events closes when it does.
func Start(ctx context.Context, opts Options) (*Session, error) {
	sidecar := opts.SidecarPath
	if sidecar == "" {
		var err error
		sidecar, err = Find()
		if err != nil {
			return nil, err
		}
	}
	node := opts.NodePath
	if node == "" {
		var err error
		node, err = exec.LookPath("node")
		if err != nil {
			return nil, fmt.Errorf("%w: node not found in PATH", ErrUnavailable)
		}
	}
	// The SDK is a Node package beside the script; a missing node_modules
	// gives a clear "npm install" error from Node itself.

	cmd := exec.CommandContext(ctx, node, sidecar)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = cleanEnv(os.Environ())
	cmd.Stderr = opts.Stderr
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: start sidecar: %v", ErrUnavailable, err)
	}

	s := &Session{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan Message, 256),
		doneCh: make(chan struct{}),
	}
	go s.read(stdout)

	if err := s.write(command{
		Type:         "start",
		Cwd:          opts.Cwd,
		Resume:       opts.Resume,
		SystemPrompt: opts.SystemPrompt,
		Model:        opts.Model,
	}); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// cleanEnv drops hc's terminal variables so a GUI launched from an hc
// terminal does not make the sidecar believe it is a worker
// (docs/architecture.md 4.4).
func cleanEnv(env []string) []string {
	out := env[:0]
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "HC_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (s *Session) read(r io.Reader) {
	defer close(s.events)
	defer close(s.doneCh)
	scanner := bufio.NewScanner(r)
	// One assistant message can carry a large tool result; the default
	// 64 KiB token limit is too small for a terminal read.
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			s.emit(Message{Type: "error", Error: "sidecar sent an invalid frame: " + err.Error()})
			continue
		}
		if m.Type == "" {
			continue
		}
		if m.Type == "ready" && m.SessionID != "" {
			s.mu.Lock()
			s.sessionID = m.SessionID
			s.mu.Unlock()
		}
		s.emit(m)
	}
	if err := scanner.Err(); err != nil {
		s.emit(Message{Type: "error", Error: err.Error()})
	}
	_ = s.cmd.Wait()
}

func (s *Session) emit(m Message) {
	defer func() { _ = recover() }() // a closed channel after shutdown
	s.events <- m
}

// Turn queues one user message for the orchestrator.
func (s *Session) Turn(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.write(command{Type: "turn", Text: text})
}

// Interrupt stops the current turn. The session and live workers remain.
func (s *Session) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.write(command{Type: "interrupt"})
}

// SessionID is the SDK session id, empty until system/init arrives.
func (s *Session) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// Events is the sidecar's frame stream. It closes when the process ends.
func (s *Session) Events() <-chan Message { return s.events }

func (s *Session) write(cmd command) error {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	_, err = s.stdin.Write(append(raw, '\n'))
	return err
}

// Close asks the sidecar to end the SDK query and closes its stdin. It does
// not wait: the GUI must not freeze while a child exits.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		err = s.write(command{Type: "close"})
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		_ = s.stdin.Close()
		go func() {
			select {
			case <-s.doneCh:
			case <-time.After(3 * time.Second):
				if s.cmd.Process != nil {
					_ = s.cmd.Process.Kill()
				}
			}
		}()
	})
	return err
}
