package app

import (
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var sharedElement = ui.Text("shared")
var nestedElement = ui.Text("nested")

func badWindowGoroutine(win *mygo.Window) {
	go func() {
		win.Focus() // want `uithread: goroutine must not call mygo.Window.Focus directly`
	}()
}

func badConstructGoroutine() {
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

func touchShared() {
	_ = sharedElement // want `uithread: goroutine must not reference ui.Element "sharedElement"`
}

func startNamed() {
	go touchShared()
}

func (a *App) touchShared() {
	_ = sharedElement // want `uithread: goroutine must not reference ui.Element "sharedElement"`
}

func startMethod() {
	var a App
	go a.touchShared()
}

func outer() { inner() }

func inner() {
	_ = nestedElement // want `uithread: goroutine must not reference ui.Element "nestedElement"`
}

func startNested() {
	go outer()
}

func goodNamed(win *mygo.Window) {
	win.Update(func() {
		_ = ui.Text("ok")
	})
}

func startGoodNamed(win *mygo.Window) {
	go goodNamed(win)
}

func (a *App) startDesktop(win *mygo.Window) {
	post := mygo.RunOnMain
	if a.post != nil {
		post = a.post
	}
	go func() {
		post(func() {
			win.Focus()
			_ = ui.Text("ok")
		})
	}()
}

var drawLater = func(fn func()) { fn() }

func (a *App) startNonMarshal(win *mygo.Window) {
	run := drawLater
	go func() {
		run(func() {
			win.Focus() // want `uithread: goroutine must not call mygo.Window.Focus directly`
		})
	}()
}

func (a *App) pathUpdate(win *mygo.Window) {
	win.Update(func() {
		os.ReadFile("z") // want `uithread: UI thread must not call os.ReadFile directly`
	})
}

func offTheUIThread() {
	os.Stat("y")
}
