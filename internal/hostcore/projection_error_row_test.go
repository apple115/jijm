package hostcore

import (
	"testing"

	"jijm/internal/core"
)

func TestProjectedNoticeKeepsItsErrorMark(t *testing.T) {
	row := projectChatItem(core.ChatItem{Kind: core.ChatNotice, Text: "magpie API error (429)", IsErr: true})
	if !row.IsErr {
		t.Fatal("the projection dropped the notice's error mark")
	}
	quiet := projectChatItem(core.ChatItem{Kind: core.ChatNotice, Text: "已自动开始新会话"})
	if quiet.IsErr {
		t.Fatal("a plain notice was projected as an error")
	}
}
