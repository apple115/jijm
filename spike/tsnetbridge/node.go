package tsnetbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/tsnet"
)

type NodeConfig struct {
	Dir        string
	Hostname   string
	AuthKey    string
	ControlURL string
	OnLoginURL func(string)
}

type udpDialer interface {
	Dial(ctx context.Context, network, address string) (net.Conn, error)
}

type Node struct {
	srv    *tsnet.Server
	dialer udpDialer
}

func StartNode(ctx context.Context, cfg NodeConfig) (*Node, error) {
	srv := &tsnet.Server{
		Dir:        cfg.Dir,
		Hostname:   cfg.Hostname,
		AuthKey:    cfg.AuthKey,
		ControlURL: cfg.ControlURL,
		UserLogf:   func(string, ...any) {},
	}
	startup, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := upWithLoginURL(startup, srv, cfg.OnLoginURL); err != nil {
		_ = srv.Close()
		return nil, err
	}
	return &Node{srv: srv, dialer: srv}, nil
}

func upWithLoginURL(ctx context.Context, srv *tsnet.Server, notify func(string)) error {
	if notify == nil {
		_, err := srv.Up(ctx)
		return err
	}
	client, err := srv.LocalClient()
	if err != nil {
		return err
	}
	watchCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	watch, err := client.WatchIPNBus(watchCtx, ipn.NotifyInitialState|ipn.NotifyNoNetMap)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer watch.Close()
		for {
			event, err := watch.Next()
			if err != nil {
				cancel(err)
				return
			}
			if event.BrowseToURL != nil {
				notify(*event.BrowseToURL)
			}
		}
	}()

	_, err = srv.Up(watchCtx)
	if err != nil && context.Cause(watchCtx) != nil {
		err = context.Cause(watchCtx)
	}
	cancel(nil)
	<-done
	return err
}

func (n *Node) DialQUIC(ctx context.Context, host string, port int, fingerprint, alpn string) (*Stream, error) {
	if n.dialer == nil {
		return nil, errors.New("tailnet bridge: node is not started")
	}
	address := net.JoinHostPort(host, strconv.Itoa(port))
	raw, err := n.dialer.Dial(ctx, "udp", address)
	if err != nil {
		return nil, err
	}
	remote := raw.RemoteAddr()
	if remote == nil {
		remote, err = net.ResolveUDPAddr("udp", address)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
	}
	stream, err := DialQUIC(ctx, NewConnectedPacketConn(raw), remote, fingerprint, alpn)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (n *Node) StatusJSON(ctx context.Context) ([]byte, error) {
	if n.srv == nil {
		return nil, errors.New("tailnet bridge: node is not started")
	}
	client, err := n.srv.LocalClient()
	if err != nil {
		return nil, err
	}
	status, err := client.Status(ctx)
	if err != nil {
		return nil, err
	}
	return json.Marshal(status)
}

func (n *Node) Close() error {
	if n.srv == nil {
		return nil
	}
	return n.srv.Close()
}
