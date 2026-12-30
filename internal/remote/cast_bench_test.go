package remote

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

// castBenchDuration is the per-scenario capture length. The default 12s
// spans ~6 viewer-stats windows so the rate controller can adapt and
// settle; override with JIJM_CAST_BENCH_SECS for quick smoke runs.
var castBenchDuration = func() time.Duration {
	if s := os.Getenv("JIJM_CAST_BENCH_SECS"); s != "" {
		if n, err := time.ParseDuration(s); err == nil && n >= 2*time.Second {
			return n
		}
	}
	return 12 * time.Second
}()

type castBenchBackend struct {
	Backend
	control chan *screencast.FrameControl
	hevc    bool
	// noPeriodicKF disables the synthetic 2s periodic keyframe (for the
	// transport bench, which wants on-demand keyframes only).
	noPeriodicKF bool
	// rateFactor scales modeled frame sizes (transport bench uses 0.8
	// to mirror the encoder's AverageBitRate headroom).
	rateFactor float64
	bitrate    atomic.Int64
	frames     atomic.Int64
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

	lastKey := time.Now().Add(-2 * time.Second)
	forceKey := true
	index := 0
	factor := 1.0
	if b.hevc {
		factor = 0.7
	}
	if b.rateFactor > 0 {
		factor *= b.rateFactor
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
		keyframe := forceKey || (!b.noPeriodicKF && time.Since(lastKey) >= 2*time.Second)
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
		// Mirror the production pre-encode gate: skip frames the pacer
		// would certainly drop, force a keyframe next.
		if !keyframe && config.Control != nil && !config.Control.ShouldEncode(len(data)) {
			forceKey = true
			continue
		}
		// Mirror production frame-rate adaptation: skipped frames
		// never enter the (synthetic) encoder, no keyframe needed.
		if !keyframe && config.Control != nil && config.Control.ShouldSkipFrame() {
			continue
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
	produced       int
	fps            float64
	freezes        int
	maxGapMS       float64
	p99GapMS       float64
	avgAgeMS       float64
	ageP50MS       float64
	ageP95MS       float64
	ageP99MS       float64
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
		" produced=" + itoa(r.produced) +
		" last2s_fps=" + f2(float64(r.last2sFrames)/2) +
		" freezes=" + itoa(r.freezes) +
		" last2s_freezes=" + itoa(r.last2sFreezes) +
		" max_gap_ms=" + f2(r.maxGapMS) +
		" p99_gap_ms=" + f2(r.p99GapMS) +
		" avg_age_ms=" + f2(r.avgAgeMS) +
		" age_p50_ms=" + f2(r.ageP50MS) +
		" age_p95_ms=" + f2(r.ageP95MS) +
		" age_p99_ms=" + f2(r.ageP99MS) +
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
	step       bool // link capacity steps 20 -> 4 -> 15 Mbps across thirds
	arrivals   []benchArrival
	seqDropped int
	reports    int
}

// effectiveLinkBps returns the bottleneck capacity at elapsed time.
// The serialization delay is applied by the read loop after recording
// the write-side timestamp, modelling a paced bottleneck link.
func (v *benchViewer) effectiveLinkBps(now time.Time, start time.Time) int {
	if !v.step {
		return v.linkBps
	}
	frac := now.Sub(start).Seconds() / castBenchDuration.Seconds()
	switch {
	case frac < 1.0/3:
		return 20_000_000
	case frac < 2.0/3:
		return 4_000_000
	default:
		return 15_000_000
	}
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
	viewer := &benchViewer{linkBps: linkBps, step: scenario == "step_20_4_15"}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		benchReadLoop(phone, peer, viewer, start)
	}()

	if mode == "paced" {
		serverDone := make(chan struct{})
		go func() {
			defer close(serverDone)
			hello := screenCastHello{}
			if hevc {
				hello.Codec = "hevc"
			}
			conn.serveScreenCast(hello)
		}()

		time.Sleep(castBenchDuration + 1500*time.Millisecond)
		_ = phone.Close()
		<-readerDone
		<-serverDone
	} else {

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
				_ = data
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
	result.produced = int(backend.frames.Load())
	result.finalBitrate = int(backend.bitrate.Load())
	return result
}

// benchAgeStats returns (min, p95) frame age in ms for arrivals in
// (from, to], mirroring the production tracker's rolling baseline
// with the window minimum (same-clock pipe, skew is zero here).
func benchAgeStats(arrivals []benchArrival, from, to time.Time) (int, int) {
	var ages []int
	for _, a := range arrivals {
		if a.arrived.After(from) && !a.arrived.After(to) {
			if age := int(a.arrived.UnixMilli() - a.atMS); age >= 0 {
				ages = append(ages, age)
			}
		}
	}
	if len(ages) == 0 {
		return 0, 0
	}
	sort.Ints(ages)
	return ages[0], ages[len(ages)*95/100]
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

			winKeyframes++
			_, _ = phone.Write(peer.Seal(DirectionC2S, []byte(`{"action":"keyframe"}`)))
		}
		if !lastArrival.IsZero() && now.Sub(lastArrival) > 200*time.Millisecond {
			winFreezes++
		}
		lastSeq = header.Seq
		lastArrival = now

		if bps := viewer.effectiveLinkBps(now, start); bps > 0 {
			delay := time.Duration(float64(len(payload)) * 8 / float64(bps) * float64(time.Second))
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		if now.Sub(winStart) >= time.Second {
			ageMin, ageP95 := benchAgeStats(viewer.arrivals, winStart, now)
			report := map[string]any{
				"action": "cast_stats", "received_frames": winFrames, "seq_gaps": winGaps,
				"freezes": winFreezes, "keyframe_requests": winKeyframes,
				"window_ms":  int(now.Sub(winStart) / time.Millisecond),
				"age_min_ms": ageMin, "age_p95_ms": ageP95,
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
	// Steady-state frame ages: skip the first second (startup/pacer fill).
	steadyStart := start.Add(time.Second)
	var ages []float64
	for _, a := range viewer.arrivals {
		if a.arrived.After(steadyStart) {
			ages = append(ages, float64(a.arrived.UnixMilli()-a.atMS))
		}
	}
	if len(ages) > 0 {
		sort.Float64s(ages)
		pct := func(p float64) float64 {
			return ages[int(math.Ceil(p*float64(len(ages))))-1]
		}
		r.ageP50MS = pct(0.50)
		r.ageP95MS = pct(0.95)
		r.ageP99MS = pct(0.99)
	}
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
		{"step_20_4_15", 0, false},
	}
	for _, sc := range scenarios {
		for _, mode := range []string{"direct", "paced"} {
			r := runCastBenchScenario(t, mode, sc.name, sc.linkBps, sc.relayed, false)
			t.Log(r.line())
		}
	}

	r := runCastBenchScenario(t, "paced", "constrained_4mbps", 4_000_000, false, true)
	t.Log(r.line())
	if r.delivered == 0 {
		t.Fatal("benchmark delivered no frames")
	}
}
