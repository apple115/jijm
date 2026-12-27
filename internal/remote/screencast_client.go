package remote

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/model"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

type ScreenCastFrame struct {
	Header ScreenCastFrameHeader
	Data   []byte
}

type ScreenCastClient struct {
	stream  StreamConn
	qconn   *quic.Conn
	relayed bool
	codec   frameCoder

	sendMu  sync.Mutex
	nextSeq atomic.Uint64

	frames  chan ScreenCastFrame
	cursors chan model.CursorShape
	acks    chan uint64
	errs    chan string
	done    chan struct{}

	mu        sync.Mutex
	closed    bool
	err       error
	closeOnce sync.Once
}

func DialScreenCast(ctx context.Context, cfg ClientConfig, req ScreenCastHello) (*ScreenCastClient, error) {
	cfg = clientConfigWithDefaults(cfg)
	if err := validateClientConfig(cfg); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var attempts []error
	for _, addr := range cfg.Addrs {
		if err := ctx.Err(); err != nil {
			if len(attempts) == 0 {
				return nil, err
			}
			return nil, fmt.Errorf("remote: screencast connect: %w", errors.Join(attempts...))
		}
		sc, err := dialScreenCastCandidate(ctx, cfg, addr, req)
		if err == nil {
			return sc, nil
		}
		attempts = append(attempts, fmt.Errorf("%s: %w", addr, err))
	}
	return nil, fmt.Errorf("remote: screencast connect: %w", errors.Join(attempts...))
}

func dialScreenCastCandidate(ctx context.Context, cfg ClientConfig, addr string, req ScreenCastHello) (*ScreenCastClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	stream, err := cfg.Dialer(dialCtx, addr, cfg.CertFingerprint)
	if err != nil {
		return nil, err
	}
	if quicStream, ok := stream.(*quicClientStream); ok {
		quicStream.ownsConn.Store(true)
	}
	sc, err := handshakeScreenCastStream(stream, cfg, req)
	if err != nil {
		_ = stream.Close()
		if quicStream, ok := stream.(*quicClientStream); ok {
			_ = quicStream.conn.CloseWithError(0, "")
		}
		return nil, err
	}
	return sc, nil
}

func handshakeScreenCastStream(stream StreamConn, cfg ClientConfig, req ScreenCastHello) (*ScreenCastClient, error) {
	cNonce, err := randomToken(32)
	if err != nil {
		return nil, fmt.Errorf("%w: client nonce: %v", ErrHandshake, err)
	}
	ephKey, err := NewEphemeralKey()
	if err != nil {
		return nil, fmt.Errorf("%w: client ephemeral key: %v", ErrHandshake, err)
	}
	clientEph := EphemeralPublicText(ephKey)
	hello, err := json.Marshal(helloMessage{
		T:          "hello",
		V:          ProtocolVersion,
		HV:         HandshakeVersion,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		CNonce:     cNonce,
		Eph:        clientEph,
		Proof:      base64.RawURLEncoding.EncodeToString(HelloProof(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, clientEph)),
		ScreenCast: &req,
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
	if welcome.Error != "" {
		return nil, fmt.Errorf("%w: host refused the handshake: %s", ErrHandshake, welcome.Error)
	}
	if welcome.HV != HandshakeVersion {
		return nil, fmt.Errorf("%w: host handshake version %d, want %d", ErrHandshake, welcome.HV, HandshakeVersion)
	}
	if welcome.SNonce == "" || welcome.Eph == "" {
		return nil, fmt.Errorf("%w: incomplete welcome", ErrHandshake)
	}
	serverPub, err := ParseEphemeralPublic(welcome.Eph)
	if err != nil {
		return nil, fmt.Errorf("%w: server ephemeral key: %v", ErrHandshake, err)
	}
	proof, err := base64.RawURLEncoding.DecodeString(welcome.Proof)
	if err != nil || len(proof) != sha256.Size {
		return nil, fmt.Errorf("%w: malformed welcome proof", ErrHandshake)
	}
	if !hmac.Equal(proof, WelcomeProof(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, welcome.SNonce, clientEph, welcome.Eph)) {
		return nil, fmt.Errorf("%w: welcome proof does not verify", ErrHandshake)
	}
	shared, err := SharedSecret(ephKey, serverPub)
	if err != nil {
		return nil, fmt.Errorf("%w: shared secret: %v", ErrHandshake, err)
	}
	c2s, s2c := SessionKeys(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, welcome.SNonce, clientEph, welcome.Eph, shared)
	sc := &ScreenCastClient{
		stream:  stream,
		codec:   NewFrameCodec(c2s, s2c),
		frames:  make(chan ScreenCastFrame, 2),
		cursors: make(chan model.CursorShape, 4),
		acks:    make(chan uint64, 32),
		errs:    make(chan string, 4),
		done:    make(chan struct{}),
	}
	if qs, ok := stream.(*quicClientStream); ok {
		sc.qconn = qs.conn
	}
	if _, ok := stream.(*relayClientStream); ok {
		sc.relayed = true
	}
	go sc.readLoop()
	return sc, nil
}

func (c *ScreenCastClient) Frames() <-chan ScreenCastFrame { return c.frames }

func (c *ScreenCastClient) Cursors() <-chan model.CursorShape { return c.cursors }

func (c *ScreenCastClient) Acks() <-chan uint64 { return c.acks }

func (c *ScreenCastClient) Errors() <-chan string { return c.errs }

func (c *ScreenCastClient) Done() <-chan struct{} { return c.done }

func (c *ScreenCastClient) Relayed() bool { return c != nil && c.relayed }

func (c *ScreenCastClient) SupportsDatagrams() bool {
	if c == nil || c.qconn == nil {
		return false
	}
	dg := c.qconn.ConnectionState().SupportsDatagrams
	return dg.Local && dg.Remote
}

func (c *ScreenCastClient) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *ScreenCastClient) SendInputSeq(input model.Input) (uint64, error) {
	seq := c.nextSeq.Add(1)
	input.Seq = seq
	return seq, c.SendInput(input)
}

func (c *ScreenCastClient) SendMove(x, y float64) (uint64, error) {
	seq := c.nextSeq.Add(1)
	if c.SupportsDatagrams() {
		if dc, ok := c.codec.(datagramCoder); ok {
			payload := packMotionDatagram(x, y)
			if dgram := dc.SealDatagramC2S(seq, payload[:]); dgram != nil {
				if err := c.qconn.SendDatagram(dgram); err == nil {
					return seq, nil
				}
			}
		}
	}
	return seq, c.SendInput(model.Input{Action: "move", Seq: seq, X: x, Y: y})
}

func (c *ScreenCastClient) SendInput(input model.Input) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrClientClosed
	}
	frame := c.codec.Seal(DirectionC2S, data)
	if frame == nil {
		return errors.New("remote: failed to seal screencast input")
	}
	_ = c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.stream.Write(frame)
	_ = c.stream.SetWriteDeadline(time.Time{})
	return err
}

