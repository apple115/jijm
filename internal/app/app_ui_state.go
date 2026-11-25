package app

import "github.com/egoist/mygo/ui"

type appViewState struct {
	machinesList ui.ListState
	chatList     ui.ListState
	// sidebarAccent is the base theme's accent, recorded by sidebar() before
	// it wraps the pane in sidebarAppearance. That wrapper remaps Accent to a
	// neutral fill for list selection, so status ink drawn inside the sidebar
	// must read this instead of c.Theme().Accent. UI thread only.
	sidebarAccent ui.Color
	// botAvatarThemes is the default robot decoded per palette, keyed by the
	// five colors it was built from, so a light->dark switch builds a second
	// source instead of reusing the first (bot_avatar_default.go). UI thread
	// only.
	botAvatarThemes map[string]ui.ImageSource
}

func (s *appViewState) initViewState() {
	s.chatList.FollowAnimation = &ui.Smooth
}

func (s *appViewState) resetChatListView(key func(int) any) {
	s.chatList.Key = key
	s.chatList.FollowEnd = true
	s.chatList.FollowAnimation = &ui.Smooth
}

type chatViewState struct {
	list ui.ListState
}

func (s *chatViewState) initChatViewState() {
	s.list.FollowAnimation = &ui.Smooth
}

func (s *chatViewState) initChatFollowViewState() {
	s.list.FollowEnd = true
	s.list.FollowAnimation = &ui.Smooth
}
