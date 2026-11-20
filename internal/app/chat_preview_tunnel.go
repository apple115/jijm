package app

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jijm/internal/remote"

	"github.com/egoist/mygo/ui"
)

type previewTarget struct {
	host string
	port int
}

func chatPreviewURL(rawURL string) (previewTarget, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" {
		return previewTarget{}, false
	}
	var host string
	switch strings.ToLower(u.Hostname()) {
	case "localhost":
		host = "localhost"
	case "127.0.0.1":
		host = "127.0.0.1"
	case "::1":
		host = "::1"
	case "0.0.0.0":
		host = "127.0.0.1"
	default:
		return previewTarget{}, false
	}
	port := 80
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return previewTarget{}, false
		}
		port = n
	}
	if port < 1024 || port > 65535 {
		return previewTarget{}, false
	}
	return previewTarget{host: host, port: port}, true
}

func (a *App) chatPreviewTarget(chatID, rawURL string) (previewTarget, bool) {
	target, ok := chatPreviewURL(rawURL)
	if !ok {
		return previewTarget{}, false
	}
	chat := a.chatByID(chatID)
	if chat == nil || !a.chatIsRemote(chat) {
		return previewTarget{}, false
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	state, ok := a.remoteHostStateFor(hostID)
	if !ok || !state.Connected {
		return previewTarget{}, false
	}
	link := a.remoteChatLinkForHost(hostID)
	if !link.HelloSeen() || !link.Caps().HasTunnel() {
		return previewTarget{}, false
	}
	return target, true
}

func (a *App) previewTunnelHostName(chatID string) string {
	if chat := a.chatByID(chatID); chat != nil {
		if name := strings.TrimSpace(a.hostDisplayName(chat.meta.HostID)); name != "" {
			return name
		}
	}
	return "远程主机"
}

func (a *App) chatPreviewOpenLabel(chatID, dest string) (string, bool) {
	if _, ok := a.chatPreviewTarget(chatID, dest); !ok {
		return "", false
	}
	return "通过 " + a.previewTunnelHostName(chatID) + " 打开", true
}

func (a *App) chatPreviewMenu(m *ui.Menu, dest, chatID string) bool {
	label, ok := a.chatPreviewOpenLabel(chatID, dest)
	if !ok {
		return false
	}
	if m.Item(label).Chosen() {
		return true
	}
	m.Separator()
	return false
}

func (a *App) openRemotePreview(chatID, rawURL string) {
	target, ok := a.chatPreviewTarget(chatID, rawURL)
	if !ok {
		return
	}
	chat := a.chatByID(chatID)
	if chat == nil {
		return
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	tab := a.browserNextTabFor(chatID)
	if tab == nil {
		return
	}
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	tabID := tab.id
	go func() {
		tun, err := a.acquirePreviewTunnel(ctx, hostID, chatID, tabID, target)
		if err != nil {
			a.submit(func() {
				if !a.browserTabOpen(tab) {
					return
				}
				tab.loading = false
				tab.err = err.Error()
				a.showPanelForChat(chatID, inspectorBrowser)
			})
			return
		}
		local := previewURLFor(rawURL, tun.localPort)
		a.submit(func() {
			if !a.browserTabOpen(tab) {
				a.releasePreviewTunnel(chatID, tabID)
				return
			}
			tab.previewKey = tun.key
			if chatID == a.activeChatID {
				a.browser.address = local
			}
			a.browserLoadTab(tab, local)
			a.showPanelForChat(chatID, inspectorBrowser)
		})
	}()
}

func previewURLFor(rawURL string, localPort int) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	u.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	return u.String()
}

const previewTunnelOpenTimeout = 10 * time.Second

type previewTunnel struct {
	key        string
	hostID     string
	target     string
	remotePort int
	ln         net.Listener
	localPort  int
	refs       map[string]bool
}

type previewTunnelsState struct {
	mu      sync.Mutex
	tunnels map[string]*previewTunnel
}

func previewTunnelKey(hostID string, port int) string {
	return hostID + "\x00" + strconv.Itoa(port)
}

func previewTunnelRef(chatID, tabID string) string { return chatID + "\x00" + tabID }

func (a *App) acquirePreviewTunnel(ctx context.Context, hostID, chatID, tabID string, t previewTarget) (*previewTunnel, error) {
	key := previewTunnelKey(hostID, t.port)
	ref := previewTunnelRef(chatID, tabID)
	state := &a.previewTunnels
	state.mu.Lock()
	if tun := state.tunnels[key]; tun != nil {
		tun.refs[ref] = true
		state.mu.Unlock()
		return tun, nil
	}
	ln, localPort, err := listenPreviewTunnel(t.port)
	if err != nil {
		state.mu.Unlock()
		return nil, err
	}
	if state.tunnels == nil {
		state.tunnels = make(map[string]*previewTunnel)
	}
	tun := &previewTunnel{
		key:        key,
		hostID:     hostID,
		target:     t.host,
		remotePort: t.port,
		ln:         ln,
		localPort:  localPort,
		refs:       map[string]bool{ref: true},
	}
	state.tunnels[key] = tun
	state.mu.Unlock()
	go a.servePreviewTunnel(ctx, tun)
	return tun, nil
}

func (a *App) releasePreviewTunnel(chatID, tabID string) {
	ref := previewTunnelRef(chatID, tabID)
	state := &a.previewTunnels
	state.mu.Lock()
	defer state.mu.Unlock()
	for key, tun := range state.tunnels {
		if !tun.refs[ref] {
			continue
		}
		delete(tun.refs, ref)
		if len(tun.refs) == 0 {
			_ = tun.ln.Close()
			delete(state.tunnels, key)
		}
	}
}

func (a *App) closePreviewTunnels() {
	state := &a.previewTunnels
	state.mu.Lock()
	tunnels := state.tunnels
	state.tunnels = nil
	state.mu.Unlock()
	for _, tun := range tunnels {
		_ = tun.ln.Close()
	}
}

func listenPreviewTunnel(port int) (net.Listener, int, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, 0, err
		}
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

func (a *App) servePreviewTunnel(ctx context.Context, tun *previewTunnel) {
	for {
		conn, err := tun.ln.Accept()
		if err != nil {
			return
		}
		go a.servePreviewConn(ctx, tun, conn)
	}
}

func (a *App) servePreviewConn(ctx context.Context, tun *previewTunnel, conn net.Conn) {
	defer conn.Close()
	openCtx, cancel := context.WithTimeout(ctx, previewTunnelOpenTimeout)
	stream, err := a.openPreviewTunnelStream(openCtx, tun.hostID, tun.target, tun.remotePort)
	cancel()
	if err != nil {
		a.writePreviewBadGateway(conn, tun.hostID, err)
		return
	}
	defer stream.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(stream, conn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, stream)
		done <- struct{}{}
	}()
	<-done
}

