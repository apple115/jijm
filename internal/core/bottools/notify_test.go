package bottools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseNotifyArgsRequiresBody(t *testing.T) {
	_, err := ParseNotifyArgs(json.RawMessage(`{"title":"提醒"}`))
	if !errors.Is(err, ErrPolicy) || !strings.Contains(err.Error(), "body") {
		t.Fatalf("err = %v, want policy error naming body", err)
	}
}

func TestParseNotifyArgsNormalizesTitleAndBody(t *testing.T) {
	args, err := ParseNotifyArgs(json.RawMessage(`{"title":"  构建   完成 ","body":"  jijm 0.1.85 已安装  ","url":"jijm://chat/bbbb0001"}`))
	if err != nil {
		t.Fatalf("ParseNotifyArgs: %v", err)
	}
	if args.Title != "构建 完成" {
		t.Fatalf("title = %q", args.Title)
	}
	if args.Body != "jijm 0.1.85 已安装" {
		t.Fatalf("body = %q", args.Body)
	}
	if args.URL != "jijm://chat/bbbb0001" {
		t.Fatalf("url = %q", args.URL)
	}
}

func TestParseNotifyArgsBoundsTitleAndBody(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"title", `{"title":"` + strings.Repeat("长", NotifyTitleMaxRunes+1) + `","body":"x"}`, "title"},
		{"body", `{"body":"` + strings.Repeat("长", NotifyBodyMaxRunes+1) + `"}`, "body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseNotifyArgs(json.RawMessage(tc.raw))
			if !errors.Is(err, ErrPolicy) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want policy error naming %s", err, tc.want)
			}
		})
	}
}

func TestParseNotifyArgsRejectsUnsafeURL(t *testing.T) {
	for _, raw := range []string{
		`{"body":"x","url":"javascript:alert(1)"}`,
		`{"body":"x","url":"file:///etc/passwd"}`,
		`{"body":"x","url":"not a url"}`,
	} {
		if _, err := ParseNotifyArgs(json.RawMessage(raw)); !errors.Is(err, ErrPolicy) {
			t.Fatalf("%s accepted, err = %v", raw, err)
		}
	}
	for _, raw := range []string{
		`{"body":"x","url":"https://example.com/a"}`,
		`{"body":"x","url":"http://example.com"}`,
		`{"body":"x","url":"jijm://chat/bbbb0001"}`,
	} {
		if _, err := ParseNotifyArgs(json.RawMessage(raw)); err != nil {
			t.Fatalf("%s refused: %v", raw, err)
		}
	}
}

func TestParseNotifyArgsAllowsEmptyURLAndTitle(t *testing.T) {
	args, err := ParseNotifyArgs(json.RawMessage(`{"body":"x"}`))
	if err != nil {
		t.Fatalf("ParseNotifyArgs: %v", err)
	}
	if args.Title != "" || args.URL != "" {
		t.Fatalf("args = %+v", args)
	}
}
