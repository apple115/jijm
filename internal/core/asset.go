package core

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type AssetKind string

const (
	AssetKindWeb AssetKind = "web"
	AssetKindRDP AssetKind = "rdp"
	AssetKindVNC AssetKind = "vnc"
)

const (
	DefaultRDPPort = 3389
	DefaultVNCPort = 5900
)

// Asset represents a user-facing resource (webpage, RDP, or VNC desktop) pinned
// to a project or chat. It is never injected into agent context, and passwords
// are stored in the OS credential store (never serialized here).
type Asset struct {
	ID        string    `json:"id"`
	Kind      AssetKind `json:"kind,omitempty"`
	Title     string    `json:"title,omitempty"`
	URL       string    `json:"url,omitempty"`
	Host      string    `json:"host,omitempty"`
	Port      int       `json:"port,omitempty"`
	Username  string    `json:"username,omitempty"`
	Domain    string    `json:"domain,omitempty"`
	ProjectID string    `json:"project_id,omitempty"`
	ChatID    string    `json:"chat_id,omitempty"`
	Created   int64     `json:"created,omitempty"`
}

func NewAssetID() string { return NewHexID(4) }

func ValidAssetID(id string) bool { return IsHexID(id, 8) }

func NormalizeAssetKind(kind AssetKind) AssetKind {
	switch AssetKind(strings.ToLower(strings.TrimSpace(string(kind)))) {
	case AssetKindRDP:
		return AssetKindRDP
	case AssetKindVNC:
		return AssetKindVNC
	default:
		return AssetKindWeb
	}
}

func DefaultPortForKind(kind AssetKind) int {
	switch NormalizeAssetKind(kind) {
	case AssetKindRDP:
		return DefaultRDPPort
	case AssetKindVNC:
		return DefaultVNCPort
	default:
		return 0
	}
}

func (a Asset) EffectiveKind() AssetKind { return NormalizeAssetKind(a.Kind) }

func (a Asset) IsRemoteDesktop() bool {
	k := a.EffectiveKind()
	return k == AssetKindRDP || k == AssetKindVNC
}

func (a Asset) EffectivePort() int {
	if a.Port > 0 && a.Port <= 65535 {
		return a.Port
	}
	return DefaultPortForKind(a.EffectiveKind())
}

func joinHostPort(host, port string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}

func splitHostPort(hostport string) (string, string, error) {
	if strings.HasPrefix(hostport, "[") {
		end := strings.IndexByte(hostport, ']')
		if end < 0 || end+1 >= len(hostport) || hostport[end+1] != ':' {
			return "", "", errors.New("invalid host:port")
		}
		return hostport[1:end], hostport[end+2:], nil
	}
	colon := strings.IndexByte(hostport, ':')
	if colon < 0 || strings.IndexByte(hostport[colon+1:], ':') >= 0 {
		return "", "", errors.New("invalid host:port")
	}
	return hostport[:colon], hostport[colon+1:], nil
}

// Endpoint returns the canonical host:port string for RDP/VNC assets.
func (a Asset) Endpoint() string {
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return ""
	}
	return joinHostPort(host, strconv.Itoa(a.EffectivePort()))
}

// NormalizeAssetURL parses user input into a canonical http/https URL.
// Bare localhost and IP hosts default to http://; other hosts default to https://.
func NormalizeAssetURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("请输入网址")
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		if strings.HasPrefix(candidate, "//") {
			candidate = "https:" + candidate
		} else {
			hostPart := candidate
			if i := strings.IndexAny(hostPart, "/?#"); i >= 0 {
				hostPart = hostPart[:i]
			}
			hostOnly := hostPart
			if h, _, err := splitHostPort(hostPart); err == nil {
				hostOnly = h
			}
			hostOnly = strings.Trim(strings.ToLower(hostOnly), "[]")
			if _, err := netip.ParseAddr(hostOnly); hostOnly == "localhost" || err == nil {
				candidate = "http://" + candidate
			} else {
				candidate = "https://" + candidate
			}
		}
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Host == "" {
		return "", errors.New("网址格式不正确")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("只支持 http 或 https 网址")
	}
	u.Scheme = scheme
	return u.String(), nil
}

