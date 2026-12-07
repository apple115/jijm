package app

import (
	"net/url"
	"strconv"
	"strings"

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

func previewURLProblem(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
	default:
		return ""
	}
	if u.Scheme != "http" {
		return "预览隧道只支持 http:// 链接"
	}
	port := 80
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return "端口无法识别"
		}
		port = n
	}
	if port < 1024 || port > 65535 {
		return "预览隧道只支持 1024–65535 端口"
	}
	return ""
}

type previewHostState struct {
	name      string
	paired    bool
	connected bool
	helloSeen bool
	hasTunnel bool
}

func previewTunnelRefusal(s previewHostState) string {
	name := s.name
	if name == "" {
		name = "远程主机"
	}
	switch {
	case !s.paired:
		return "尚未与远端 host " + name + " 配对"
	case !s.connected:
		return "远端 host " + name + " 当前未连接，无法打开预览隧道"
	case !s.helloSeen:
		return "正在连接远端 host " + name + "，请稍后再试"
	case !s.hasTunnel:
		return "远端 host " + name + " 不支持预览隧道，请升级 host"
	}
	return ""
}

func (a *App) previewHostState(hostID string) previewHostState {
	hostID = strings.TrimSpace(hostID)
	s := previewHostState{name: a.hostDisplayName(hostID)}
	if state, ok := a.remoteHostStateFor(hostID); ok {
		s.paired = true
		s.connected = state.Connected
	}
	link := a.remoteChatLinkForHost(hostID)
	s.helloSeen = link.HelloSeen()
	s.hasTunnel = link.Caps().HasTunnel()
	return s
}

func (a *App) previewHostName(hostID string) string {
	if name := strings.TrimSpace(a.hostDisplayName(hostID)); name != "" {
		return name
	}
	return "远程主机"
}

func (a *App) chatPreviewLabel(chatID, dest string) (string, bool) {
	chat := a.chatByID(chatID)
	if chat == nil || !a.chatIsRemote(chat) {
		return "", false
	}
	if _, ok := chatPreviewURL(dest); !ok {
		return "", false
	}
	return "通过 " + a.previewHostName(chat.meta.HostID) + " 打开", true
}

func (a *App) chatPreviewMenu(m *ui.Menu, dest, chatID string) bool {
	label, ok := a.chatPreviewLabel(chatID, dest)
	if !ok {
		return false
	}
	chosen := false
	m.Item(label).OnClick(func() { chosen = true })
	m.Separator()
	return chosen
}

func (a *App) chatLinkTunnel(chatID, rawURL string) bool {
	chat := a.chatByID(chatID)
	if chat == nil || !a.chatIsRemote(chat) {
		return false
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	name := a.previewHostName(hostID)
	if target, ok := chatPreviewURL(rawURL); ok {
		if reason := previewTunnelRefusal(a.previewHostState(hostID)); reason != "" {
			a.notify(reason, true)
			return true
		}
		a.openRemotePreview(hostID, name, rawURL, target)
		return true
	}
	if problem := previewURLProblem(rawURL); problem != "" {
		a.notify("无法通过 "+name+" 打开预览："+problem, true)
		return true
	}
	return false
}
