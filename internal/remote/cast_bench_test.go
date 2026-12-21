package remote

// Delivery benchmark for screen-cast pacing/adaptation. Gated behind
// JIJM_CAST_BENCH=1 because it runs in real time against throttled links:
//
//	JIJM_CAST_BENCH=1 go test ./internal/remote/ -run TestCastDeliveryBenchmark -v -count=1 -timeout 10m
//
// A fake backend encodes synthetic frames (average size from the session
// bitrate, keyframes 10x every 2 s GOP) through the real serveScreenCast
// path (optimized) or a replica of the pre-pacing sender (baseline). The
// viewer side drains the pipe at the simulated link rate, records arrival
// times/seqs, and feeds cast_stats/keyframe reports back like the iOS
// client does. HEVC runs model the codec saving as a 0.7x frame-size
// factor; the real HEVC encoder path is covered by the screencast package
// session test, not by these byte counts.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"net"
	"os"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/screencast"
)

const castBenchDuration = 6 * time.Second

type castBenchBackend struct {
	Backend
	control chan *screencast.FrameControl
	hevc    bool
	bitrate atomic.Int64 // current encoder bitrate as consumed by the fake
	frames  atomic.Int64
}

func (b *castBenchBackend) ScreenCastAvailable() bool { return true }
func (b *castBenchBackend) CanControlScreen() bool    { return true }

func (b *castBenchBackend) NewScreenController(uint32) screencast.Controller {
	return benchScreenController{}
}

type benchScreenController struct{}

func (benchScreenController) Send(screencast.Input) error { return nil }
func (benchScreenController) Close()                      {}

func (b *castBenchBackend) mediaType() string {
	if b.hevc {
		return "video/hevc"
	}
	return "video/h264"
}

// CaptureScreen mirrors the macOS capture loop's contract: consume
// keyframe/bitrate requests before encoding, treat ErrFrameDropped as
// "encode the next frame as a keyframe", and size frames from the current
// bitrate like a rate-controlled encoder would.
func (b *castBenchBackend) CaptureScreen(ctx context.Context, config screencast.Config,
	send func(context.Context, screencast.Frame) error) error {
	b.control <- config.Control
	bitrate := config.Bitrate
	b.bitrate.Store(int64(bitrate))
	fps := config.FPS
	rnd := rand.New(rand.NewSource(42))
	ticker := time.NewTicker(time.Duration(float64(time.Second) / float64(fps)))
	defer ticker.Stop()
	deadline := time.Now().Add(castBenchDuration)
	// The real encoder forces a keyframe at least every 2 s of wall time
	// (MaxKeyFrameIntervalDuration), however slowly frames drain.
	lastKey := time.Now().Add(-2 * time.Second)
	forceKey := true
	index := 0
	factor := 1.0
	if b.hevc {
		factor = 0.7 // modeled HEVC saving at equal quality
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if time.Now().After(deadline) {
			<-ctx.Done()
			return ctx.Err()
		}
		if config.Control != nil {
			if config.Control.ConsumeKeyFrameRequest() {
				forceKey = true
			}
			if bps, changed := config.Control.TakeBitrateBps(bitrate); changed {
				bitrate = bps
				b.bitrate.Store(int64(bitrate))
			}
		}
		keyframe := forceKey || time.Since(lastKey) >= 2*time.Second
		forceKey = false
		if keyframe {
			lastKey = time.Now()
		}
		avg := float64(bitrate) / 8 / float64(fps) * factor
		size := avg * (0.7 + 0.6*rnd.Float64())
		if keyframe {
			size = avg * 10 * (0.7 + 0.6*rnd.Float64())
		}
		data := make([]byte, int(size))
		for i := range data {
			data[i] = byte(index + i)
		}
		err := send(ctx, screencast.Frame{
			Data: data, Width: 1280, Height: 720, Keyframe: keyframe, MediaType: b.mediaType(),
		})
		if errors.Is(err, screencast.ErrFrameDropped) {
			forceKey = true
			continue
		}
		if err != nil {
			return err
		}
		index++
		b.frames.Add(1)
	}
}

type benchArrival struct {
	seq      uint64
	atMS     int64
	arrived  time.Time
	size     int
	keyframe bool
}

type castBenchResult struct {
	mode           string
	scenario       string
	linkBps        int
	hevc           bool
	delivered      int
	fps            float64
	freezes        int
	maxGapMS       float64
	p99GapMS       float64
	avgAgeMS       float64
	seqDropped     int
	keyframes      int
	finalBitrate   int
	last2sFrames   int
	last2sFreezes  int
	deliveredBytes int
}

