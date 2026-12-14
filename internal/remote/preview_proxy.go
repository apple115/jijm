package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPreviewProxies        = 16
	previewProxyIdleTTL      = 30 * time.Minute
	previewProxyReapInterval = time.Minute
	previewProbeTimeout      = 2 * time.Second
)

var (
	errPreviewNoAddress         = errors.New("no Tailscale or private LAN address available on host")
	errPreviewTargetUnavailable = errors.New("host loopback target is not accepting connections")
	errPreviewBadTarget         = errors.New("target must be a loopback address on port 1024-65535")
)

var (
	_, tailscalePreviewIPv4Net, _ = net.ParseCIDR("100.64.0.0/10")
	_, tailscalePreviewIPv6Net, _ = net.ParseCIDR("fd7a:115c:a1e0::/48")
	_, privateLAN192Net, _        = net.ParseCIDR("192.168.0.0/16")
	_, privateLAN10Net, _         = net.ParseCIDR("10.0.0.0/8")
	_, privateLAN172Net, _        = net.ParseCIDR("172.16.0.0/12")
)

type previewInterface struct {
	name  string
	flags net.Flags
	addrs []net.Addr
}

func selectPreviewBindIP(override string, clientIP net.IP) (net.IP, bool, error) {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		ip := net.ParseIP(strings.Trim(trimmed, "[]"))
		if ip == nil {
			return nil, false, errPreviewNoAddress
		}
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
		}
		return ip, isTailscalePreviewIP(ip), nil
	}
	sysIfaces, err := net.Interfaces()
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", errPreviewNoAddress, err)
	}
	ifaces := make([]previewInterface, 0, len(sysIfaces))
	for _, iface := range sysIfaces {
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		ifaces = append(ifaces, previewInterface{
			name:  iface.Name,
			flags: iface.Flags,
			addrs: addrs,
		})
	}
	return choosePreviewBindIPForClient(ifaces, clientIP)
}

func choosePreviewBindIP(ifaces []previewInterface) (net.IP, bool, error) {
	return choosePreviewBindIPForClient(ifaces, nil)
}

type previewBindCandidate struct {
	ip        net.IP
	subnet    *net.IPNet
	rank      int
	tailscale bool
}

type previewNetworkPreference int

const (
	previewNetworkAuto previewNetworkPreference = iota
	previewNetworkLAN
	previewNetworkTailscale
)

func previewPreferenceForClient(clientIP net.IP) previewNetworkPreference {
	if clientIP == nil {
		return previewNetworkAuto
	}
	if isTailscalePreviewIP(clientIP) {
		return previewNetworkTailscale
	}
	if isPrivateLANPreviewIP(clientIP) {
		return previewNetworkLAN
	}
	return previewNetworkAuto
}

func isPrivateLANPreviewIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return privateLAN192Net.Contains(ip4) ||
			privateLAN10Net.Contains(ip4) ||
			privateLAN172Net.Contains(ip4)
	}
	return false
}

func choosePreviewBindIPForClient(ifaces []previewInterface, clientIP net.IP) (net.IP, bool, error) {
	var candidates []previewBindCandidate
	for _, iface := range ifaces {
		if shouldSkipPreviewInterface(iface.name, iface.flags) {
			continue
		}
		for _, addr := range iface.addrs {
			ip := previewAddrIP(addr)
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
			}
			if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
				ip.IsLinkLocalMulticast() || ip.IsMulticast() || !ip.IsGlobalUnicast() {
				continue
			}
			rank, tailscale := previewIPRank(ip)
			if rank == 99 {
				continue
			}
			candidate := previewBindCandidate{
				ip:        ip,
				rank:      rank,
				tailscale: tailscale,
			}
			if subnet, ok := addr.(*net.IPNet); ok {
				candidate.subnet = subnet
			}
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, false, errPreviewNoAddress
	}
	preference := previewPreferenceForClient(clientIP)
	if preference != previewNetworkAuto {
		if best := bestPreviewBindCandidate(candidates, preference, clientIP); best != nil {
			return best.ip, best.tailscale, nil
		}
	}
	best := bestPreviewBindCandidate(candidates, previewNetworkAuto, nil)
	return best.ip, best.tailscale, nil
}

