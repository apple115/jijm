package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/core"
	"jijm/internal/fileutil"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// LocalEndpointVersion is the discovery-file schema the GUI understands.
const LocalEndpointVersion = 1

// LocalEndpoint is what a host publishes to a same-user GUI: where its socket
// is and which document identity the GUI joins. It carries no secret.
type LocalEndpoint struct {
	Version     int    `json:"version"`
	Socket      string `json:"socket"`
	WorkspaceID string `json:"workspace_id"`
	HostID      string `json:"host_id"`
	HostKind    string `json:"host_kind"`
	PID         int    `json:"pid"`
	StartedMS   int64  `json:"started_ms"`
}

// Validate rejects an endpoint the GUI could not use. A stale or partial file
// is a read error, not a reason to guess.
func (e LocalEndpoint) Validate() error {
	switch {
	case e.Version != LocalEndpointVersion:
		return fmt.Errorf("remote: local endpoint version %d, want %d", e.Version, LocalEndpointVersion)
	case strings.TrimSpace(e.Socket) == "":
		return errors.New("remote: local endpoint has no socket")
	case strings.TrimSpace(e.WorkspaceID) == "":
		return errors.New("remote: local endpoint has no workspace id")
	case strings.TrimSpace(e.HostID) == "":
		return errors.New("remote: local endpoint has no host id")
	case strings.TrimSpace(e.HostKind) == "":
		return errors.New("remote: local endpoint has no host kind")
	case e.PID <= 0:
		return errors.New("remote: local endpoint has no pid")
	}
	return nil
}

// WriteLocalEndpoint publishes the discovery file atomically, owner-only.
func WriteLocalEndpoint(path string, ep LocalEndpoint) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("remote: local endpoint path is empty")
	}
	if ep.Version == 0 {
		ep.Version = LocalEndpointVersion
	}
	if err := ep.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(ep, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(path, append(raw, '\n'), fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o700,
	})
}

// ReadLocalEndpoint reads and validates the discovery file.
func ReadLocalEndpoint(path string) (LocalEndpoint, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return LocalEndpoint{}, errors.New("remote: local endpoint path is empty")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return LocalEndpoint{}, err
	}
	var ep LocalEndpoint
	if err := json.Unmarshal(raw, &ep); err != nil {
		return LocalEndpoint{}, fmt.Errorf("remote: local endpoint: %w", err)
	}
	if err := ep.Validate(); err != nil {
		return LocalEndpoint{}, err
	}
	return ep, nil
}

// RemoveLocalEndpoint deletes the discovery file; a file that is already gone
// is not an error.
func RemoveLocalEndpoint(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// plainFrameCodec carries length-prefixed frames without encryption. It is
// only for a same-user Unix socket, where the kernel's peer credentials
// authenticated both ends; the paired transports keep FrameCodec.
type plainFrameCodec struct{}

func (plainFrameCodec) Seal(direction int, plaintext []byte) []byte {
	if !validDirection(direction) || len(plaintext) == 0 || len(plaintext) > MaxFrameSize {
		return nil
	}
	frame := make([]byte, frameHeaderSize+len(plaintext))
	binary.LittleEndian.PutUint32(frame[:frameHeaderSize], uint32(len(plaintext)))
	copy(frame[frameHeaderSize:], plaintext)
	return frame
}

func (plainFrameCodec) Open(direction int, frame []byte) ([]byte, error) {
	if !validDirection(direction) {
		return nil, fmt.Errorf("remote: invalid direction %d", direction)
	}
	if len(frame) <= frameHeaderSize {
		return nil, ErrFrameMalformed
	}
	size := binary.LittleEndian.Uint32(frame[:frameHeaderSize])
	if size > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	if int(size) != len(frame)-frameHeaderSize {
		return nil, ErrFrameMalformed
	}
	return frame[frameHeaderSize:], nil
}

// LocalTransport is the Transport of a same-user host Unix socket. Every
// logical client opens its own socket connection.
func NewLocalTransport(path string) Transport { return &localTransport{path: path} }

type localTransport struct {
	path   string
	closed atomic.Bool
}

func (t *localTransport) OpenClient(ctx context.Context, cfg ClientConfig) (core.PairedClient, error) {
	if t.closed.Load() {
		return nil, ErrClientClosed
	}
	path := strings.TrimSpace(t.path)
	if path == "" {
		return nil, errors.New("remote: local transport has no socket path")
	}
	cfg.Local = true
	cfg.Addrs = []string{path}
	cfg.CertFingerprint = ""
	cfg.PSK = nil
	if cfg.Dialer == nil {
		cfg.Dialer = dialUnix
	}
	return Dial(ctx, cfg)
}

func (t *localTransport) Close() error {
	t.closed.Store(true)
	return nil
}

// dialUnix opens one candidate Unix socket. The fingerprint is unused: a
// local socket has no certificate to pin.
func dialUnix(ctx context.Context, addr, _ string) (StreamConn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", addr)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// handshakeLocalStream is the same-user hello/welcome exchange: no nonce, no
// proof, no session keys. The host has already checked the peer uid, and the
// frames that follow are plaintext.
func handshakeLocalStream(stream StreamConn, cfg ClientConfig) (*Client, error) {
	socket, ok := stream.(*net.UnixConn)
	if !ok {
		return nil, fmt.Errorf("%w: expected a Unix socket", ErrHandshake)
	}
	uid, err := peerUID(socket)
	if err != nil {
		return nil, fmt.Errorf("%w: peer credentials: %v", ErrHandshake, err)
	}
	if uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("%w: host runs as a different user", ErrHandshake)
	}
	hello, err := json.Marshal(helloMessage{
		T:          "hello",
		V:          ProtocolVersion,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		Local:      true,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode hello: %v", ErrHandshake, err)
	}
	deadline := time.Now().Add(cfg.HandshakeTimeout)
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(hello, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: write hello: %v", ErrHandshake, err)
	}

	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: read welcome: %v", ErrHandshake, err)
	}
	var welcome welcomeMessage
	if err := json.Unmarshal(line, &welcome); err != nil {
		return nil, fmt.Errorf("%w: decode welcome: %v", ErrHandshake, err)
	}
	if welcome.T != "welcome" || welcome.V != ProtocolVersion {
		return nil, fmt.Errorf("%w: unexpected welcome", ErrHandshake)
	}

	client := &Client{
		cfg:     cfg,
		stream:  stream,
		codec:   plainFrameCodec{},
		pending: map[int64]chan callResult{},
		events:  make(chan Event, clientEventBuffer),
		done:    make(chan struct{}),
	}
	go client.readLoop()
	return client, nil
}
