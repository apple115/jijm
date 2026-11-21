// jijm is a Chat-first native MyGo GUI over herdr-core (hc).
//
//	go run .
package main

import (
	"context"
	"log"
	"os"
	"strings"

	"github.com/egoist/mygo"
	updaternative "github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"

	"jijm/internal/app"
	"jijm/internal/hc"
	"jijm/internal/sshlogs"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == sshlogs.MCPCommand {
		if err := sshlogs.RunCommand(context.Background(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}

	mygo.App.SetName("jijm")
	// The native update window. With no update feed in the build it never
	// checks on its own; the sidebar entry explains that instead of opening
	// an empty window.
	mygo.Use(updaternative.Plugin)
	// Preview builds also accept prereleases; stable builds keep to stable
	// releases.
	if strings.Contains(mygo.App.Version(), "-preview") {
		mygo.Updater.SetPrereleases(true)
	}

	ctx, cancel := context.WithCancel(context.Background())
	shell := app.New(hc.FindPath())

	// Register before Run so notification clicks that launch the app also
	// return to the originating chat, project or worker.
	mygo.App.OnNotificationClick(shell.RevealNotification)

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "jijm",
			Width:     1200,
			Height:    800,
			MinWidth:  820,
			MinHeight: 520,
			// The view draws its own top band under the traffic lights: the
			// sidebar runs to the window's top edge and one toolbar spans the
			// chat and inspector columns. Y centers the 14px buttons in the
			// 42 DIP band (14 + 2*14 = 42).
			TitleBarStyle:        mygo.TitleBarHidden,
			TrafficLightPosition: &mygo.Point{X: 8, Y: 14},
			Content:              ui.View(shell.View),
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