func bestPreviewBindCandidate(
	candidates []previewBindCandidate,
	preference previewNetworkPreference,
	clientIP net.IP,
) *previewBindCandidate {
	var best *previewBindCandidate
	for index := range candidates {
		candidate := &candidates[index]
		if preference == previewNetworkLAN && candidate.tailscale {
			continue
		}
		if preference == previewNetworkTailscale && !candidate.tailscale {
			continue
		}
		if best == nil || previewBindCandidateBetter(candidate, best, clientIP) {
			best = candidate
		}
	}
	return best
}

func previewBindCandidateBetter(candidate, best *previewBindCandidate, clientIP net.IP) bool {
	candidateSharesSubnet := sharesPreviewSubnet(candidate, clientIP)
	bestSharesSubnet := sharesPreviewSubnet(best, clientIP)
	if candidateSharesSubnet != bestSharesSubnet {
		return candidateSharesSubnet
	}
	return candidate.rank < best.rank
}

func sharesPreviewSubnet(candidate *previewBindCandidate, clientIP net.IP) bool {
	return candidate.subnet != nil && clientIP != nil && candidate.subnet.Contains(clientIP)
}

func shouldSkipPreviewInterface(name string, flags net.Flags) bool {
	if flags&net.FlagUp == 0 || flags&net.FlagLoopback != 0 {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"docker", "br-", "veth", "cni", "virbr", "podman", "lo"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func previewAddrIP(addr net.Addr) net.IP {
	switch v := addr.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		return nil
	}
}

func isTailscalePreviewIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return tailscalePreviewIPv4Net.Contains(ip4)
	}
	return tailscalePreviewIPv6Net.Contains(ip)
}

func previewIPRank(ip net.IP) (rank int, tailscale bool) {
	if ip4 := ip.To4(); ip4 != nil {
		switch {
		case tailscalePreviewIPv4Net.Contains(ip4):
			return 1, true
		case privateLAN192Net.Contains(ip4):
			return 3, false
		case privateLAN10Net.Contains(ip4):
			return 4, false
		case privateLAN172Net.Contains(ip4):
			return 5, false
		default:
			return 99, false
		}
	}
	if tailscalePreviewIPv6Net.Contains(ip) {
		return 2, true
	}
	return 99, false
}

func loopbackDialCandidates(target string, port int) []string {
	portText := strconv.Itoa(port)
	if target == "::1" {
		return []string{
			net.JoinHostPort("::1", portText),
			net.JoinHostPort("127.0.0.1", portText),
		}
	}
	return []string{
		net.JoinHostPort("127.0.0.1", portText),
		net.JoinHostPort("::1", portText),
	}
}

func probePreviewUpstream(ctx context.Context, candidates []string) (string, error) {
	dialer := &net.Dialer{Timeout: previewProbeTimeout}
	for _, addr := range candidates {
		probeCtx, cancel := context.WithTimeout(ctx, previewProbeTimeout)
		conn, err := dialer.DialContext(probeCtx, "tcp", addr)
		cancel()
		if err == nil {
			_ = conn.Close()
			return addr, nil
		}
	}
	return "", errPreviewTargetUnavailable
}

type previewProxyKey struct {
	targetPort int
	bindIP     string
}

type previewProxyManager struct {
	mu           sync.Mutex
	proxies      map[previewProxyKey]*previewProxyEntry
	closed       bool
	stopCh       chan struct{}
	reapStarted  bool
	reapWG       sync.WaitGroup
	idleTTL      time.Duration
	reapInterval time.Duration
}

