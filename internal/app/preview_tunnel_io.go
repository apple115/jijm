package app

import (
	"context"
	"errors"
	"net"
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
			_ = openLocalPath(local)
			return
		}
		tun, err := a.acquirePreviewTunnel(ctx, opener, hostID, hostName, target)
		if err != nil {
			a.submit(func() { a.notify("无法打开远程预览："+err.Error(), true) })
			return
		}
		local := previewURLFor(rawURL, tun.localPort)
		if local == "" {
			return
		}
		_ = openLocalPath(local)
	}()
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

func previewURLFor(rawURL string, localPort int) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	u.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	return u.String()
}

type previewTunnel struct {
	hostID    string
	hostName  string
	localPort int
	proxy     *remote.PreviewProxy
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
	proxy, err := remote.NewPreviewProxy(t.port, hostName, t.host, func(ctx context.Context, host string, port int) (remote.StreamConn, error) {
		return openPreviewTunnelStream(ctx, mgr, hostID, host, port)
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
		proxy:     proxy,
	}
	state.tunnels[key] = tun
	state.mu.Unlock()
	go proxy.Serve(ctx)
	return tun, nil
}

func (a *App) closePreviewTunnels() {
	state := &a.previewTunnels
	state.mu.Lock()
	tunnels := state.tunnels
	state.tunnels = nil
	state.mu.Unlock()
	for _, tun := range tunnels {
		_ = tun.proxy.Close()
	}
}

func openPreviewTunnelStream(ctx context.Context, mgr previewTunnelOpener, hostID, host string, port int) (remote.StreamConn, error) {
	if mgr == nil {
		return nil, errors.New("未连接远端 host")
	}
	return mgr.openTunnel(ctx, hostID, host, port)
}
