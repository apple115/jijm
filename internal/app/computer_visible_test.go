package app

import (
	"slices"
	"testing"

	"jijm/internal/computer"
)

// jijmPickerWindows is the shape CGWindowListCopyWindowInfo returns for jijm
// itself: one real window and nine off-screen, untitled helpers, with the
// strips the window server reports twice.
func jijmPickerWindows() []computer.Window {
	return []computer.Window{
		{ID: 124327, PID: 4000, Owner: "jijm", Name: "jijm", X: 0, Y: 30, W: 2560, H: 1410, OnScreen: true},
		{ID: 124328, PID: 4000, Owner: "jijm", X: 545, Y: 701, W: 1470, H: 33},
		{ID: 124329, PID: 4000, Owner: "jijm", X: 545, Y: 701, W: 1470, H: 33}, // duplicate strip
		{ID: 124330, PID: 4000, Owner: "jijm", X: 545, Y: 60, W: 1470, H: 33},
		{ID: 124331, PID: 4000, Owner: "jijm", X: 545, Y: 60, W: 1470, H: 33}, // duplicate strip
		{ID: 124332, PID: 4000, Owner: "jijm", X: 0, Y: 0, W: 2560, H: 30},
		{ID: 124333, PID: 4000, Owner: "jijm", X: 0, Y: 0, W: 2560, H: 30}, // duplicate menu-bar strip
		{ID: 124334, PID: 4000, Owner: "jijm", X: 0, Y: 1410, W: 2560, H: 30},
		{ID: 124335, PID: 4000, Owner: "jijm", X: 0, Y: 1410, W: 2560, H: 30}, // duplicate menu-bar strip
		{ID: 124336, PID: 4000, Owner: "jijm", X: 1000, Y: 900, W: 500, H: 500},
	}
}

func TestComputerVisibleWindows(t *testing.T) {
	emacs := computer.Window{ID: 9001, PID: 777, Owner: "Emacs", Name: "scratch", X: 100, Y: 50, W: 1000, H: 700}
	cursor := computer.Window{ID: 9100, PID: 888, Owner: "CursorUIViewService",
		X: 0, Y: 0, W: 64, H: 64}
	terminal := computer.Window{ID: 7, PID: 7, Owner: "Terminal", Name: "shell", X: 40, Y: 40, W: 800, H: 600, OnScreen: true}
	terminalDuplicate := terminal
	terminalDuplicate.ID = 9

	tests := []struct {
		name    string
		windows []computer.Window
		want    []uint32
	}{
		{
			name:    "jijm helpers are dropped",
			windows: jijmPickerWindows(),
			want:    []uint32{124327},
		},
		{
			name:    "off-screen named window is kept",
			windows: append(slices.Clone(jijmPickerWindows()), emacs),
			want:    []uint32{124327, 9001},
		},
		{
			name:    "64x64 CursorUIViewService helper is dropped",
			windows: append(slices.Clone(jijmPickerWindows()), cursor),
			want:    []uint32{124327},
		},
		{
			name:    "duplicate records and strips collapse",
			windows: append([]computer.Window{terminal, terminalDuplicate}, jijmPickerWindows()...),
			want:    []uint32{124327, 7},
		},
		{
			name: "on-screen first then owner name and newest id",
			windows: []computer.Window{
				{ID: 5, PID: 2, Owner: "Emacs", Name: "scratch", W: 800, H: 600, OnScreen: true},
				{ID: 6, PID: 2, Owner: "Emacs", Name: "scratch", W: 801, H: 600, OnScreen: true},
				{ID: 7, PID: 3, Owner: "jijm", Name: "jijm", W: 800, H: 600, OnScreen: true},
				{ID: 8, PID: 2, Owner: "Emacs", Name: "scratch", W: 802, H: 600},
			},
			want: []uint32{6, 5, 7, 8},
		},
		{
			name:    "no windows",
			windows: nil,
			want:    nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			visible := computerVisibleWindows(tc.windows)
			ids := make([]uint32, len(visible))
			for i, window := range visible {
				ids[i] = window.ID
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("visible ids = %v, want %v", ids, tc.want)
			}
		})
	}
}