type previewProxyEntry struct {
	targetPort    int
	bindIP        net.IP
	tailscale     bool
	listenPort    int
	proxyHostPort string
	proxyOrigin   string
	result        PreviewOpenResult

	ln        net.Listener
	transport *http.Transport
	srv       *http.Server

	// open and openHost turn this entry into a client-side mirror: upstream
	// connections ride the paired host's tunnel instead of a local dial.
	open     StreamOpener
	openHost string
	// errorLabel names the host in a bad-gateway page; empty means this bind IP.
	errorLabel string

	active   atomic.Int64
	lastUsed atomic.Int64

	targetMu       sync.RWMutex
	headerHost     string
	upstreamOrigin string
	upstreamAddr   string

	closeOnce sync.Once
}

func newPreviewProxyManager() *previewProxyManager {
	return &previewProxyManager{
		proxies:      make(map[previewProxyKey]*previewProxyEntry),
		idleTTL:      previewProxyIdleTTL,
		reapInterval: previewProxyReapInterval,
	}
}

func (e *previewProxyEntry) touch() {
	e.lastUsed.Store(time.Now().UnixNano())
}

func (e *previewProxyEntry) lastUsedTime() time.Time {
	return time.Unix(0, e.lastUsed.Load())
}

func (e *previewProxyEntry) setTarget(headerHost, upstreamOrigin, upstreamAddr string) {
	e.targetMu.Lock()
	e.headerHost = headerHost
	e.upstreamOrigin = upstreamOrigin
	e.upstreamAddr = upstreamAddr
	e.targetMu.Unlock()
}

func (e *previewProxyEntry) targetHeaders() (headerHost, upstreamOrigin string) {
	e.targetMu.RLock()
	headerHost = e.headerHost
	upstreamOrigin = e.upstreamOrigin
	e.targetMu.RUnlock()
	return headerHost, upstreamOrigin
}

func (e *previewProxyEntry) setUpstreamAddr(addr string) {
	e.targetMu.Lock()
	e.upstreamAddr = addr
	e.targetMu.Unlock()
}

func (e *previewProxyEntry) dialAddrs() []string {
	e.targetMu.RLock()
	pinned := e.upstreamAddr
	e.targetMu.RUnlock()
	portText := strconv.Itoa(e.targetPort)
	v4 := net.JoinHostPort("127.0.0.1", portText)
	v6 := net.JoinHostPort("::1", portText)
	if pinned == v6 {
		return []string{v6, v4}
	}
	if pinned == v4 {
		return []string{v4, v6}
	}
	if pinned != "" {
		return []string{pinned, v4, v6}
	}
	return []string{v4, v6}
}

func (e *previewProxyEntry) serve() {
	_ = e.srv.Serve(e.ln)
}

func (e *previewProxyEntry) close() {
	e.closeOnce.Do(func() {
		if e.srv != nil {
			_ = e.srv.Close()
		}
		if e.ln != nil {
			_ = e.ln.Close()
		}
		if e.transport != nil {
			e.transport.CloseIdleConnections()
		}
	})
}

func (m *previewProxyManager) open(ctx context.Context, host string, port int, bindOverride string, clientIP net.IP) (PreviewOpenResult, error) {
	target, ok := normalizeTunnelTarget(host)
	if !ok || !validTunnelPort(port) {
		return PreviewOpenResult{}, errPreviewBadTarget
	}
	bindIP, isTailscale, err := selectPreviewBindIP(bindOverride, clientIP)
	if err != nil {
		return PreviewOpenResult{}, err
	}
	upstreamAddr, err := probePreviewUpstream(ctx, loopbackDialCandidates(target, port))
	if err != nil {
		return PreviewOpenResult{}, err
	}

	headerHost := net.JoinHostPort(target, strconv.Itoa(port))
	upstreamOrigin := "http://" + headerHost

	var toClose []*previewProxyEntry
	defer func() {
		for _, old := range toClose {
			old.close()
		}
	}()

	key := previewProxyKey{targetPort: port, bindIP: bindIP.String()}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return PreviewOpenResult{}, errors.New("remote: server closed")
	}
	if existing := m.proxies[key]; existing != nil {
		existing.setTarget(headerHost, upstreamOrigin, upstreamAddr)
		existing.touch()
		res := existing.result
		m.mu.Unlock()
		return res, nil
	}

	if len(m.proxies) >= maxPreviewProxies {
		var oldestKey previewProxyKey
		var oldest *previewProxyEntry
		for candidateKey, candidate := range m.proxies {
			if candidate.active.Load() == 0 {
				if oldest == nil || candidate.lastUsedTime().Before(oldest.lastUsedTime()) {
					oldest = candidate
					oldestKey = candidateKey
				}
			}
		}
		if oldest == nil {
			m.mu.Unlock()
			return PreviewOpenResult{}, errors.New("too many active previews")
		}
		delete(m.proxies, oldestKey)
		toClose = append(toClose, oldest)
	}

	entry, err := startPreviewProxyEntry(bindIP, isTailscale, port, headerHost, upstreamOrigin, upstreamAddr)
	if err != nil {
		m.mu.Unlock()
		return PreviewOpenResult{}, err
	}
	m.proxies[key] = entry
	m.ensureReaperLocked()
	res := entry.result
	m.mu.Unlock()
	return res, nil
}

