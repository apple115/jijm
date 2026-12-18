package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type appViewState struct {
	chatList      *ui.ListElement[chatListRow, string]
	chatFollowEnd bool
	// sidebarAccent is the base theme's accent, recorded by sidebar() before
	// it wraps the pane in sidebarAppearance. That wrapper remaps Accent to a
	// neutral fill for list selection, so status ink drawn inside the sidebar
	// must read this instead of c.Theme().Accent. UI thread only.
	sidebarAccent style.Color
	// botAvatarThemes is the default robot decoded per palette, keyed by the
	// five colors it was built from, so a light->dark switch builds a second
	// source instead of reusing the first (bot_avatar_default.go). UI thread
	// only.
	botAvatarThemes map[string]ui.ImageSource
	// chatTurnMarks are the turn markers on the active transcript's scroll
	// bar, and chatMarkHover the preview of the one the pointer is on.
	// UI thread only.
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
