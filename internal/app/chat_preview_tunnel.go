package app

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// previewTarget is where a preview tunnel dials: a loopback address on the
// host, never this machine.
type previewTarget struct {
	host string
	port int
}

// chatPreviewURL is the pure part of chatPreviewTarget: an http URL on a
// loopback address and a high port is a preview the host can reach. The
// address is normalized the way the tunnel hello carries it.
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

// chatPreviewTarget reports whether rawURL can open through chatID's host.
// Every read is in memory, so a menu can ask while rendering.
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

// previewTunnelHostName names the host in the menu item; a chat that no
// longer resolves keeps a generic name rather than an empty item.
func (a *App) previewTunnelHostName(chatID string) string {
	if chat := a.chatByID(chatID); chat != nil {
		if name := strings.TrimSpace(a.hostDisplayName(chat.meta.HostID)); name != "" {
			return name
		}
	}
	return "远程主机"
}

// chatPreviewOpenLabel is the item that opens dest through chatID's host;
// ok reports whether the link can tunnel at all.
func (a *App) chatPreviewOpenLabel(chatID, dest string) (string, bool) {
	if _, ok := a.chatPreviewTarget(chatID, dest); !ok {
		return "", false
	}
	return "通过 " + a.previewTunnelHostName(chatID) + " 打开", true
}

// chatPreviewMenu adds the tunnel item to a link's menu and reports whether
// it was chosen; the caller opens the preview. A link that cannot tunnel
// adds nothing, leaving the caller's copy item as the whole menu.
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
