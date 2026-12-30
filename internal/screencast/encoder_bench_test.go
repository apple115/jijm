//go:build darwin && !ios

package screencast

import (
	"os"
	"sort"
	"testing"
	"time"
	"unsafe"
)

// TestEncoderDeliveryBenchmark measures the real VideoToolbox encoder in
// isolation: per-frame sizes (keyframe spikes vs P-frames), implied bitrate
// and per-frame encode latency, for static / scrolling / noisy content at
// the production direct-link preset (2560x1440, 60fps, 12Mbps).
//
// Run: JIJM_CAST_BENCH=1 go test ./internal/screencast/ -run TestEncoderDeliveryBenchmark -v
func TestEncoderDeliveryBenchmark(t *testing.T) {
	if os.Getenv("JIJM_CAST_BENCH") == "" {
		t.Skip("set JIJM_CAST_BENCH=1 for the real-time encoder benchmark")
	}
	api, err := loadCapture()
	if err != nil {
		t.Fatal(err)
	}
	cropper, err := newWindowCropper(api)
	if err != nil {
		t.Fatal(err)
	}
	defer cropper.close()
	capi := cropper.api

	const (
		width   = 2560
		height  = 1440
		fps     = 60
		frames  = 360
		bitrate = 12_000_000
	)
	var buffer unsafe.Pointer
	if status := capi.create(nil, width, height, pixelFormatNV12, nil, &buffer); status != 0 || buffer == nil {
		t.Fatalf("CVPixelBufferCreate returned %d", status)
	}
	defer api.release(buffer)

	for _, pattern := range []string{"static", "scroll", "noise"} {
		for _, hevc := range []bool{false, true} {
			codec := "h264"
			if hevc {
				codec = "hevc"
			}
			encoder, err := newH264Encoder(h264Config{
				Width: width, Height: height, FPS: fps, Bitrate: bitrate, Hevc: hevc,
			})
			if err != nil {
				t.Fatalf("%s %s: %v", pattern, codec, err)
			}
			totalBytes, keyframes, keyBytes, pBytes, pFrames, encodeErrors := 0, 0, 0, 0, 0, 0
			var encodeDur []time.Duration
			state := uint64(88172645463325252)
			for i := range frames {
				if status := capi.lock(buffer, 1); status != 0 {
					t.Fatalf("%s: lock returned %d", pattern, status)
				}
				stride := capi.stride(buffer, 0)
				base := capi.plane(buffer, 0)
				for y := range height {
					row := unsafe.Slice((*byte)(unsafe.Add(base, y*stride)), width)
					switch pattern {
					case "static":
						for x := range row {
							row[x] = byte((x >> 3) ^ (y >> 3))
						}
					case "scroll":
						shift := i * 8
						for x := range row {
							row[x] = byte(((x + shift) >> 3) ^ (y >> 3))
						}
					case "noise":
						for x := range row {
							state = state*6364136223846793005 + 1442695040888963407
							row[x] = byte(state >> 56)
						}
					}
				}
				capi.unlock(buffer, 0)

				start := time.Now()
				data, keyframe, encErr := encoder.encode(buffer)
				dur := time.Since(start)
				if encErr != nil {
					encodeErrors++
					continue
				}
				encodeDur = append(encodeDur, dur)
				totalBytes += len(data)
				if keyframe {
					keyframes++
					keyBytes += len(data)
				} else {
					pFrames++
					pBytes += len(data)
				}
			}
			encoder.Close()
			if len(encodeDur) == 0 {
				t.Fatalf("%s %s: no frames encoded (%d errors)", pattern, codec, encodeErrors)
			}
			sort.Slice(encodeDur, func(a, b int) bool { return encodeDur[a] < encodeDur[b] })
			pct := func(p float64) time.Duration {
				idx := int(p*float64(len(encodeDur))) - 1
				if idx < 0 {
					idx = 0
				}
				if idx >= len(encodeDur) {
					idx = len(encodeDur) - 1
				}
				return encodeDur[idx]
			}
			avgP, avgKF := 0, 0
			if pFrames > 0 {
				avgP = pBytes / pFrames
			}
			if keyframes > 0 {
				avgKF = keyBytes / keyframes
			}
			spike := 0.0
			if avgP > 0 {
				spike = float64(avgKF) / float64(avgP)
			}
			secs := float64(frames) / fps
			t.Logf("encoder pattern=%s codec=%s frames=%d keyframes=%d errors=%d total_bytes=%d implied_mbps=%.2f avg_p_bytes=%d avg_kf_bytes=%d kf_spike=%.1fx encode_p50_ms=%.2f encode_p95_ms=%.2f encode_p99_ms=%.2f encode_max_ms=%.2f",
				pattern, codec, frames, keyframes, encodeErrors, totalBytes,
				float64(totalBytes)*8/secs/1e6, avgP, avgKF, spike,
				float64(pct(0.50))/float64(time.Millisecond),
				float64(pct(0.95))/float64(time.Millisecond),
				float64(pct(0.99))/float64(time.Millisecond),
				float64(encodeDur[len(encodeDur)-1])/float64(time.Millisecond))
		}
	}
}
