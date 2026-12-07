package app

import (
	"reflect"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
)

// The switcher marks a project with a blue dot while any of its chats holds
// an unread reply or a blocked worker, and leaves the other projects quiet.
func TestProjectPickerDotMarksProjectsNeedingReading(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchPickerHoverFixture(t)
	tt.Advance(240 * time.Millisecond)
	chat := a.active()

	if _, ok := tt.Find("project picker heading"); ok {
		t.Fatalf("the picker still draws its heading: %q", tt.Texts())
	}
	if _, ok := tt.Find("manage projects"); ok {
		t.Fatalf("the picker still draws the project manager row: %q", tt.Texts())
	}

	slot := requireSidebarRect(t, tt, "project reading status p1")
	quiet := tt.Image().RGBAAt(int(slot.X+slot.W/2), int(slot.Y+slot.H/2))

	a.setChatUnread(chat.meta.ID, true)
	tt.Frame()
	slot = requireSidebarRect(t, tt, "project reading status p1")
	unread := tt.Image().RGBAAt(int(slot.X+slot.W/2), int(slot.Y+slot.H/2))
	if !sidebarSameColor(unread, s.Hex("#2D5B8E")) {
		t.Fatalf("unread project dot = %v, want the unread blue %v", unread, s.Hex("#2D5B8E"))
	}
	if unread == quiet {
		t.Fatal("the project dot did not change when its chat became unread")
	}
	other := requireSidebarRect(t, tt, "project reading status p2")
	otherPx := tt.Image().RGBAAt(int(other.X+other.W/2), int(other.Y+other.H/2))
	if sidebarSameColor(otherPx, s.Hex("#2D5B8E")) {
		t.Fatalf("the read project %q lit its dot too", "p2")
	}

	a.setChatUnread(chat.meta.ID, false)
	a.runs = append(a.runs, Run{ID: "run-blocked", ChatID: chat.meta.ID,
		Project: "p1", State: "live", Status: "blocked"})
	tt.Frame()
	blocked := tt.Image().RGBAAt(int(slot.X+slot.W/2), int(slot.Y+slot.H/2))
	if !sidebarSameColor(blocked, s.Hex("#2D5B8E")) {
		t.Fatalf("blocked project dot = %v, want the unread blue %v", blocked, s.Hex("#2D5B8E"))
	}
	waitSettings()
}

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
		{"", [][]string{{"p1", first.meta.ID}, {"p2", second.meta.ID}, {"p3"}, {"", legacy.meta.ID, missing.meta.ID}}},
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