func (c *ScreenCastClient) RequestKeyFrame() error {
	return c.SendInput(model.Input{Action: "keyframe"})
}

func (c *ScreenCastClient) SetViewport(vp model.Viewport) error {
	return c.SendInput(model.Input{Action: "viewport", Viewport: &vp})
}

func (c *ScreenCastClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		err = c.stream.Close()
	})
	return err
}

func (c *ScreenCastClient) readLoop() {
	var loopErr error
	for {
		frame, err := readWireFrame(c.stream)
		if err != nil {
			loopErr = err
			break
		}
		plaintext, err := c.codec.Open(DirectionS2C, frame)
		if err != nil {
			loopErr = err
			break
		}
		if len(plaintext) == 0 {
			continue
		}
		if plaintext[0] == 0 {
			c.dispatchBinary(plaintext)
		} else {
			c.dispatchJSON(plaintext)
		}
	}
	c.mu.Lock()
	if !c.closed {
		c.err = loopErr
	}
	c.closed = true
	c.mu.Unlock()
	close(c.frames)
	if c.cursors != nil {
		close(c.cursors)
	}
	if c.acks != nil {
		close(c.acks)
	}
	close(c.errs)
	close(c.done)
}

func (c *ScreenCastClient) dispatchBinary(plaintext []byte) {
	if len(plaintext) < 5 {
		return
	}
	headerLen := int(binary.BigEndian.Uint32(plaintext[1:5]))
	if headerLen <= 0 || 5+headerLen > len(plaintext) {
		return
	}
	var env struct {
		Event string                `json:"event"`
		Data  ScreenCastFrameHeader `json:"data"`
	}
	if err := json.Unmarshal(plaintext[5:5+headerLen], &env); err != nil {
		return
	}
	if env.Event != "computer.frame" {
		return
	}
	raw := make([]byte, len(plaintext)-(5+headerLen))
	copy(raw, plaintext[5+headerLen:])
	frame := ScreenCastFrame{Header: env.Data, Data: raw}
	select {
	case c.frames <- frame:
	default:
		if !frame.Header.Keyframe {
			go func() { _ = c.RequestKeyFrame() }()
			return
		}
		select {
		case <-c.frames:
		default:
		}
		select {
		case c.frames <- frame:
		default:
		}
	}
}

func (c *ScreenCastClient) dispatchJSON(plaintext []byte) {
	var env struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(plaintext, &env); err != nil {
		return
	}
	switch env.Event {
	case "screen_cast.error":
		var notice noticeEvent
		if json.Unmarshal(env.Data, &notice) == nil && notice.Text != "" {
			select {
			case c.errs <- notice.Text:
			default:
			}
		}
	case "screen_cast.cursor":
		if c.cursors == nil {
			return
		}
		var shape model.CursorShape
		if json.Unmarshal(env.Data, &shape) != nil {
			return
		}
		select {
		case c.cursors <- shape:
		default:
			select {
			case <-c.cursors:
			default:
			}
			select {
			case c.cursors <- shape:
			default:
			}
		}
	case "screen_cast.ack":
		if c.acks == nil {
			return
		}
		var ack screenCastAck
		if json.Unmarshal(env.Data, &ack) != nil || ack.Seq == 0 {
			return
		}
		select {
		case c.acks <- ack.Seq:
		default:
			select {
			case <-c.acks:
			default:
			}
			select {
			case c.acks <- ack.Seq:
			default:
			}
		}
	}
}
