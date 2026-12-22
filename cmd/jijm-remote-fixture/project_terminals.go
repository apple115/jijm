package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

const fixtureTermPrompt = "\x1b[1;32mjijm@mac\x1b[0m:\x1b[1;34m~/Develop/jijm\x1b[0m$ "

type fixtureTermSession struct {
	cols int
	rows int
	out  bytes.Buffer
	line []byte
}

func (h fixtureHost) ChatTerminals() host.ChatTerminals {
	return fixtureChatTerminals{b: h.b}
}

type fixtureChatTerminals struct {
	b *fixtureBackend
}

func (c fixtureChatTerminals) Supported() bool {
	return c.b != nil && c.b.enableTerminals
}

func (c fixtureChatTerminals) List(_ context.Context, chatID string) ([]host.ChatTerminalInfo, error) {
	if !c.Supported() {
		return []host.ChatTerminalInfo{}, nil
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	list := c.b.chatTerms[chatID]
	out := make([]host.ChatTerminalInfo, len(list))
	copy(out, list)
	return out, nil
}

func (c fixtureChatTerminals) Create(_ context.Context, chatID string, req host.CreateChatTerminalReq) (host.ChatTerminalInfo, error) {
	if !c.Supported() {
		return host.ChatTerminalInfo{}, remote.ErrUnsupported
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if c.b.chatTerms == nil {
		c.b.chatTerms = make(map[string][]host.ChatTerminalInfo)
	}
	if len(c.b.chatTerms[chatID]) >= host.MaxChatTerminals {
		return host.ChatTerminalInfo{}, host.ErrChatTerminalLimit
	}
	c.b.termNext++
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		cwd = "/Users/apple115/Develop/jijm"
	}
	info := host.ChatTerminalInfo{
		Address: fmt.Sprintf("term-%d", c.b.termNext),
		ChatID:  chatID,
		Name:    fmt.Sprintf("shell %d", c.b.termNext),
		Status:  "running",
		Cwd:     cwd,
	}
	c.b.chatTerms[chatID] = append(c.b.chatTerms[chatID], info)
	return info, nil
}

func (c fixtureChatTerminals) Close(_ context.Context, chatID, address string) error {
	if !c.Supported() {
		return remote.ErrUnsupported
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	list := c.b.chatTerms[chatID]
	kept := list[:0]
	for _, info := range list {
		if info.Address != address {
			kept = append(kept, info)
		}
	}
	c.b.chatTerms[chatID] = kept
	return nil
}

func (c fixtureChatTerminals) CloseAll(_ context.Context, chatID string) error {
	if !c.Supported() {
		return remote.ErrUnsupported
	}
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	delete(c.b.chatTerms, chatID)
	return nil
}

func fixtureTermKey(connID, runID string) string {
	return connID + "\x00" + runID
}

func (b *fixtureBackend) RunTerminalAttach(connID, runID string, cols, rows int) (remote.ShellAttachResult, error) {
	if !b.enableTerminals {
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.termSessions == nil {
		b.termSessions = make(map[string]*fixtureTermSession)
	}
	s := &fixtureTermSession{cols: cols, rows: rows}
	s.out.WriteString("\x1b[2J\x1b[H")
	s.out.WriteString("\x1b[1;36mjijm fixture terminal\x1b[0m (" + runID + ")\r\n")
	s.out.WriteString("Type help, pwd, ls, uname, or clear.\r\n")
	s.out.WriteString(fixtureTermPrompt)
	b.termSessions[fixtureTermKey(connID, runID)] = s
	return remote.ShellAttachResult{Cols: cols, Rows: rows}, nil
}

func (b *fixtureBackend) RunTerminalFrame(connID, runID string) (remote.ShellFrame, bool) {
	if !b.enableTerminals {
		return remote.ShellFrame{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.termSessions[fixtureTermKey(connID, runID)]
	if s == nil || s.out.Len() == 0 {
		return remote.ShellFrame{}, false
	}
	data := make([]byte, s.out.Len())
	copy(data, s.out.Bytes())
	s.out.Reset()
	return remote.ShellFrame{
		Cols:  s.cols,
		Rows:  s.rows,
		Data:  data,
		AtMS:  time.Now().UnixMilli(),
		RunID: runID,
	}, true
}

func (b *fixtureBackend) RunTerminalRaw(connID, runID string, data []byte) error {
	if !b.enableTerminals {
		return remote.ErrUnsupported
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.termSessions[fixtureTermKey(connID, runID)]
	if s == nil {
		return remote.ErrNotReady
	}
	for _, ch := range data {
		switch ch {
		case 0x03: // Ctrl+C
			s.line = nil
			s.out.WriteString("^C\r\n" + fixtureTermPrompt)
		case 0x0c: // Ctrl+L
			s.line = nil
			s.out.WriteString("\x1b[2J\x1b[H" + fixtureTermPrompt)
		case 0x7f, 0x08: // Backspace
			if len(s.line) > 0 {
				s.line = s.line[:len(s.line)-1]
				s.out.WriteString("\b \b")
			}
		case '\r', '\n':
			cmd := strings.TrimSpace(string(s.line))
			s.line = nil
			s.out.WriteString("\r\n")
			switch cmd {
			case "":
			case "pwd":
				s.out.WriteString("/Users/apple115/Develop/jijm\r\n")
			case "ls":
				s.out.WriteString("\x1b[1;34mcmd\x1b[0m  \x1b[1;34minternal\x1b[0m  \x1b[1;34mios\x1b[0m  \x1b[1;34mscripts\x1b[0m  AGENTS.md  go.mod  mygo.config.ts\r\n")
			case "uname", "uname -a":
				s.out.WriteString("Darwin mac-fixture 25.0.0 arm64\r\n")
			case "help":
				s.out.WriteString("commands: pwd, ls, uname, clear, help\r\n")
			case "clear":
				s.out.WriteString("\x1b[2J\x1b[H")
			default:
				s.out.WriteString("echo: " + cmd + "\r\n")
			}
			s.out.WriteString(fixtureTermPrompt)
		default:
			if ch >= 0x20 && ch <= 0x7e {
				s.line = append(s.line, ch)
				s.out.WriteByte(ch)
			}
		}
	}
	return nil
}

func (b *fixtureBackend) RunTerminalResize(connID, runID string, cols, rows int) error {
	if !b.enableTerminals {
		return remote.ErrUnsupported
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.termSessions[fixtureTermKey(connID, runID)]; s != nil && cols > 0 && rows > 0 {
		s.cols, s.rows = cols, rows
	}
	return nil
}

func (b *fixtureBackend) RunTerminalDetach(connID, runID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.termSessions, fixtureTermKey(connID, runID))
}
