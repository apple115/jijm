// jijm is a Chat-first native MyGo GUI over herdr-core (hc).
//
//	go run .
package main

import (
	"context"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/app"
	"jijm/internal/hc"
)

func main() {
	mygo.App.SetName("jijm")

	ctx, cancel := context.WithCancel(context.Background())
	shell := app.New(hc.FindPath())

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "jijm",
			Width:     1200,
			Height:    800,
			MinWidth:  820,
			MinHeight: 520,
			Content:   ui.View(shell.View),
		})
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
