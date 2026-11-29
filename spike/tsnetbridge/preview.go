package tsnetbridge

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PreviewProxy forwards loopback HTTP and WebSocket connections from the local
// WebView through the embedded Tailscale node's TCP dialer to the host's
// Tailscale preview proxy.
type PreviewProxy struct {
	ln        net.Listener
	srv       *http.Server
	transport *http.Transport
	port      int
	closeOnce sync.Once
}

func (p *PreviewProxy) Port() int {
	if p == nil {
		return 0
	}
	return p.port
}

func (p *PreviewProxy) Close() error {
	if p == nil {
		return nil
	}
	var err error
	p.closeOnce.Do(func() {
		if p.srv != nil {
			err = p.srv.Close()
		}
		if p.ln != nil {
			_ = p.ln.Close()
		}
		if p.transport != nil {
			p.transport.CloseIdleConnections()
		}
	})
	return err
}

func (n *Node) StartPreviewProxy(targetHost string, targetPort int) (*PreviewProxy, error) {
	if n == nil || n.dialer == nil {
		return nil, errors.New("tailnet bridge: node is not started")
	}
	host := strings.Trim(strings.TrimSpace(targetHost), "[]")
	if host == "" {
		return nil, errors.New("tailnet bridge: preview host is empty")
	}
	if targetPort < 1 || targetPort > 65535 {
		return nil, errors.New("tailnet bridge: preview port out of range")
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	localPort := ln.Addr().(*net.TCPAddr).Port
	targetHostPort := net.JoinHostPort(host, strconv.Itoa(targetPort))
	localHostPort := net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	localOrigin := "http://" + localHostPort
	targetOrigin := "http://" + targetHostPort

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return n.dialer.Dial(ctx, "tcp", targetHostPort)
		},
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 0,
	}

	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: targetHostPort})
			pr.Out.Host = targetHostPort
			if origin := pr.In.Header.Get("Origin"); origin != "" && strings.EqualFold(origin, localOrigin) {
				pr.Out.Header.Set("Origin", targetOrigin)
			}
			if ref := pr.In.Header.Get("Referer"); ref != "" {
				if rewritten, changed := rewriteBridgePrefix(ref, localOrigin, targetOrigin); changed {
					pr.Out.Header.Set("Referer", rewritten)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				if u, parseErr := url.Parse(loc); parseErr == nil && strings.EqualFold(u.Scheme, "http") && strings.EqualFold(u.Host, targetHostPort) {
					u.Host = localHostPort
					resp.Header.Set("Location", u.String())
				}
			}
			return nil
		},
	}

	srv := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       0,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
	}
	p := &PreviewProxy{
		ln:        ln,
		srv:       srv,
		transport: transport,
		port:      localPort,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	return p, nil
}

func rewriteBridgePrefix(value, fromOrigin, toOrigin string) (string, bool) {
	if len(value) < len(fromOrigin) || !strings.EqualFold(value[:len(fromOrigin)], fromOrigin) {
		return value, false
	}
	rest := value[len(fromOrigin):]
	if rest != "" && rest[0] != '/' && rest[0] != '?' && rest[0] != '#' {
		return value, false
	}
	return toOrigin + rest, true
}
