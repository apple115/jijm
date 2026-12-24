//go:build !ios

package app

import (
	"io"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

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
	terminalLightTheme = terminalPanelTheme(jui.LightAppearance)
	terminalDarkTheme  = terminalPanelTheme(jui.DarkAppearance)
)

type terminalScreen interface {
	Resize(cols, rows int)
	Size() (cols, rows int)

	Text() string
	Done() <-chan struct{}
	Close() error
	View() ui.Element
}

type termScreen struct{ *terminal.Terminal }

func (s termScreen) View() ui.Element { return terminal.View(s.Terminal) }

func terminalOptions(conn io.ReadWriteCloser, observe bool) terminal.Options {
	return terminal.Options{
		Conn:         conn,
		ResizeByConn: observe,
		Scrollback:   2 << 20,
		Theme:        terminalLightTheme,
		DarkTheme:    terminalDarkTheme,
	}
}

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

	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		return nil, err
	}
	return termScreen{term}, nil
}

func (a *App) sendActiveTerminalActionKey(string) {}
func (a *App) toggleActiveTerminalKeyboard()      {}
