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
		// The whiteboard draws its own 56 DIP top bar to the window's top
		// edge. X matches the bar's 20 DIP side inset; Y centers the 14 DIP
		// native buttons in that bar (21 + 14/2 = 28).
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 20, Y: 21},
		Content:              ui.View(shell.View),
	})
	// A binary started from a shell is not frontmost on macOS until it
	// says so; without this the window paints but keys go elsewhere.
	mygo.App.Focus()
	win.Focus()
	shell.AttachWindow(win)
}
