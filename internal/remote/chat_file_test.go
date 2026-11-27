package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/host"
)

type chatFileDomainsBackend struct {
	*fakeBackend
	local *host.LocalHost
}

func (b *chatFileDomainsBackend) Host() host.Host { return b.local }

type chatFileTestBackend struct {
	*fakeBackend
	calls []string
	res   ChatFileResult
	err   error
}

func (b *chatFileTestBackend) ChatFile(_, refPath string) (ChatFileResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, refPath)
	return b.res, b.err
}

func encodeRemoteTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 20, G: uint8(x * 5), B: uint8(y * 9), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestHostFilesReadReturnsNormalizedImageAndClampsOversize(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "shot.png"), encodeRemoteTestPNG(t, 48, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	local := host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{})
	backend := &chatFileDomainsBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "files.read", map[string]any{"project_id": "proj-1", "path": "shot.png"})
	if !resp.OK {
		t.Fatalf("files.read failed: %+v", resp.Error)
	}
	var read FilesReadResult
	if err := json.Unmarshal(resp.Result, &read); err != nil {
		t.Fatal(err)
	}
	if !read.Binary || read.ImageMediaType == "" || len(read.ImageData) == 0 || read.Path != "shot.png" {
		t.Fatalf("read = %+v (image_data=%d)", read, len(read.ImageData))
	}

	clamped := clampFilesRead(FilesReadResult{
		Path:           "huge.png",
		Size:           MaxChatImageBytes + 1024,
		Binary:         true,
		ImageMediaType: "image/png",
		ImageData:      bytes.Repeat([]byte{0xab}, maxFilesResultBytes),
	})
	if !clamped.Binary || len(clamped.ImageData) != 0 || clamped.ImageMediaType != "" {
		t.Fatalf("clampFilesRead = %+v (image_data=%d)", clamped, len(clamped.ImageData))
	}
}

func TestServerChatFileRoundTripUnsupportedAndClamp(t *testing.T) {
	t.Run("unsupported_without_backend", func(t *testing.T) {
		srv, _, device, certPEM := newTestServer(t)
		client := dialTestClient(t, srv.Addr().String(), certPEM, device)
		resp := client.request(t, "chat.file", map[string]any{"chat_id": "c1", "path": "README.md"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("resp = %+v, want unsupported", resp)
		}
	})

	t.Run("bad_request", func(t *testing.T) {
		b := &chatFileTestBackend{fakeBackend: newFakeBackend()}
		srv, device, certPEM := newTestServerWith(t, b)
		client := dialTestClient(t, srv.Addr().String(), certPEM, device)
		for _, params := range []map[string]any{
			{"path": "a.go"},
			{"chat_id": "c1"},
			{"chat_id": "c1", "path": "   "},
		} {
			resp := client.request(t, "chat.file", params)
			if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
				t.Fatalf("%v -> %+v, want bad_request", params, resp)
			}
		}
	})

	t.Run("file_dir_image_round_trip", func(t *testing.T) {
		b := &chatFileTestBackend{fakeBackend: newFakeBackend()}
		srv, device, certPEM := newTestServerWith(t, b)
		client := dialTestClient(t, srv.Addr().String(), certPEM, device)

		b.mu.Lock()
		b.res = ChatFileResult{Path: "src/main.go", Size: 13, Text: "package main\n"}
		b.mu.Unlock()
		resp := client.request(t, "chat.file", map[string]any{"chat_id": "c1", "path": "src/main.go"})
		if !resp.OK {
			t.Fatalf("text chat.file failed: %+v", resp.Error)
		}
		var textRes ChatFileResult
		if err := json.Unmarshal(resp.Result, &textRes); err != nil {
			t.Fatal(err)
		}
		if textRes.Path != "src/main.go" || textRes.Text != "package main\n" {
			t.Fatalf("textRes = %+v", textRes)
		}

		b.mu.Lock()
		b.res = ChatFileResult{
			Path:    "src",
			Dir:     true,
			Entries: []host.FileEntry{{Name: "main.go", Path: "src/main.go", Size: 13}},
		}
		b.mu.Unlock()
		resp = client.request(t, "chat.file", map[string]any{"chat_id": "c1", "path": "src/"})
		if !resp.OK {
			t.Fatalf("dir chat.file failed: %+v", resp.Error)
		}
		var dirRes ChatFileResult
		if err := json.Unmarshal(resp.Result, &dirRes); err != nil {
			t.Fatal(err)
		}
		if !dirRes.Dir || len(dirRes.Entries) != 1 || dirRes.Entries[0].Path != "src/main.go" {
			t.Fatalf("dirRes = %+v", dirRes)
		}

		pngBytes := encodeRemoteTestPNG(t, 24, 16)
		b.mu.Lock()
		b.res = ChatFileResult{
			Path:           "shot.png",
			Size:           int64(len(pngBytes)),
			Binary:         true,
			ImageMediaType: "image/png",
			ImageWidth:     24,
			ImageHeight:    16,
			ImageData:      pngBytes,
		}
		b.mu.Unlock()
		resp = client.request(t, "chat.file", map[string]any{"chat_id": "c1", "path": "shot.png"})
		if !resp.OK {
			t.Fatalf("image chat.file failed: %+v", resp.Error)
		}
		var imgRes ChatFileResult
		if err := json.Unmarshal(resp.Result, &imgRes); err != nil {
			t.Fatal(err)
		}
		if !imgRes.Binary || imgRes.ImageMediaType != "image/png" || !bytes.Equal(imgRes.ImageData, pngBytes) {
			t.Fatalf("imgRes = %+v (len=%d)", imgRes, len(imgRes.ImageData))
		}
	})

	t.Run("clamp_oversize", func(t *testing.T) {
		clampedImg := clampChatFileResult(ChatFileResult{
			Path:           "big.png",
			ImageMediaType: "image/png",
			ImageData:      make([]byte, MaxChatImageBytes+1),
		})
		if !clampedImg.Binary || len(clampedImg.ImageData) != 0 || clampedImg.ImageMediaType != "" {
			t.Fatalf("clampedImg = %+v", clampedImg)
		}

		clampedText := clampChatFileResult(ChatFileResult{
			Path: "huge.txt",
			Text: strings.Repeat("a", maxFilesResultBytes+4096),
		})
		raw, err := json.Marshal(clampedText)
		if err != nil || len(raw) > maxFilesResultBytes || !clampedText.Truncated {
			t.Fatalf("clampedText len=%d max=%d truncated=%v err=%v", len(raw), maxFilesResultBytes, clampedText.Truncated, err)
		}
	})
}
