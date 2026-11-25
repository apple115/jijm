package app

import (
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func badGoroutines(win *mygo.Window, el ui.Element) {
	go func() {
		win.Focus() // want `uithread: goroutine must not call mygo.Window.Focus directly`
	}()
	go func() {
		_ = el // want `uithread: goroutine must not reference ui.Element "el"`
	}()
	go func() {
		_ = ui.Text("hi") // want `uithread: goroutine must not construct or use ui.Element`
	}()
}

func goodGoroutine(win *mygo.Window) {
	go func() {
		data := "plain data"
		win.Update(func() {
			_ = ui.Text(data)
			win.Focus()
		})
	}()
}

type App struct{}

func (a *App) View(c *ui.Context) {
	os.Stat("x") // want `uithread: UI thread must not call os.Stat directly`
	a.render(c)
}

func offTheUIThread() {
	os.Stat("y")
}

func (a *App) pathUpdate(win *mygo.Window) {
	win.Update(func() {
		os.ReadFile("z") // want `uithread: UI thread must not call os.ReadFile directly`
	})
}

//archcheck:blocking
func slowLookup() {}

func (a *App) render(c *ui.Context) {
	slowLookup() // want `uithread: UI thread must not call blocking:slowLookup directly`
}
