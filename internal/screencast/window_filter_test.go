package screencast

import "testing"

func TestSelectWindowCandidatesOnlyReturnsDisplayableWindows(t *testing.T) {
	candidates := []windowCandidate{
		{ID: 1, Title: " ", Owner: "Safari", Width: 900, Height: 600},
		{ID: 2, Title: "New Issue", Owner: "Safari", Width: 120, Height: 80},
		{ID: 3, Title: "Accessibility", Owner: "CursorUIViewService", Width: 900, Height: 600},
		{ID: 4, Title: "Universal Control", Owner: "Universal Control", Width: 900, Height: 600},
		{ID: 5, Title: "Widgets", Owner: "ThemeWidgetControlViewService", Width: 900, Height: 600},
		{ID: 6, Title: "Save", Owner: "Open and Save Panel Service", Width: 900, Height: 600},
		{ID: 7, Title: "Screen", Owner: "System Settings", Width: 900, Height: 600},
		{ID: 7, Title: "Screen duplicate", Owner: "System Settings", Width: 900, Height: 600},
		{ID: 8, Title: "Window Two", Owner: "Xcode", Width: 1024, Height: 768},
	}

	got := selectWindowCandidates(candidates, 8)
	if len(got) != 2 {
		t.Fatalf("got %d candidates, want 2: %+v", len(got), got)
	}
	if got[0].ID != 7 || got[1].ID != 8 {
		t.Fatalf("wrong candidates: %+v", got)
	}
}

func TestSelectWindowCandidatesHonorsLimit(t *testing.T) {
	candidates := []windowCandidate{
		{ID: 1, Title: "One", Owner: "Safari", Width: 900, Height: 600},
		{ID: 2, Title: "Two", Owner: "Safari", Width: 900, Height: 600},
		{ID: 3, Title: "Three", Owner: "Safari", Width: 900, Height: 600},
	}
	got := selectWindowCandidates(candidates, 2)
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestWindowsWithPreviewOnlyReturnsRenderableWindows(t *testing.T) {
	windows := []Window{
		{ID: 1, Title: "No preview"},
		{ID: 2, Title: "Empty preview", Preview: []byte{}},
		{ID: 3, Title: "Visible", Preview: []byte{0x89, 0x50, 0x4e, 0x47}},
	}

	got := windowsWithPreview(windows)
	if len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("got %+v, want only window 3", got)
	}
}
