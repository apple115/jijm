package app

import (
	"os"

	"github.com/egoist/mygo/ui"
)

type App struct {
	post func(func())
}

func (a *App) View(c *ui.Context) {
	os.Stat("x") // want `uithread: UI thread must not call os.Stat directly`
	a.render(c)
}

func (a *App) render(c *ui.Context) {
	slowLookup() // want `uithread: UI thread must not call blocking:slowLookup directly`
}

//archcheck:blocking
func slowLookup() {}

func drawElement(el ui.Element) {
	_ = el
}

func startFromDrawingFile() {
	go func() {}() // want `uithread: drawing file must not start goroutines`
}

func captureElementFromDrawingFile(el ui.Element) {
	go func() { // want `uithread: drawing file must not start goroutines`
		_ = el // want `uithread: goroutine must not reference ui.Element "el"`
	}()
}
