package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/app"
)

func openMainWindow(shell *app.App) {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "jijm",
		Width:     1200,
		Height:    800,
		MinWidth:  820,
		MinHeight: 520,
		// The view draws its own 38 DIP band under the traffic lights: the
		// rail and the page share one strip. X is macOS's standard inset,
		// and Y centers the 14 DIP buttons in that band (14 + 2*12 = 38).
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 8, Y: 12},
		Content:              ui.View(shell.View),
	})
	// A binary started from a shell is not frontmost on macOS until it
	// says so; without this the window paints but keys go elsewhere.
	mygo.App.Focus()
	win.Focus()
	shell.AttachWindow(win)
}