func startPreviewProxyEntry(bindIP net.IP, isTailscale bool, targetPort int, headerHost, upstreamOrigin, upstreamAddr string) (*previewProxyEntry, error) {
	return startPreviewEntry(bindIP, isTailscale, targetPort, targetPort, headerHost, upstreamOrigin, upstreamAddr, nil, "", "")
}

// startPreviewEntry listens on the host's own port when it is free, so a page
// that references that port keeps working, and otherwise takes any port.
//
// open serves a mirror: every upstream connection becomes one encrypted stream
// to the paired host instead of a TCP dial, and openHost names the loopback app
// there. A nil open is the host side, which dials its own loopback.
func startPreviewEntry(bindIP net.IP, isTailscale bool, listenPort, targetPort int, headerHost, upstreamOrigin, upstreamAddr string, open StreamOpener, openHost, errorLabel string) (*previewProxyEntry, error) {
	network := "tcp4"
	if bindIP.To4() == nil {
		network = "tcp6"
	}
	ln, err := net.Listen(network, net.JoinHostPort(bindIP.String(), strconv.Itoa(listenPort)))
	if err != nil {
		ln, err = net.Listen(network, net.JoinHostPort(bindIP.String(), "0"))
		if err != nil {
			return nil, err
		}
	}
	listenPort = ln.Addr().(*net.TCPAddr).Port
	proxyHostPort := net.JoinHostPort(bindIP.String(), strconv.Itoa(listenPort))
	proxyOrigin := "http://" + proxyHostPort

	entry := &previewProxyEntry{
		targetPort:    targetPort,
		bindIP:        append(net.IP(nil), bindIP...),
		tailscale:     isTailscale,
		listenPort:    listenPort,
		proxyHostPort: proxyHostPort,
		proxyOrigin:   proxyOrigin,
		result: PreviewOpenResult{
			URL:       proxyOrigin,
			Host:      bindIP.String(),
			Port:      listenPort,
			Tailscale: isTailscale,
		},
		ln:             ln,
		open:           open,
		openHost:       openHost,
		errorLabel:     errorLabel,
		headerHost:     headerHost,
		upstreamOrigin: upstreamOrigin,
		upstreamAddr:   upstreamAddr,
	}
	entry.touch()

	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if entry.open != nil {
				stream, openErr := entry.open(ctx, entry.openHost, entry.targetPort)
				if openErr != nil {
					return nil, openErr
				}
				return tunnelNetConn{stream}, nil
			}
			addrs := entry.dialAddrs()
			var lastErr error
			for _, addr := range addrs {
				conn, dialErr := dialer.DialContext(ctx, "tcp", addr)
				if dialErr == nil {
					entry.setUpstreamAddr(addr)
					return conn, nil
				}
				lastErr = dialErr
			}
			if lastErr == nil {
				return nil, errPreviewTargetUnavailable
			}
			return nil, lastErr
		},
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 0,
	}
	entry.transport = transport

	targetPortStr := strconv.Itoa(targetPort)
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			curHeaderHost, curUpstreamOrigin := entry.targetHeaders()
			pr.SetURL(&url.URL{Scheme: "http", Host: curHeaderHost})
			pr.Out.Host = curHeaderHost
			if origin := pr.In.Header.Get("Origin"); origin != "" && strings.EqualFold(origin, entry.proxyOrigin) {
				pr.Out.Header.Set("Origin", curUpstreamOrigin)
			}
			if ref := pr.In.Header.Get("Referer"); ref != "" {
				if rewritten, changed := rewritePreviewReferer(ref, entry.proxyOrigin, curUpstreamOrigin); changed {
					pr.Out.Header.Set("Referer", rewritten)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				if rewritten, changed := rewritePreviewLocation(loc, targetPortStr, entry.proxyHostPort); changed {
					resp.Header.Set("Location", rewritten)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusBadGateway)
			label := entry.errorLabel
			if label == "" {
				label = entry.bindIP.String()
			}
			_, _ = w.Write(PreviewBadGatewayPage(label, proxyErr.Error()))
		},
	}

	entry.srv = &http.Server{
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       0,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			entry.active.Add(1)
			entry.touch()
			defer func() {
				entry.touch()
				entry.active.Add(-1)
			}()
			proxy.ServeHTTP(w, r)
		}),
	}
	go entry.serve()
	return entry, nil
}

