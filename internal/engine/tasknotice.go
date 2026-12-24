package engine

import "strings"

type TaskNotice struct {
	TaskID  string
	ToolID  string
	Output  string
	Raw     string
	Summary string
}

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
