package engine

import (
	"encoding/json"
	"testing"
)

// The fixture is a verbatim notification from a Claude Code session: a
// background command that finished. Parse and translate it through the same
// path a chat's stream takes.
const taskNotificationFixture = `<task-notification>
<task-id>b81x3gxp3</task-id>
<tool-use-id>call_00_tmx3kea3op5gdo9hs8qg4894</tool-use-id>
<output-file>/private/tmp/claude-501/-Users-apple115-Develop-jijm/e44aed30-4176-4eda-bab1-5a79461778ab/tasks/b81x3gxp3.output</output-file>
<status>completed</status>
<summary>Background command "go build ./internal/remote" completed (exit code 0)</summary>
</task-notification>`

func TestParseTaskNotification(t *testing.T) {
	note, ok := ParseTaskNotification("noise before " + taskNotificationFixture + " noise after")
	if !ok {
		t.Fatal("the notification did not parse")
	}
	if note.TaskID != "b81x3gxp3" || note.ToolID != "call_00_tmx3kea3op5gdo9hs8qg4894" {
		t.Fatalf("ids = %+v", note)
	}
	if note.Output != "/private/tmp/claude-501/-Users-apple115-Develop-jijm/e44aed30-4176-4eda-bab1-5a79461778ab/tasks/b81x3gxp3.output" {
		t.Fatalf("output = %q", note.Output)
	}
	if note.Status() != Completed {
		t.Fatalf("status = %v", note.Status())
	}
	if note.Summary != `Background command "go build ./internal/remote" completed (exit code 0)` {
		t.Fatalf("summary = %q", note.Summary)
	}
}

func TestParseTaskNotificationRejectsOtherUserText(t *testing.T) {
	for _, text := range []string{
		"hello",
		"<system-reminder>noise</system-reminder>",
		"<task-notification><summary>Goal check-in: background work still running</summary></task-notification>",
	} {
		if _, ok := ParseTaskNotification(text); ok {
			t.Fatalf("%q parsed as a task notification", text)
		}
	}
}

func TestTaskNotificationStatusIsOneLifecycle(t *testing.T) {
	cases := map[string]Status{
		"completed": Completed,
		"failed":    Failed,
		"stopped":   Canceled,
		"killed":    Canceled,
	}
	for raw, want := range cases {
		if got := (TaskNotice{Raw: raw}).Status(); got != want {
			t.Fatalf("%s = %v, want %v", raw, got, want)
		}
	}
}

func TestTranslatorTurnsTaskNotificationIntoNoTranscriptText(t *testing.T) {
	translator := &claudeTranslator{current: map[string]string{}}
	frame, err := json.Marshal(map[string]any{
		"type": "user",
		"uuid": "task-frame",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": taskNotificationFixture}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := translator.event(frame)
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	got := events[0]
	if got.Kind != TaskUpdate || got.TaskID != "b81x3gxp3" {
		t.Fatalf("task update = %+v", got)
	}
	if got.ToolID != "call_00_tmx3kea3op5gdo9hs8qg4894" || got.Status != Completed {
		t.Fatalf("task update link = %+v", got)
	}
	if got.Text == "" || got.Text == taskNotificationFixture {
		t.Fatalf("summary = %q", got.Text)
	}
}