func (a *App) openPreviewTunnelStream(ctx context.Context, hostID, host string, port int) (remote.StreamConn, error) {
	if a.remoteHosts == nil {
		return nil, errors.New("未连接远端 host")
	}
	return a.remoteHosts.OpenTunnel(ctx, hostID, host, port)
}

func (a *App) writePreviewBadGateway(conn net.Conn, hostID string, cause error) {
	name := hostID
	if a.remoteHosts != nil {
		if n := strings.TrimSpace(a.remoteHosts.stateFor(hostID).Name); n != "" {
			name = n
		}
	}
	body := previewBadGatewayPage(name, cause.Error())
	head := fmt.Sprintf("HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(body))
	_, _ = conn.Write([]byte(head))
	_, _ = conn.Write(body)
}

func previewBadGatewayPage(hostName, reason string) []byte {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>无法打开远程预览</title>")
	b.WriteString("<style>html,body{margin:0;height:100%}body{display:flex;align-items:center;justify-content:center;")
	b.WriteString("font:14px -apple-system,BlinkMacSystemFont,sans-serif;color:#333;background:#fff}")
	b.WriteString("main{text-align:center;max-width:560px;padding:24px}h1{font-size:16px;font-weight:600;margin:0 0 10px}")
	b.WriteString("p{margin:0 0 18px;color:#666;word-break:break-word}footer{font-size:12px;color:#999}</style></head>")
	b.WriteString("<body><main><h1>无法打开远程预览</h1><p>无法通过 ")
	b.WriteString(html.EscapeString(hostName))
	b.WriteString(" 打开：")
	b.WriteString(html.EscapeString(reason))
	b.WriteString("</p><footer>确认 host 在线且端口仍在监听</footer></main></body></html>")
	return []byte(b.String())
}
