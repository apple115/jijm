package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQuestionAnswerWireAndParsedQuestions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "question.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
  *'"type":"close"'*) exit 0 ;;
  *) printf '{"type":"event","event":%s}\n' "$line" ;;
 esac
 case "$line" in
  *'"type":"question_answer"'*) printf '%s\n' '{"type":"question_request","request_id":5,"tool_name":"AskUserQuestion","questions":[{"header":"Test","question":"Pick one?","multiSelect":false,"options":[{"label":"A","description":"Choose option A"},{"label":"B","description":"Choose option B"}]}]}' ;;
 esac
done
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitMessage(t, s.Events()) // start

	if err := s.AnswerQuestion(5, map[string]string{"Pick one?": "B"}); err != nil {
		t.Fatal(err)
	}
	var answer command
	if err := json.Unmarshal(waitMessage(t, s.Events()).Event, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Type != "question_answer" || answer.RequestID != 5 {
		t.Fatalf("answer %+v", answer)
	}
	if got := answer.Answers["Pick one?"]; got != "B" {
		t.Fatalf("answers %+v", answer.Answers)
	}
	if answer.Behavior != "" {
		t.Fatalf("question answer carried a permission behavior: %+v", answer)
	}

	request := waitMessage(t, s.Events())
	if request.Type != "question_request" || request.RequestID != 5 || request.ToolName != "AskUserQuestion" {
		t.Fatalf("request %+v", request)
	}
	if len(request.Questions) != 1 {
		t.Fatalf("questions %+v", request.Questions)
	}
	q := request.Questions[0]
	if q.Header != "Test" || q.Question != "Pick one?" || q.MultiSelect {
		t.Fatalf("question %+v", q)
	}
	if len(q.Options) != 2 || q.Options[0].Label != "A" || q.Options[0].Description != "Choose option A" ||
		q.Options[1].Label != "B" {
		t.Fatalf("options %+v", q.Options)
	}
}
