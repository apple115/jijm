package app

import (
	"testing"

	"jijm/internal/chatengine"
)

func TestSDKErrorTextNamesTheChatEngine(t *testing.T) {
	for _, tt := range []struct {
		engine  chatengine.ID
		subtype string
		want    string
	}{
		{chatengine.Codex, "interrupted", "Codex 错误：interrupted"},
		{chatengine.Agy, "interrupted", "agy 错误：interrupted"},
		{chatengine.Claude, "interrupted", "Claude 错误：interrupted"},
		{"", "error_during_execution", "Claude 错误：error_during_execution"},
	} {
		if got := sdkErrorText(tt.engine, tt.subtype, "", nil); got != tt.want {
			t.Errorf("sdkErrorText(%q, %q) = %q, want %q", tt.engine, tt.subtype, got, tt.want)
		}
	}
}
