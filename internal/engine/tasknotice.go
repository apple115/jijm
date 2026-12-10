package engine

import "strings"

// A background task — a bash command, a monitor stream or a background
// subagent — reports its own lifecycle by injecting a user frame into the
// session:
//
//	<task-notification>
//	<task-id>b81x3gxp3</task-id>
//	<tool-use-id>call_00_…</tool-use-id>
//	<output-file>…/tasks/b81x3gxp3.output</output-file>
//	<status>completed</status>
//	<summary>Background command "go test ./…" completed (exit code 0)</summary>
//	</task-notification>
//
// The frame is not a message from the person, so it never becomes transcript
// text; it is parsed here, at the engine boundary, and handed on as a typed
// TaskUpdate. A monitor's per-event notices carry no task id; they are dropped
// rather than guessed at.
// TaskNotice is one parsed background-task notification.
type TaskNotice struct {
	TaskID  string
	ToolID  string
	Output  string
	Raw     string
	Summary string
}

// parseTaskNotification reads one task notification out of a user text block.
// It returns false for every other user text, which the caller drops.
// ParseTaskNotification reads one task notification out of a user text
// block. Both the engine translator and the desktop shell parse through it,
// so the format lives in exactly one place.
func ParseTaskNotification(text string) (TaskNotice, bool) {
	body, ok := between(text, "<task-notification>", "</task-notification>")
	if !ok {
		return TaskNotice{}, false
	}
	note := TaskNotice{
		TaskID:  tag(body, "task-id"),
		ToolID:  tag(body, "tool-use-id"),
		Output:  tag(body, "output-file"),
		Raw:     strings.TrimSpace(tag(body, "status")),
		Summary: strings.TrimSpace(tag(body, "summary")),
	}
	if note.TaskID == "" || note.Raw == "" {
		return TaskNotice{}, false
	}
	return note, true
}

// status maps the engine's words onto the one lifecycle every activity
// shares. "stopped" means the previous session ended before the task did and
// "killed" means it was ended on purpose; both are cancellations, not
// completions, and neither may leave an activity reading as running.
// Status is the one lifecycle every activity shares.
func (n TaskNotice) Status() Status {
	switch strings.ToLower(n.Raw) {
	case "completed", "success":
		return Completed
	case "failed", "error":
		return Failed
	case "stopped", "killed", "cancelled", "canceled":
		return Canceled
	default:
		return Completed
	}
}

func between(s, open, close string) (string, bool) {
	i := strings.Index(s, open)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

func tag(body, name string) string {
	v, ok := between(body, "<"+name+">", "</"+name+">")
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}
