package app

import (
	"context"
	"time"

	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type (
	mobileConfig      = mobilehost.Config
	mobileRelayConfig = mobilehost.RelayConfig
	mobileServerAPI   = mobilehost.Server
	mobileRelayAPI    = mobilehost.Relay
	MobileState       = mobilehost.State
	MobileDeviceState = mobilehost.DeviceState
)

var (
	errMobilePortLocked       = mobilehost.ErrPortLocked
	errMobilePortRange        = mobilehost.ErrPortRange
	errMobileRelayURLRequired = mobilehost.ErrRelayURLNeeded
	errMobileRelayHTTPS       = mobilehost.ErrRelayHTTPS
)

var newMobileServer = func(cfg remote.Config, backend remote.Backend, post func(func())) mobileServerAPI {
	return remote.New(cfg, backend, post)
}

var newMobileRelay = func(cfg remote.RelayConfig, logf func(string, ...any)) mobileRelayAPI {
	return remote.NewRelay(cfg, logf)
}

var mobileRestoreDelays = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second, 30 * time.Second}

func (a *App) loadMobileConfig() { a.mobileHost.LoadConfig() }

func (a *App) saveMobileConfig() error { return a.mobileHost.SaveConfig() }

func (a *App) saveMobileConfigAsync() { a.mobileHost.SaveConfigAsync() }

func (a *App) flushMobileConfig(ctx context.Context) error { return a.mobileHost.FlushConfig(ctx) }

func (a *App) mobileState() MobileState { return a.mobileHost.State() }

func validateMobilePort(port int) error { return mobilehost.ValidatePort(port) }

func newMobileHost(a *App) *mobilehost.Host {
	return mobilehost.NewHost(mobilehost.Deps{
		Path: mobilePath,
		Backend: func() remote.Backend {
			return a
		},
		Post: func(fn func()) { a.submit(fn) },
		RunOnUI: func(fn func()) {
			a.runOnUI(fn)
		},
		Notice: func(text string, isError bool) { a.notify(text, isError) },
		Invalidate: func() {
			if a.win != nil {
				a.win.Invalidate()
			}
		},
		AfterStart: a.refreshMobilePairing,
		Identity: func() (string, string, string) {
			if a.localDocs == nil {
				return "", "", ""
			}
			return a.localDocs.WorkspaceID(), a.localDocs.DeviceID(), localDocsHostKind()
		},
		Version: a.runningVersion,
		NewServer: func(cfg remote.Config, backend remote.Backend, post func(func())) mobilehost.Server {
			if a.win != nil {
				a.desktopPublish.Store(nil)
				cfg.PublishSource = func() remote.PublishSource {
					if view := a.desktopPublish.Load(); view != nil {
						return view
					}
					return nil
				}
				cfg.OnPublishInterest = func() { a.submit(a.captureMobilePublish) }
			}
			return newMobileServer(cfg, backend, post)
		},
		NewRelay: func(cfg remote.RelayConfig, logf func(string, ...any)) mobilehost.Relay {
			return newMobileRelay(cfg, logf)
		},
		RestoreDelays: func() []time.Duration { return mobileRestoreDelays },
		Logf:          func(format string, args ...any) { mobileLog().Printf(format, args...) },
	})
}
