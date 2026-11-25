package app

import (
	"io"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// terminalPanelTheme makes the emulator's surface follow the app's own
// light or dark appearance instead of mygo's default white page.
func terminalPanelTheme(base *ui.Theme) *terminal.Theme {
	th := terminal.LightTheme()
	if base.Dark {
		th = terminal.DarkTheme()
	}
	th.Foreground = base.Text
	th.Background = base.Background
	th.Cursor = base.Accent
	return th
}

var (
	terminalLightTheme = terminalPanelTheme(lightAppearance)
	terminalDarkTheme  = terminalPanelTheme(darkAppearance)
)

// terminalScreen is the emulator the panel shows. *terminal.Terminal
// satisfies it; a test injects a fake so the lifecycle needs no native
// library.
type terminalScreen interface {
	Resize(cols, rows int)
	Size() (cols, rows int)
	// Text is the screen's plain text, used only by the mobile Shell
	// projection; the desktop view keeps using View.
	Text() string
	Done() <-chan struct{}
	Close() error
	View(c *ui.Context) ui.Element
}

// termScreen adapts mygo's terminal to terminalScreen, adding the view
// builder the panel draws.
type termScreen struct{ *terminal.Terminal }

func (s termScreen) View(c *ui.Context) ui.Element { return terminal.View(c, s.Terminal) }

func (s termScreen) NewMirror() (terminalMirror, error) {
	m, err := s.Terminal.NewMirror()
	if err != nil {
		return nil, err
	}
	return m, nil
}

// terminalMirror abstracts *terminal.Mirror so non-UI files do not import
// mygo/plugins/terminal directly.
type terminalMirror interface {
	Frame() (frame []byte, due bool)
	Reset()
	Close()
}

// terminalMirrorer is a terminalScreen whose terminal can be mirrored to
// another terminal: the remote host's shell or run stream.
// The real emulator implements it by embedding *terminal.Terminal; a fake
// screen does not, and a host with only fakes answers attach with unsupported.
type terminalMirrorer interface {
	NewMirror() (terminalMirror, error)
}

// terminalOptions is the one emulator configuration this app builds: the
// inspector's Terminal tab and the person's own terminal page share the
// scrollback and the light/dark theme pair, so the two surfaces never draw the
// same screen in different colours.
func terminalOptions(conn io.ReadWriteCloser, observe bool) terminal.Options {
	return terminal.Options{
		Conn:         conn,
		ResizeByConn: observe,
		Scrollback:   2 << 20,
		Theme:        terminalLightTheme,
		DarkTheme:    terminalDarkTheme,
	}
}

// appTerminalScreen builds one emulator with terminalOptions.
func appTerminalScreen(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
	term, err := terminal.New(terminalOptions(conn, observe))
	if err != nil {
		return nil, err
	}
	return termScreen{term}, nil
}

func newRunTerminalEmulator(conn io.ReadWriteCloser) (terminalScreen, error) {
	return appTerminalScreen(conn, false)
}

func newRemoteTerminalEmulator(conn io.ReadWriteCloser) (terminalScreen, error) {
	// The host's frames carry the size, so the view draws at the size the
	// frames set instead of resizing the run's pty to its own layout.
	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		return nil, err
	}
	return termScreen{term}, nil
}