func (r castBenchResult) line() string {
	return "mode=" + r.mode +
		" scenario=" + r.scenario +
		" link_bps=" + itoa(r.linkBps) +
		" hevc=" + boolStr(r.hevc) +
		" fps=" + f2(r.fps) +
		" last2s_fps=" + f2(float64(r.last2sFrames)/2) +
		" freezes=" + itoa(r.freezes) +
		" last2s_freezes=" + itoa(r.last2sFreezes) +
		" max_gap_ms=" + f2(r.maxGapMS) +
		" p99_gap_ms=" + f2(r.p99GapMS) +
		" avg_age_ms=" + f2(r.avgAgeMS) +
		" seq_dropped=" + itoa(r.seqDropped) +
		" keyframes=" + itoa(r.keyframes) +
		" final_bitrate=" + itoa(r.finalBitrate)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	u := uint64(v)
	if neg {
		u = uint64(-v)
	}
	var buf [20]byte
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func f2(v float64) string {
	if v != v {
		return "nan"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	whole := int64(v)
	frac := int64((v-float64(whole))*100 + 0.5)
	if frac == 100 {
		whole++
		frac = 0
	}
	s := itoa(int(whole)) + "." + string([]byte{byte('0' + frac/10), byte('0' + frac%10)})
	if neg {
		return "-" + s
	}
	return s
}

type benchViewer struct {
	linkBps    int
	arrivals   []benchArrival
	seqDropped int
	reports    int
}

func runCastBenchScenario(t *testing.T, mode, scenario string, linkBps int, relayed, hevc bool) castBenchResult {
	t.Helper()
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Time{})
	backend := &castBenchBackend{
		control: make(chan *screencast.FrameControl, 1),
		hevc:    hevc,
	}
	conn := &conn{
		srv: &Server{backend: backend}, stream: server, remoteAddr: "127.0.0.1",
		done: make(chan struct{}), deviceID: "bench", relayed: relayed,
	}
	keys := make([]byte, keySize)
	conn.setCodec(keys, keys)
	peer := NewFrameCodec(keys, keys)

	start := time.Now()
	viewer := &benchViewer{linkBps: linkBps}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		benchReadLoop(phone, peer, viewer, start)
	}()

	if mode == "optimized" {
		serverDone := make(chan struct{})
		go func() {
			defer close(serverDone)
			hello := screenCastHello{}
			if hevc {
				hello.Codec = "hevc"
			}
			conn.serveScreenCast(hello)
		}()
		// Let generation run, then hang up so both sides unwind.
		time.Sleep(castBenchDuration + 1500*time.Millisecond)
		_ = phone.Close()
		<-readerDone
		<-serverDone
	} else {
		// Baseline: replica of the pre-pacing sender (pack, stamp, write;
		// no pacer, no drop, no adaptation). Viewer reports are drained.
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for {
				wire, err := readWireFrame(server)
				if err != nil {
					return
				}
				data, err := conn.codec.Open(DirectionC2S, wire)
				if err != nil {
					return
				}
				_ = data // cast_stats/keyframe: old host does not act on them
			}
		}()
		bitrate := 12_000_000
		fps := 60
		if relayed {
			bitrate = 2_000_000
			fps = 30
		}
		backend.bitrate.Store(int64(bitrate))
		config := screencast.Config{FPS: fps, MaxWidth: 2560, Bitrate: bitrate}
		if hevc {
			config.Codec = "hevc"
		}
		var seq uint64
		sendDone := make(chan struct{})
		go func() {
			defer close(sendDone)
			_ = backend.CaptureScreen(ctx, config, func(ctx context.Context, frame screencast.Frame) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				seq++
				canControl := true
				payload, err := packScreenCastFrame(screenCastFrameHeader{
					Seq: seq, Width: frame.Width, Height: frame.Height, AtMS: time.Now().UnixMilli(),
					MediaType: frame.MediaType, Keyframe: frame.Keyframe,
					CanControl: &canControl, CanType: &canControl,
				}, frame.Data)
				if err != nil {
					return err
				}
				return conn.writeScreenCastContext(ctx, payload)
			})
		}()
		time.Sleep(castBenchDuration + 1500*time.Millisecond)
		cancel()
		_ = phone.Close()
		<-readerDone
		<-sendDone
	}

	result := summarizeBench(viewer, mode, scenario, linkBps, hevc, start)
	result.finalBitrate = int(backend.bitrate.Load())
	return result
}

