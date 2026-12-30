package remote

import (
	"context"
	"math"
	"math/rand"
	"net"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"jijm/internal/model"
	"jijm/internal/screencast"

	"github.com/quic-go/quic-go"
)

// udpImpairProxy sits between a QUIC client and server on loopback and
// applies a bottleneck link model per direction: FIFO queue drained at
// linkBps (serialization), fixed propagation delay, seeded random loss.
// Departure time = max(enqueue+delay, prevDeparture) + serialization.
type udpImpairProxy struct {
	clientSide *net.UDPConn
	serverSock *net.UDPConn
	linkBps    int
	loss       float64
	baseDelay  time.Duration

	mu         sync.Mutex
	rnd        *rand.Rand
	clientAddr net.Addr
	done       chan struct{}
	wg         sync.WaitGroup
}

type impairPacket struct {
	data []byte
	at   time.Time
}

func newUDPImpairProxy(t *testing.T, serverAddr *net.UDPAddr, linkBps int, loss float64, baseDelay time.Duration) *udpImpairProxy {
	t.Helper()
	cs, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := net.DialUDP("udp", nil, serverAddr)
	if err != nil {
		t.Fatal(err)
	}
	p := &udpImpairProxy{
		clientSide: cs, serverSock: ss, linkBps: linkBps, loss: loss,
		baseDelay: baseDelay, rnd: rand.New(rand.NewSource(42)), done: make(chan struct{}),
	}
	return p
}

func (p *udpImpairProxy) addr() *net.UDPAddr { return p.clientSide.LocalAddr().(*net.UDPAddr) }

func (p *udpImpairProxy) drop() bool {
	if p.loss <= 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rnd.Float64() < p.loss
}

func (p *udpImpairProxy) sender(ch <-chan impairPacket, write func([]byte) error) {
	defer p.wg.Done()
	var nextFree time.Time
	buf := make([]byte, 65535)
	_ = buf
	for {
		select {
		case <-p.done:
			return
		case pkt := <-ch:
			start := pkt.at.Add(p.baseDelay)
			if start.Before(nextFree) {
				start = nextFree
			}
			if wait := time.Until(start); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-p.done:
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			_ = write(pkt.data)
			serial := time.Duration(float64(len(pkt.data)) * 8 / float64(p.linkBps) * float64(time.Second))
			nextFree = start.Add(serial)
			_ = buf
		}
	}
}

func (p *udpImpairProxy) reader(src *net.UDPConn, ch chan<- impairPacket, trackClient bool) {
	defer p.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, addr, err := src.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if trackClient {
			p.mu.Lock()
			p.clientAddr = addr
			p.mu.Unlock()
		}
		if p.drop() {
			continue
		}
		data := append([]byte(nil), buf[:n]...)
		select {
		case ch <- impairPacket{data: data, at: time.Now()}:
		case <-p.done:
			return
		}
	}
}

func (p *udpImpairProxy) start() {
	c2s := make(chan impairPacket, 8192)
	s2c := make(chan impairPacket, 8192)
	p.wg.Add(4)
	go p.reader(p.clientSide, c2s, true)
	go p.reader(p.serverSock, s2c, false)
	go p.sender(c2s, func(b []byte) error { _, err := p.serverSock.Write(b); return err })
	go p.sender(s2c, func(b []byte) error {
		p.mu.Lock()
		addr := p.clientAddr
		p.mu.Unlock()
		if addr == nil {
			return nil
		}
		_, err := p.clientSide.WriteToUDP(b, addr.(*net.UDPAddr))
		return err
	})
}

func (p *udpImpairProxy) close() {
	close(p.done)
	_ = p.clientSide.Close()
	_ = p.serverSock.Close()
	p.wg.Wait()
}

type castTransportResult struct {
	mode, scenario string
	delivered      int
	produced       int
	onTime         int // delivered with age <= 150ms (frame deadline)
	fps            float64
	freezes        int
	maxGapMS       float64
	ageP50MS       float64
	ageP95MS       float64
	ageP99MS       float64
	seqGaps        int
	keyframes      int
	finalBitrate   int
}

func (r castTransportResult) line() string {
	return "transport=" + r.mode + " scenario=" + r.scenario +
		" delivered=" + itoa(r.delivered) + " produced=" + itoa(r.produced) + " ontime150=" + itoa(r.onTime) +
		" fps=" + f2(r.fps) + " freezes=" + itoa(r.freezes) +
		" max_gap_ms=" + f2(r.maxGapMS) +
		" age_p50_ms=" + f2(r.ageP50MS) + " age_p95_ms=" + f2(r.ageP95MS) + " age_p99_ms=" + f2(r.ageP99MS) +
		" seq_gaps=" + itoa(r.seqGaps) + " keyframes=" + itoa(r.keyframes) +
		" final_bitrate=" + itoa(r.finalBitrate)
}

