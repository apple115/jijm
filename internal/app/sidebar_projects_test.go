package app

import (
	"reflect"
	"testing"
)

func TestSidebarProjectGroupsKeepSavedOwnershipAndMissingProjects(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/app"},
		{ID: "p2", Name: "Work", Machine: "workspace", Path: "/srv/work"},
		{ID: "p3", Name: "Empty", Path: "/code/empty"}}
	first := newChatState("review", "p1")
	second := newChatState("release", "p2")
	legacy := newChatState("legacy", "")
	missing := newChatState("retained", "missing")
	// Group chats are ordered recent-first, so pin the timestamps the
	// expectation below uses instead of relying on when the test ran.
	legacy.meta.Updated, missing.meta.Updated = 2_000, 1_000
	// The document order is deliberately interleaved. Neither title nor active
	// project may be used to infer ownership.
	a.chats = []*chatState{second, legacy, first, missing}
	before := a.ChatMetas()
	for _, sample := range []struct {
		query string
		want  [][]string
	}{
		// The General group leads the list, ahead of every project.
		{"", [][]string{{"", legacy.meta.ID, missing.meta.ID}, {"p1", first.meta.ID}, {"p2", second.meta.ID}, {"p3"}}},
		{"review", [][]string{{"p1", first.meta.ID}}},
		{"Work", [][]string{{"p2", second.meta.ID}}},
		{"workspace release", [][]string{{"p2", second.meta.ID}}},
		{"/code/empty", [][]string{{"p3"}}},
		{"retained", [][]string{{"", missing.meta.ID}}},
		{"unmatched", nil},
	} {
		a.sidebarFilter = sample.query
		var got [][]string
		for _, group := range a.sidebarProjectGroups() {
			row := []string{group.project.ID}
			for _, chat := range group.chats {
				row = append(row, chat.meta.ID)
			}
			got = append(got, row)
		}
		if !reflect.DeepEqual(got, sample.want) {
			t.Fatalf("filter %q: groups=%v want=%v", sample.query, got, sample.want)
		}
	}
	a.projects, a.sidebarFilter = nil, ""
	for _, loaded := range []bool{false, true} {
		a.projectsLoaded = loaded
		groups := a.sidebarProjectGroups()
		shown := make(map[*chatState]bool, len(groups[0].chats))
		for _, chat := range groups[0].chats {
			shown[chat] = true
		}
		if len(groups) != 1 || groups[0].project.ID != "" || len(shown) != len(a.chats) {
			t.Fatalf("loaded=%v: unavailable projects hid chats: %+v", loaded, groups)
		}
		for _, chat := range a.chats {
			if !shown[chat] {
				t.Fatalf("loaded=%v: unavailable projects hid chat %q", loaded, chat.meta.Title)
			}
		}
	}
	if !reflect.DeepEqual(a.ChatMetas(), before) {
		t.Fatal("rendering or filtering changed saved ownership")
	}
}
