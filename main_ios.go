//go:build ios

package main

import (
	"context"
	"log"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/app"
	"jijm/internal/core"
)

func main() {
	mygo.App.SetName("jijm")

	ctx, cancel := context.WithCancel(context.Background())

	var (
		mu      sync.Mutex
		ready   bool
		pending []string
		shell   *app.App
	)

	// Register before Run so URLs that launch the app (jijm://pair?... or
	// jijm://chat/<id>) are never dropped.
	mygo.App.OnOpenURL(func(raw string) {
		mu.Lock()
		if !ready || shell == nil {
			pending = append(pending, raw)
			mu.Unlock()
			return
		}
		target := shell
		mu.Unlock()
		mygo.RunOnMain(func() { target.HandleMobileURL(raw) })
	})

	mygo.App.OnNotificationClick(func(id string) {
		mu.Lock()
		target := shell
		mu.Unlock()
		if target != nil {
			target.RevealNotification(id)
		}
	})

	mygo.Power.OnSuspend(func() {
		mu.Lock()
		target := shell
		mu.Unlock()
		if target != nil {
			mygo.RunOnMain(func() { target.SetMobileForeground(false) })
		}
	})
	mygo.Power.OnResume(func() {
		mu.Lock()
		target := shell
		mu.Unlock()
		if target != nil {
			mygo.RunOnMain(func() { target.SetMobileForeground(true) })
		}
	})
	mygo.App.OnActivate(func(bool) {
		mu.Lock()
		target := shell
		mu.Unlock()
		if target != nil {
			mygo.RunOnMain(func() { target.SetMobileForeground(true) })
		}
	})

	mygo.App.WhenReady(func() {
		if dir, err := mygo.App.Path(mygo.PathUserData); err == nil && dir != "" {
			core.SetAppDataDir(filepath.Join(dir, "jijm"))
		} else {
			log.Printf("jijm-ios: PathUserData unavailable: %v", err)
		}

		s := app.NewMobile()
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:   "jijm",
			Content: ui.View(s.MobileView),
		})
		s.AttachWindow(win)
		win.Show()
		s.StartMobile(ctx)

		mu.Lock()
		shell = s
		ready = true
		queued := pending
		pending = nil
		mu.Unlock()

		for _, raw := range queued {
			s.HandleMobileURL(raw)
		}
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		mu.Lock()
		target := shell
		mu.Unlock()
		if target != nil {
			target.Stop()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