func runCastTransportBench(t *testing.T, mode, scenario string, linkBps int, loss float64, delay time.Duration) castTransportResult {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := NewTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	tlsConf.NextProtos = []string{ALPN}
	quicConf := &quic.Config{EnableDatagrams: true}
	listener, err := quic.ListenAddr("127.0.0.1:0", tlsConf, quicConf)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	proxy := newUDPImpairProxy(t, listener.Addr().(*net.UDPAddr), linkBps, loss, delay)
	proxy.start()
	defer proxy.close()

	backend := &castBenchBackend{
		control:      make(chan *screencast.FrameControl, 1),
		noPeriodicKF: true,
		rateFactor:   0.8, // mirror encoder AverageBitRate headroom
	}
	keys := make([]byte, keySize)
	start := time.Now()

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		sconn, err := listener.Accept(context.Background())
		if err != nil {
			return
		}
		defer sconn.CloseWithError(0, "")
		stream, err := sconn.AcceptStream(context.Background())
		if err != nil {
			return
		}
		var serverQ *quic.Conn
		if mode == "datagram" {
			serverQ = sconn
		}
		srvConn := &conn{
			srv:    &Server{backend: backend},
			stream: &quicClientStream{conn: sconn, stream: stream},
			qconn:  serverQ, remoteAddr: "127.0.0.1",
			done: make(chan struct{}), deviceID: "bench",
		}
		srvConn.setCodec(keys, keys)
		srvConn.serveScreenCast(screenCastHello{})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	clientConn, err := quic.DialAddr(ctx, proxy.addr().String(), pinningTLSConfig(t, certPEM), quicConf)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.CloseWithError(0, "")
	clientStream, err := clientConn.OpenStreamSync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var clientQ *quic.Conn
	if mode == "datagram" {
		clientQ = clientConn
	}
	client := &ScreenCastClient{
		stream:  &quicClientStream{conn: clientConn, stream: clientStream},
		qconn:   clientQ,
		codec:   NewFrameCodec(keys, keys),
		frames:  make(chan ScreenCastFrame, 2),
		cursors: make(chan model.CursorShape, 4),
		acks:    make(chan uint64, 32),
		errs:    make(chan string, 4),
		done:    make(chan struct{}),
	}
	go client.readLoop()
	defer client.Close()

	type arrival struct {
		seq      uint64
		atMS     int64
		arrived  time.Time
		keyframe bool
	}
	var arrivals []arrival
	var mu sync.Mutex
	collectDone := make(chan struct{})
	go func() {
		defer close(collectDone)
		for f := range client.Frames() {
			mu.Lock()
			arrivals = append(arrivals, arrival{seq: f.Header.Seq, atMS: f.Header.AtMS, arrived: time.Now(), keyframe: f.Header.Keyframe})
			mu.Unlock()
		}
	}()

	time.Sleep(castBenchDuration + 3*time.Second)
	_ = clientStream.Close()
	clientConn.CloseWithError(0, "")
	<-collectDone
	select {
	case <-serverDone:
	case <-time.After(5 * time.Second):
		t.Log("server cast did not stop within 5s of client close")
	}
	_ = start

	mu.Lock()
	defer mu.Unlock()
	r := castTransportResult{mode: mode, scenario: scenario, produced: int(backend.frames.Load()), finalBitrate: int(backend.bitrate.Load())}
	var lastArrival time.Time
	var lastSeq uint64
	var ages []float64
	for _, a := range arrivals {
		r.delivered++
		if a.keyframe {
			r.keyframes++
		}
		if lastSeq > 0 && a.seq > lastSeq+1 {
			r.seqGaps += int(a.seq - lastSeq - 1)
		}
		if a.seq > lastSeq {
			lastSeq = a.seq
		}
		if !lastArrival.IsZero() {
			gap := float64(a.arrived.Sub(lastArrival).Milliseconds())
			if gap > r.maxGapMS {
				r.maxGapMS = gap
			}
			if gap > 200 {
				r.freezes++
			}
		}
		lastArrival = a.arrived
		age := float64(a.arrived.UnixMilli() - a.atMS)
		ages = append(ages, age)
		if age <= 150 {
			r.onTime++
		}
	}
	if n := len(ages); n > 0 {
		sort.Float64s(ages)
		pct := func(p float64) float64 { return ages[int(math.Ceil(p*float64(n)))-1] }
		r.ageP50MS, r.ageP95MS, r.ageP99MS = pct(0.50), pct(0.95), pct(0.99)
		r.fps = float64(n) / castBenchDuration.Seconds()
	}
	return r
}

func TestCastTransportBenchmark(t *testing.T) {
	if os.Getenv("JIJM_CAST_TRANSPORT_BENCH") == "" {
		t.Skip("set JIJM_CAST_TRANSPORT_BENCH=1 for the datagram-vs-stream transport benchmark")
	}
	scenarios := []struct {
		name    string
		linkBps int
		loss    float64
		delay   time.Duration
	}{
		{"clean_50mbps", 50_000_000, 0, time.Millisecond},
		{"constrained_4mbps_loss0_rtt30", 4_000_000, 0, 15 * time.Millisecond},
		{"constrained_4mbps_loss2_rtt30", 4_000_000, 0.02, 15 * time.Millisecond},
	}
	for _, sc := range scenarios {
		for _, mode := range []string{"stream", "datagram"} {
			r := runCastTransportBench(t, mode, sc.name, sc.linkBps, sc.loss, sc.delay)
			t.Log(r.line())
			if r.delivered == 0 {
				t.Fatalf("mode=%s scenario=%s delivered no frames", mode, sc.name)
			}
		}
	}
}