func benchReadLoop(phone net.Conn, peer *FrameCodec, viewer *benchViewer, start time.Time) {
	var lastSeq uint64
	var lastArrival time.Time
	winFrames, winGaps, winFreezes, winKeyframes := 0, 0, 0, 0
	winStart := start
	stopAt := start.Add(castBenchDuration + 1200*time.Millisecond)
	for {
		_ = phone.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		wire, err := readWireFrame(phone)
		if err != nil {
			if time.Now().After(stopAt) {
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		payload, err := peer.Open(DirectionS2C, wire)
		if err != nil || len(payload) < 5 {
			return
		}
		headerLen := int(binary.BigEndian.Uint32(payload[1:5]))
		if 5+headerLen > len(payload) {
			return
		}
		var envelope struct {
			Data screenCastFrameHeader `json:"data"`
		}
		if json.Unmarshal(payload[5:5+headerLen], &envelope) != nil {
			return
		}
		header := envelope.Data
		now := time.Now()
		viewer.arrivals = append(viewer.arrivals, benchArrival{
			seq: header.Seq, atMS: header.AtMS, arrived: now,
			size: len(payload), keyframe: header.Keyframe,
		})
		winFrames++
		if lastSeq > 0 && header.Seq > lastSeq+1 {
			gaps := int(header.Seq - lastSeq - 1)
			winGaps += gaps
			viewer.seqDropped += gaps
			// Viewer lost a reference: ask for a keyframe like the iOS client.
			winKeyframes++
			_, _ = phone.Write(peer.Seal(DirectionC2S, []byte(`{"action":"keyframe"}`)))
		}
		if !lastArrival.IsZero() && now.Sub(lastArrival) > 200*time.Millisecond {
			winFreezes++
		}
		lastSeq = header.Seq
		lastArrival = now
		// Drain at the simulated link rate.
		if viewer.linkBps > 0 {
			delay := time.Duration(float64(len(payload)) * 8 / float64(viewer.linkBps) * float64(time.Second))
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		if now.Sub(winStart) >= 2*time.Second {
			report := map[string]any{
				"action": "cast_stats", "received_frames": winFrames, "seq_gaps": winGaps,
				"freezes": winFreezes, "keyframe_requests": winKeyframes,
				"window_ms": int(now.Sub(winStart) / time.Millisecond),
			}
			raw, _ := json.Marshal(report)
			_, _ = phone.Write(peer.Seal(DirectionC2S, raw))
			viewer.reports++
			winFrames, winGaps, winFreezes, winKeyframes = 0, 0, 0, 0
			winStart = now
		}
	}
}

func summarizeBench(viewer *benchViewer, mode, scenario string, linkBps int, hevc bool, start time.Time) castBenchResult {
	r := castBenchResult{mode: mode, scenario: scenario, linkBps: linkBps, hevc: hevc,
		delivered: len(viewer.arrivals), seqDropped: viewer.seqDropped}
	r.fps = float64(r.delivered) / castBenchDuration.Seconds()
	var gaps []float64
	var ageSum float64
	lastStart := start.Add(castBenchDuration - 2*time.Second)
	for i, a := range viewer.arrivals {
		if a.keyframe {
			r.keyframes++
		}
		r.deliveredBytes += a.size
		ageSum += float64(a.arrived.UnixMilli() - a.atMS)
		if i > 0 {
			gap := a.arrived.Sub(viewer.arrivals[i-1].arrived).Seconds() * 1000
			gaps = append(gaps, gap)
			if gap > r.maxGapMS {
				r.maxGapMS = gap
			}
			if gap > 200 {
				r.freezes++
			}
			if a.arrived.After(lastStart) {
				r.last2sFrames++
				if gap > 200 {
					r.last2sFreezes++
				}
			}
		}
	}
	if len(gaps) > 0 {
		sort.Float64s(gaps)
		r.p99GapMS = gaps[int(math.Ceil(0.99*float64(len(gaps))))-1]
	}
	if r.delivered > 0 {
		r.avgAgeMS = ageSum / float64(r.delivered)
	}
	return r
}

func TestCastDeliveryBenchmark(t *testing.T) {
	if os.Getenv("JIJM_CAST_BENCH") == "" {
		t.Skip("set JIJM_CAST_BENCH=1 for the real-time delivery benchmark")
	}
	scenarios := []struct {
		name    string
		linkBps int
		relayed bool
	}{
		{"lan_50mbps", 50_000_000, false},
		{"constrained_4mbps", 4_000_000, false},
		{"severe_relay_1.2mbps", 1_200_000, true},
	}
	for _, sc := range scenarios {
		for _, mode := range []string{"baseline", "optimized"} {
			r := runCastBenchScenario(t, mode, sc.name, sc.linkBps, sc.relayed, false)
			t.Log(r.line())
		}
	}
	// HEVC (modeled 0.7x frame size) on the constrained scenario, optimized sender.
	r := runCastBenchScenario(t, "optimized", "constrained_4mbps", 4_000_000, false, true)
	t.Log(r.line())
	if r.delivered == 0 {
		t.Fatal("benchmark delivered no frames")
	}
}
