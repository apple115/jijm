package app

import (
	"fmt"
)

type observedWorkspaceState struct {
	chatID, sig    string
	repo, worktree string
	found          bool

	dismissed map[string]string
}

func (a *App) syncObservedWorkspace() {
	st := &a.workspace.observed
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		st.chatID, st.sig, st.repo, st.worktree, st.found = "", "", "", "", false
		return
	}
	link := a.remoteChatLinkForHost(a.chatHostID(c))
	if link == nil || link.chatID != c.meta.ID {
		st.chatID, st.sig, st.repo, st.worktree, st.found = "", "", "", "", false
		return
	}
	snap := link.Snapshot()
	sig := fmt.Sprintf("%s|%d|%s|%s", c.meta.ID, snap.ObservedRev, snap.ObservedRepo, snap.ObservedWorktree)
	if st.chatID == c.meta.ID && st.sig == sig {
		return
	}
	st.chatID, st.sig = c.meta.ID, sig
	st.repo, st.worktree = snap.ObservedRepo, snap.ObservedWorktree
	st.found = snap.ObservedRepo != ""
}

func (a *App) observedWorkspaceActive() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return false
	}
	a.syncObservedWorkspace()
	st := &a.workspace.observed
	return st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig
}

func (a *App) chatEffectiveWorkspace(c *chatState) (repo, worktree string) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return "", ""
	}
	if c.meta.ID == a.activeChatID {
		a.syncObservedWorkspace()
	}
	return a.chatEffectiveWorkspaceSnapshot(c)
}

func (a *App) chatEffectiveWorkspaceSnapshot(c *chatState) (repo, worktree string) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return "", ""
	}
	repo, worktree = chatWorkspaceRepoWorktree(c)
	if c.meta.ID == a.activeChatID {
		st := &a.workspace.observed
		if st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig {
			return st.repo, st.worktree
		}
	}
	return repo, worktree
}

func (a *App) dismissObservedWorkspace(c *chatState) bool {
	if c == nil || a.workspace.observed.chatID != c.meta.ID {
		return false
	}
	st := &a.workspace.observed
	if st.dismissed == nil {
		st.dismissed = map[string]string{}
	}
	if st.dismissed[c.meta.ID] == st.sig {
		return false
	}
	st.dismissed[c.meta.ID] = st.sig
	return true
}
