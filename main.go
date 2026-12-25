//go:build !ios

package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"jijm/internal/app"
	"jijm/internal/hc"
	"jijm/internal/platform"
	"jijm/internal/sshlogs"
)

const previewUpdateManifest = "https://github.com/apple115/jijm-releases/releases/download/app-latest/update-darwin-arm64.json"

func main() {
	if len(os.Args) > 1 && os.Args[1] == sshlogs.MCPCommand {
		if err := sshlogs.RunCommand(context.Background(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}

	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(256 << 20)
	}

	mygo.App.SetName("jijm")

	mygo.Use(updater.Plugin)

	if strings.Contains(mygo.App.Version(), "-preview") {
		mygo.Updater.SetPrereleases(true)
		mygo.Updater.SetSource(platform.UpdateSource{ManifestURL: previewUpdateManifest})
	}

	ctx, cancel := context.WithCancel(context.Background())
	hostBinary := bundledHostBinary()
	shell := app.New(hc.FindPath())
	if hostBinary != "" {
		go func() {
			if err := startBundledHost(ctx, hostBinary); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}()
	}

	mygo.App.OnNotificationClick(shell.RevealNotification)
	platform.RegisterNotificationActions(func(id, action string) {
		mygo.RunOnMain(func() { shell.HandleNotificationAction(id, action) })
	})

	mygo.App.WhenReady(func() {
		shell.StartDesktop(ctx, func() { openMainWindow(shell) })
		shell.WatchUpdates()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		shell.Stop()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func bundledHostBinary() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	resources, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return ""
	}
	path := filepath.Join(resources, "jijm-host.app", "Contents", "MacOS", "jijm-host")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}
