package hostcore

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/core"
)

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8Xw8AAwMCAO+ip1sAAAAASUVORK5CYII="

func replyImageRuntime(t *testing.T) (*ChatRuntime, string) {
	t.Helper()
	settingRoot := t.TempDir()
	r := NewChatRuntime(SessionConfig{
		Cwd:      settingRoot,
		Settings: filepath.Join(settingRoot, "settings.json"),
	})
	return r, settingRoot
}

func TestNormalizeAssistantImagesEmbedsBareLocalPath(t *testing.T) {
	r, root := replyImageRuntime(t)
	shot := filepath.Join(root, "shot.png")
	if err := os.WriteFile(shot, []byte("not really a png, but a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &runtimeSession{meta: core.Chat{ID: "chat-1"}}
	out := r.normalizeAssistantImages(c, "截图在 "+shot+" 里。")
	want := "![shot](" + shot + ")"
	if !strings.Contains(out, want) {
		t.Fatalf("normalized = %q, want it to contain %q", out, want)
	}
	if strings.Contains(out, "截图在 "+shot+" 里。") {
		t.Fatalf("bare path sentence survived normalization: %q", out)
	}
}

func TestExpandLoopbackPageImagesReplacesPageLink(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><img src="/a.png" alt="第一张"><img src='b.png' alt="第二张"></body></html>`))
	})
	mux.HandleFunc("/a.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	mux.HandleFunc("/b.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	r, root := replyImageRuntime(t)
	out := r.expandLoopbackPageImages("三张图都在这个页面里了：" + server.URL + "/page")
	if strings.Contains(out, server.URL) {
		t.Fatalf("page link survived expansion: %q", out)
	}
	for _, alt := range []string{"第一张", "第二张"} {
		if !strings.Contains(out, "!["+alt+"](") {
			t.Fatalf("expanded text %q lacks picture %q", out, alt)
		}
	}
	cacheDir := filepath.Join(root, "chat-images")
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("chat image cache = %v entries, err %v", entries, err)
	}
}

func TestExpandLoopbackPageImagesLeavesOtherLinksAlone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	r, _ := replyImageRuntime(t)
	for _, text := range []string{
		"见 https://example.com/page。",
		"见 " + server.URL + "/missing。",
		"没有链接的回复。",
	} {
		if got := r.expandLoopbackPageImages(text); got != text {
			t.Errorf("expandLoopbackPageImages(%q) = %q, want unchanged", text, got)
		}
	}
}

func TestNormalizeAssistantImagesExpandsPageOnlyWithoutLocalPictures(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/a.png" {
			_, _ = w.Write(png)
			return
		}
		_, _ = w.Write([]byte(`<img src="/a.png" alt="页面图">`))
	}))
	defer server.Close()

	r, root := replyImageRuntime(t)
	c := &runtimeSession{meta: core.Chat{ID: "chat-1"}}
	out := r.normalizeAssistantImages(c, "图在这里："+server.URL+"/page")
	if !strings.Contains(out, "![页面图](") {
		t.Fatalf("normalized = %q, want embedded page picture", out)
	}

	shot := filepath.Join(root, "shot.png")
	if err := os.WriteFile(shot, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = r.normalizeAssistantImages(c, "本地图 "+shot+" 和页面 "+server.URL+"/page")
	if !strings.Contains(out, server.URL) {
		t.Fatalf("page link should stay when local pictures exist: %q", out)
	}
}
