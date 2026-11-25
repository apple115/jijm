package sshlogs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

var errSessionDenied = errors.New("project session is no longer authorized")

type AuditEntry struct {
	ID       string    `json:"operation_id"`
	Project  string    `json:"project_id"`
	Chat     string    `json:"chat_id"`
	Target   string    `json:"target,omitempty"`
	Source   string    `json:"source,omitempty"`
	Command  string    `json:"command,omitempty"`
	Error    string    `json:"error,omitempty"`
	Time     time.Time `json:"time"`
	Duration int64     `json:"duration_ms"`
	Status   string    `json:"status"`
}

func newAuditEntry(project, chat string, tool ToolCall, now time.Time) AuditEntry {
	var id [16]byte
	rand.Read(id[:])
	entry := AuditEntry{ID: "ssh-" + hex.EncodeToString(id[:]), Project: project, Chat: chat, Time: now.UTC()}
	var args struct {
		Target    string `json:"target"`
		Query     string `json:"query"`
		Container string `json:"container"`
		Lines     int    `json:"lines"`
		Offset    int    `json:"offset"`
		Since     string `json:"since"`
		Until     string `json:"until"`
		Contains  string `json:"contains"`
	}
	if json.Unmarshal(tool.Arguments, &args) == nil {
		if validAlias(args.Target) {
			entry.Target = args.Target
		}
		switch tool.Name {
		case "docker_ps":
			entry.Source = "docker:ps"
			entry.Command = "docker ps -a"
		case "docker_logs":
			if validContainerName(args.Container) {
				entry.Source = "docker:" + args.Container
			} else {
				entry.Source = "docker:logs"
			}
			lines := args.Lines
			if lines <= 0 {
				lines = 200
			}
			cmd := fmt.Sprintf("docker logs --tail %d", lines)
			if s := strings.TrimSpace(args.Since); s != "" {
				cmd += " --since " + s
			}
			if u := strings.TrimSpace(args.Until); u != "" {
				cmd += " --until " + u
			}
			if args.Container != "" {
				cmd += " " + args.Container
			}
			if args.Contains != "" {
				cmd += fmt.Sprintf(" | grep -F %q", args.Contains)
			}
			if args.Offset > 0 {
				cmd += fmt.Sprintf(" (offset=%d)", args.Offset)
			}
			entry.Command = cmd
		default:
			if query, err := ParseQuery(args.Query, maxQueryLines); err == nil {
				entry.Source = query.Source
			}
			entry.Command = strings.TrimSpace(args.Query)
		}
	}
	return entry
}

func (e *AuditEntry) finish(started time.Time, err error) {
	e.Duration = time.Since(started).Milliseconds()
	if err != nil {
		msg := err.Error()
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		e.Error = msg
	}
	switch {
	case err == nil:
		e.Status = "success"
	case errors.Is(err, context.DeadlineExceeded):
		e.Status = "timeout"
	case errors.Is(err, context.Canceled):
		e.Status = "canceled"
	case errors.Is(err, errSessionDenied), errors.Is(err, errQuery), errors.Is(err, errSourceDenied), errors.Is(err, errFilterDenied), errors.Is(err, errDockerDenied), errors.Is(err, errContainerDenied):
		e.Status = "denied"
	default:
		e.Status = "failed"
	}
}

func saveAudit(filename string, entry AuditEntry) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(line, '\n'))
	return errors.Join(writeErr, file.Close())
}

// Recent returns up to 30 operation records for the selected project and
// resource, newest first. The read is bounded even as the audit file grows.
func Recent(filename, project, target string) ([]AuditEntry, error) {
	f, err := os.Open(filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := max(0, info.Size()-(256<<10))
	if _, err := f.Seek(start, 0); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(data, []byte{'\n'})
	if start > 0 {
		lines = lines[1:]
	}
	var entries []AuditEntry
	for i := len(lines) - 1; i >= 0 && len(entries) < 30; i-- {
		var entry AuditEntry
		if json.Unmarshal(lines[i], &entry) == nil && entry.Project == project && entry.Target == target {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}
