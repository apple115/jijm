package app

import "testing"

// TestChatSwitchSavesAndRestoresInspectorPanel switches away from a chat
// whose panel is open on a session tab. The tab must not follow the new
// chat, and returning must restore the saved open state and tab.
func TestChatSwitchSavesAndRestoresInspectorPanel(t *testing.T) {
	a := New("")
	first := a.active()
	second := newChatState("Second conversation", first.meta.ProjectID)
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorTerminal

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open {
		t.Fatal("a new chat inherited the Terminal tab")
	}
	if a.inspector.tab != inspectorGit {
		t.Fatalf("closed panel tab = %d, want Git", a.inspector.tab)
	}
	if !first.panel.remembered || !first.panel.open || first.panel.tab != inspectorTerminal {
		t.Fatalf("leaving chat did not keep its panel: %+v", first.panel)
	}
	if second.panel.remembered || second.panel.open {
		t.Fatalf("new chat's panel = %+v, want an untouched panel", second.panel)
	}

	a.stashActiveMirror()
	if !second.panel.remembered || second.panel.open {
		t.Fatalf("leaving the new chat saved %+v, want a remembered closed panel", second.panel)
	}
	a.loadActiveMirror(first)
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("returning chat restored open=%v tab=%d", a.git.open, a.inspector.tab)
	}
}

// TestNewChatInheritsProjectGitFilesPanel covers the first-entry rule for
// the two project-scoped tabs.
func TestNewChatInheritsProjectGitFilesPanel(t *testing.T) {
	for _, tab := range []inspectorTab{inspectorGit, inspectorFiles} {
		t.Run(map[inspectorTab]string{inspectorGit: "git", inspectorFiles: "files"}[tab], func(t *testing.T) {
			a := New("")
			first := a.active()
			first.meta.ProjectID = "project-a"
			second := newChatState("Second conversation", "project-a")
			a.chats = append(a.chats, second)
			a.git.open, a.inspector.tab = true, tab

			a.stashActiveMirror()
			a.loadActiveMirror(second)
			if !a.git.open || a.inspector.tab != tab {
				t.Fatalf("same-project chat did not inherit the %d panel: open=%v tab=%d",
					tab, a.git.open, a.inspector.tab)
			}
		})
	}
}

// TestNewChatSameProjectKeepsSessionTabsClosed makes sure the inheritance
// is limited to Git and Files.
func TestNewChatSameProjectKeepsSessionTabsClosed(t *testing.T) {
	a := New("")
	first := a.active()
	first.meta.ProjectID = "project-a"
	second := newChatState("Second conversation", "project-a")
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorTerminal

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("a session tab followed the new chat: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
}

// TestNewChatCrossProjectClosesInspectorPanel covers the other half of the
// first-entry rule.
func TestNewChatCrossProjectClosesInspectorPanel(t *testing.T) {
	a := New("")
	first := a.active()
	first.meta.ProjectID = "project-a"
	second := newChatState("Second conversation", "project-b")
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorFiles

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("cross-project chat kept the panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if second.panel.remembered || second.panel.open {
		t.Fatalf("new chat's panel = %+v, want an untouched panel", second.panel)
	}
}
