package app

import (
	"testing"
)

// TestTerminalOptionsMatchTheInspector is F6: the page's emulator is built
// with the same scrollback and the same light/dark theme as the inspector's,
// through one shared constructor.
func TestTerminalOptionsMatchTheInspector(t *testing.T) {
	opts := terminalOptions(nil, false)
	if opts.Scrollback != 2<<20 {
		t.Fatalf("scrollback = %d, want the inspector's 2 MiB", opts.Scrollback)
	}
	if opts.Theme != terminalLightTheme || opts.DarkTheme != terminalDarkTheme {
		t.Fatalf("themes = %v / %v, want the inspector's pair", opts.Theme, opts.DarkTheme)
	}

	// The page's production path starts an emulator with those options.
	screen, err := appTerminalScreen(nil, false)
	if err != nil {
		t.Fatalf("the page's emulator did not start: %v", err)
	}
	t.Cleanup(func() { _ = screen.Close() })
	if screen == nil {
		t.Fatal("the shared constructor returned no screen")
	}
}
