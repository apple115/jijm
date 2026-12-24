package app

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

type previewTunnelOpener interface {
	openTunnel(ctx context.Context, hostID, host string, port int) (remote.StreamConn, error)
}

type previewProxyCaller interface {
	Call(ctx context.Context, method string, params, result any) error
	Caps() host.Caps
}

func (a *App) openRemotePreview(hostID, hostName, rawURL string, target previewTarget) {
	var caller previewProxyCaller
	if link := a.remoteChatLinkForHost(hostID); link != nil {
		caller = link
	}
	var opener previewTunnelOpener
	if mgr := a.remoteHosts; mgr != nil {
		opener = mgr
	}
	a.openRemotePreviewWithProxy(caller, opener, hostID, hostName, rawURL, target)
}

func (a *App) openRemotePreviewWith(opener previewTunnelOpener, hostID, hostName, rawURL string, target previewTarget) {
	a.openRemotePreviewWithProxy(nil, opener, hostID, hostName, rawURL, target)
}

func (a *App) openRemotePreviewWithProxy(caller previewProxyCaller, opener previewTunnelOpener, hostID, hostName, rawURL string, target previewTarget) {
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		// A direct host can serve the app from this client's own loopback, so the
		// page keeps a secure origin. The host-side proxy is the fallback (and the
		// only path for a relay-only host).
		if previewMirrorReady(caller, opener, a.remoteHosts != nil && a.remoteHosts.hostTunnelDirect(hostID)) {
			if tun, err := a.acquirePreviewTunnel(ctx, opener, hostID, hostName, target); err == nil {
				if local := previewURLWithOrigin(rawURL, tun.origin); local != "" {
					a.openPreviewTarget(local)
					return
				}
			}
		}
		if caller != nil && caller.Caps().HasPreviewProxy() {
			openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			var res remote.PreviewOpenResult
			err := caller.Call(openCtx, "preview.open", remote.PreviewOpenParams{Host: target.host, Port: target.port}, &res)
			cancel()
			if err != nil {
				a.submit(func() { a.notify("无法通过 "+hostName+" 打开预览："+err.Error(), true) })
				return
			}
			local := previewURLWithOrigin(rawURL, res.URL)
			if local == "" {
				a.submit(func() { a.notify("无法通过 "+hostName+" 打开预览：无效的预览地址", true) })
				return
			}
			a.openPreviewTarget(local)
			return
		}
		tun, err := a.acquirePreviewTunnel(ctx, opener, hostID, hostName, target)
		if err != nil {
			a.submit(func() { a.notify("无法打开远程预览："+err.Error(), true) })
			return
		}
		local := previewURLWithOrigin(rawURL, tun.origin)
		if local == "" {
			return
		}
		a.openPreviewTarget(local)
	}()
}

// openPreviewTarget shows a resolved preview URL: on mobile inside the
// chat's link sheet (the composer stays below it), on desktop in the
// system browser as before. Runs off the UI thread; mobile defers to it.
func (a *App) openPreviewTarget(local string) {
	if a.mobileMode {
		a.submit(func() {
			if !a.openMobileLink(local) {
				_ = openLocalPath(local)
			}
		})
		return
	}
	_ = openLocalPath(local)
}

// previewMirrorReady reports whether the app can be served from this client's
// loopback: the host has to accept tunnels and be reachable without the relay.
func previewMirrorReady(caller previewProxyCaller, opener previewTunnelOpener, direct bool) bool {
	if opener == nil || !direct {
		return false
	}
	return caller == nil || caller.Caps().HasTunnel()
}

func previewURLWithOrigin(rawURL, originURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	origin, err := url.Parse(originURL)
	if err != nil || origin.Scheme == "" || origin.Host == "" {
		return ""
	}
	u.Scheme = origin.Scheme
	u.Host = origin.Host
	return u.String()
}

type previewTunnel struct {
	hostID    string
	hostName  string
	localPort int
	// origin is the local address the mirror serves, e.g. http://127.0.0.1:5173.
	origin string
	mirror *remote.PreviewMirror
}

type previewTunnelsState struct {
	mu      sync.Mutex
	tunnels map[string]*previewTunnel
}

func previewTunnelKey(hostID string, port int) string {
	return hostID + "\x00" + strconv.Itoa(port)
}

func (a *App) acquirePreviewTunnel(ctx context.Context, mgr previewTunnelOpener, hostID, hostName string, t previewTarget) (*previewTunnel, error) {
	key := previewTunnelKey(hostID, t.port)
	state := &a.previewTunnels
	state.mu.Lock()
	if tun := state.tunnels[key]; tun != nil {
		state.mu.Unlock()
		return tun, nil
	}
	proxy, err := remote.NewPreviewMirror(remote.MirrorOptions{
		Host: t.host,
		Port: t.port,
		Name: hostName,
		Open: func(ctx context.Context, host string, port int) (remote.StreamConn, error) {
			return openPreviewTunnelStream(ctx, mgr, hostID, host, port)
		},
	})
	if err != nil {
		state.mu.Unlock()
		return nil, err
	}
	if state.tunnels == nil {
		state.tunnels = make(map[string]*previewTunnel)
	}
	tun := &previewTunnel{
		hostID:    hostID,
		hostName:  hostName,
		localPort: proxy.Port(),
		origin:    proxy.Origin(),
		mirror:    proxy,
	}
	state.tunnels[key] = tun
	state.mu.Unlock()
	return tun, nil
}

func (a *App) closePreviewTunnels() {
	state := &a.previewTunnels
	state.mu.Lock()
	tunnels := state.tunnels
	state.tunnels = nil
	state.mu.Unlock()
	for _, tun := range tunnels {
		_ = tun.mirror.Close()
	}
}

func openPreviewTunnelStream(ctx context.Context, mgr previewTunnelOpener, hostID, host string, port int) (remote.StreamConn, error) {
	if mgr == nil {
		return nil, errors.New("未连接远端 host")
	}
	return mgr.openTunnel(ctx, hostID, host, port)
}