// ParseRemoteEndpoint normalizes a host or host:port input for RDP/VNC assets.
func ParseRemoteEndpoint(kind AssetKind, rawHost string, explicitPort int) (string, int, error) {
	k := NormalizeAssetKind(kind)
	if k != AssetKindRDP && k != AssetKindVNC {
		return "", 0, errors.New("不支持的远程桌面类型")
	}
	s := strings.TrimSpace(rawHost)
	for _, prefix := range []string{"rdp://", "vnc://", "http://", "https://"} {
		if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = s[len(prefix):]
			break
		}
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, errors.New("请输入主机地址")
	}

	host := s
	port := explicitPort
	if h, pStr, err := splitHostPort(s); err == nil {
		host = h
		p, perr := strconv.Atoi(strings.TrimSpace(pStr))
		if perr != nil || p < 1 || p > 65535 {
			return "", 0, errors.New("端口必须在 1–65535 之间")
		}
		if port == 0 {
			port = p
		}
	} else {
		// Strip brackets from bare IPv6 like "[::1]".
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		} else if strings.Count(host, ":") == 1 {
			// Malformed host:port (e.g. "example.com:abc" or "example.com:").
			return "", 0, errors.New("端口格式不正确")
		}
	}

	host = strings.TrimSpace(host)
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", 0, errors.New("主机地址格式不正确")
	}
	if port == 0 {
		port = DefaultPortForKind(k)
	}
	if port < 1 || port > 65535 {
		return "", 0, errors.New("端口必须在 1–65535 之间")
	}
	return host, port, nil
}

// DefaultAssetTitle derives a concise label from a normalized URL.
func DefaultAssetTitle(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(rawURL)
	}
	host := u.Host
	if p := u.EscapedPath(); p != "" && p != "/" {
		return host + p
	}
	return host
}

// AssetHostHint returns a compact trailing hint for a sidebar row (e.g. ":5173" or "staging.pay").
func AssetHostHint(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (host == "localhost" || host == "127.0.0.1" || host == "::1") && port != "" {
		return ":" + port
	}
	if port != "" {
		return host + ":" + port
	}
	if len(host) > 18 {
		return host[:17] + "…"
	}
	return host
}

func (a Asset) DisplayTitle() string {
	if t := strings.TrimSpace(a.Title); t != "" {
		return t
	}
	if a.IsRemoteDesktop() {
		if a.Host != "" {
			if a.Port > 0 && a.Port != DefaultPortForKind(a.EffectiveKind()) {
				return fmt.Sprintf("%s:%d", a.Host, a.Port)
			}
			return a.Host
		}
	}
	return DefaultAssetTitle(a.URL)
}

func (a Asset) RemoteHint() string {
	if !a.IsRemoteDesktop() {
		return AssetHostHint(a.URL)
	}
	tag := strings.ToUpper(string(a.EffectiveKind()))
	if a.Port > 0 && a.Port != DefaultPortForKind(a.EffectiveKind()) {
		return fmt.Sprintf("%s :%d", tag, a.Port)
	}
	return tag
}

func NormalizeAssets(in []Asset) []Asset {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]Asset, 0, len(in))
	now := time.Now().Unix()
	for _, a := range in {
		a.ID = strings.ToLower(strings.TrimSpace(a.ID))
		if !ValidAssetID(a.ID) || seen[a.ID] {
			continue
		}
		kind := NormalizeAssetKind(a.Kind)
		a.Kind = kind
		switch kind {
		case AssetKindWeb:
			normURL, err := NormalizeAssetURL(a.URL)
			if err != nil {
				continue
			}
			a.URL = normURL
			a.Host, a.Port, a.Username, a.Domain = "", 0, "", ""
		case AssetKindRDP, AssetKindVNC:
			host, port, err := ParseRemoteEndpoint(kind, a.Host, a.Port)
			if err != nil {
				continue
			}
			a.Host = host
			a.Port = port
			a.URL = ""
			a.Username = strings.TrimSpace(a.Username)
			a.Domain = strings.TrimSpace(a.Domain)
		}
		seen[a.ID] = true
		a.Title = strings.TrimSpace(a.Title)
		a.ProjectID = strings.TrimSpace(a.ProjectID)
		a.ChatID = strings.TrimSpace(a.ChatID)
		if a.Created <= 0 {
			a.Created = now
		}
		out = append(out, a)
	}
	return out
}

func CloneAssets(in []Asset) []Asset {
	if len(in) == 0 {
		return nil
	}
	return slices.Clone(in)
}
