package app

import (
	"fmt"
)

// observedWorkspaceState is the working checkout the active chat's agent
// most recently wrote in, as decided by the host that owns the files and
// projected on the chat snapshot (see hostcore's workspace_observed.go).
// It is display-only: the chat's saved workspace keeps deciding the
// engine's cwd, while the composer chip and Git panel follow the worktree
// the agent moved into on its own -- identically for a chat on the
// embedded local host and on a remote jijm-host, because every chat runs
// on a host and the link snapshot is the one projection UI reads.
type observedWorkspaceState struct {
	chatID, sig    string
	repo, worktree string
	found          bool
	// dismissed remembers the observed revision a person manually chose
	// a workspace over, so an explicit pick wins until the agent writes
	// in a new revision.
	dismissed map[string]string
}

// syncObservedWorkspace refreshes the active chat's observed checkout
// from its host link's latest snapshot when it changed.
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

// observedWorkspaceActive reports whether the active chat is currently
// showing a checkout observed from its agent's writes.
func (a *App) observedWorkspaceActive() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return false
	}
	a.syncObservedWorkspace()
	st := &a.workspace.observed
	return st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig
}

// chatEffectiveWorkspace is the workspace the chat surfaces should show:
// the host-observed worktree while it is the agent's latest, otherwise
// the workspace saved on the chat row. One rule for every host.
func (a *App) chatEffectiveWorkspace(c *chatState) (repo, worktree string) {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return "", ""
	}
	repo, worktree = chatWorkspaceRepoWorktree(c)
	if c.meta.ID == a.activeChatID {
		a.syncObservedWorkspace()
		st := &a.workspace.observed
		if st.chatID == c.meta.ID && st.found && st.repo != "" && st.dismissed[c.meta.ID] != st.sig {
			return st.repo, st.worktree
		}
	}
	return repo, worktree
}

// dismissObservedWorkspace gives a manual workspace pick priority over the
// latest observed checkout until the agent produces a newer observed
// revision.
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