func rewritePreviewReferer(referer, proxyOrigin, upstreamOrigin string) (string, bool) {
	if len(referer) < len(proxyOrigin) || !strings.EqualFold(referer[:len(proxyOrigin)], proxyOrigin) {
		return referer, false
	}
	rest := referer[len(proxyOrigin):]
	if rest != "" && rest[0] != '/' && rest[0] != '?' && rest[0] != '#' {
		return referer, false
	}
	return upstreamOrigin + rest, true
}

func rewritePreviewLocation(location, targetPort, proxyHostPort string) (string, bool) {
	u, err := url.Parse(location)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return location, false
	}
	if _, ok := normalizeTunnelTarget(u.Hostname()); !ok {
		return location, false
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	if port != targetPort {
		return location, false
	}
	u.Host = proxyHostPort
	return u.String(), true
}

func (m *previewProxyManager) ensureReaperLocked() {
	if m.reapStarted || m.closed {
		return
	}
	interval := m.reapInterval
	if interval <= 0 {
		interval = previewProxyReapInterval
	}
	stopCh := make(chan struct{})
	m.stopCh = stopCh
	m.reapStarted = true
	m.reapWG.Add(1)
	go m.reapLoop(interval, stopCh)
}

func (m *previewProxyManager) reapLoop(interval time.Duration, stopCh <-chan struct{}) {
	defer m.reapWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case now := <-ticker.C:
			m.reapExpired(now)
		}
	}
}

func (m *previewProxyManager) reapExpired(now time.Time) {
	var expired []*previewProxyEntry
	m.mu.Lock()
	ttl := m.idleTTL
	if ttl <= 0 {
		ttl = previewProxyIdleTTL
	}
	for key, entry := range m.proxies {
		if entry.active.Load() == 0 && now.Sub(entry.lastUsedTime()) > ttl {
			delete(m.proxies, key)
			expired = append(expired, entry)
		}
	}
	m.mu.Unlock()
	for _, entry := range expired {
		entry.close()
	}
}

func (m *previewProxyManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	entries := make([]*previewProxyEntry, 0, len(m.proxies))
	for key, entry := range m.proxies {
		entries = append(entries, entry)
		delete(m.proxies, key)
	}
	m.mu.Unlock()
	for _, entry := range entries {
		entry.close()
	}
}

func (m *previewProxyManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	stopCh := m.stopCh
	m.stopCh = nil
	entries := make([]*previewProxyEntry, 0, len(m.proxies))
	for key, entry := range m.proxies {
		entries = append(entries, entry)
		delete(m.proxies, key)
	}
	m.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
		m.reapWG.Wait()
	}
	for _, entry := range entries {
		entry.close()
	}
}
