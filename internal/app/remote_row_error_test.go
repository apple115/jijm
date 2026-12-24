package app

import (
	"testing"

	"jijm/internal/remote"
)

func TestRemoteRowKeepsTheNoticeErrorMark(t *testing.T) {
	link := &remoteChatLink{}
	if row := link.remoteRow(remote.ChatItem{ID: "n1", Kind: "notice", Text: "magpie API error (429)", IsErr: true}); !row.IsErr {
		t.Fatal("the wire row's error mark was dropped")
	}
	if row := link.remoteRow(remote.ChatItem{ID: "n2", Kind: "notice", Text: "已自动开始新会话"}); row.IsErr {
		t.Fatal("a plain notice became an error row")
	}
}
