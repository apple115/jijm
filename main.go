// jijm is a Chat-first native MyGo GUI over herdr-core (hc).
//
//	go run .
package main

import (
	"context"
	"log"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/app"
	"jijm/internal/hc"
)

func main() {
	mygo.App.SetName("jijm")

	ctx, cancel := context.WithCancel(context.Background())
	shell := app.New(hc.FindPath())

	// A click on a worker notification focuses that run. Register before
	// Run so a click that launched this process is delivered too.
	mygo.App.OnNotificationClick(func(id string) {
		if runID, ok := strings.CutPrefix(id, "run:"); ok {
			shell.RevealRun(runID)
		}
	})

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "jijm",
			Width:     1200,
			Height:    800,
			MinWidth:  820,
			MinHeight: 520,
			Content:   ui.View(shell.View),
		})
		// A binary started from a shell is not frontmost on macOS until it
		// says so; without this the window paints but keys go elsewhere.
		mygo.App.Focus()
		win.Focus()
		shell.AttachWindow(win)
		shell.Start(ctx)
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		shell.Stop()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
