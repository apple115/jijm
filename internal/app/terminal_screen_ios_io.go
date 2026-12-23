//go:build ios

package app

import (
	"io"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"jijm/internal/iosnative/iosterm"
)

func startIOSTermPump(conn io.ReadWriteCloser, view iosterm.TermView, onEOF func()) {
	go func() {
		defer onEOF()
		buf := make([]byte, 16<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				mygo.RunOnMain(func() {
					view.Feed(chunk)
				})
			}
			if err != nil {
				return
			}
		}
	}()
}

func writeIOSTermInput(conn io.ReadWriteCloser, data []byte) {
	if len(data) == 0 || conn == nil {
		return
	}
	go func() {
		_, _ = conn.Write(data)
	}()
}

func startFallbackTermPump(conn io.ReadWriteCloser, mu *sync.Mutex, buf *strings.Builder, onUpdate func(), onEOF func()) {
	go func() {
		defer onEOF()
		tmp := make([]byte, 8<<10)
		for {
			n, err := conn.Read(tmp)
			if n > 0 {
				mu.Lock()
				if buf.Len() > 200<<10 {
					text := buf.String()
					buf.Reset()
					buf.WriteString(text[len(text)/2:])
				}
				buf.Write(tmp[:n])
				mu.Unlock()
				mygo.RunOnMain(onUpdate)
			}
			if err != nil {
				return
			}
		}
	}()
}

func (a *App) sendActiveTerminalActionKey(key string) {
	if ts, ok := a.chatTerminalDock().screen.(*iosTermScreen); ok && ts != nil {
		ts.view.SendActionKey(key)
	}
}

// toggleActiveTerminalKeyboard shows the software keyboard when the
// active terminal does not hold first responder and hides it when it
// does, so the accessory Keyboard button can also dismiss the keyboard
// (tapping the terminal itself focuses it natively, unseen by Go).
func (a *App) toggleActiveTerminalKeyboard() {
	if ts, ok := a.chatTerminalDock().screen.(*iosTermScreen); ok && ts != nil {
		ts.view.ToggleFocus()
	}
}
