package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type appViewState struct {
	chatList      *ui.ListElement[chatListRow, string]
	chatFollowEnd bool

	sidebarAccent style.Color

	botAvatarThemes map[string]ui.ImageSource

	chatTurnMarks       []chatTurnMark
	chatMarkHover       bool
	chatMarkHoverChat   string
	chatMarkHoverText   string
	chatMarkHoverAnchor ui.Rect
}

func (s *appViewState) initViewState() {
	s.chatFollowEnd = true
}

func (s *appViewState) resetChatListView(key func(int) any) {
	s.chatFollowEnd = true
}

type chatViewState struct {
	FollowEnd bool
}

func (s *chatViewState) initChatViewState() {
}

func (s *chatViewState) initChatFollowViewState() {
	s.FollowEnd = true
}
