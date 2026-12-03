package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"jijm/internal/bark"
	"jijm/internal/core/bottools"
)

func TestHandleBotToolNotifySendsBark(t *testing.T) {
	f := newBotToolFixture(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"code":200,"message":"success"}`)
	}))
	defer srv.Close()
	f.app.cfg.Bark = &bark.Config{Key: "k1", Server: srv.URL}

	value, err := f.app.handleBotTool("bbbb0001", "notify", json.RawMessage(`{"body":"部署完成"}`))
	if err != nil {
		t.Fatalf("handleBotTool: %v", err)
	}
	result, ok := value.(bottools.NotifyResult)
	if !ok || !result.Sent {
		t.Fatalf("result = %#v", value)
	}
	if got["device_key"] != "k1" {
		t.Fatalf("device_key = %v", got["device_key"])
	}
	if got["title"] != "PM bot" {
		t.Fatalf("title = %v, want the bot chat name", got["title"])
	}
	if got["body"] != "部署完成" {
		t.Fatalf("body = %v", got["body"])
	}
	if got["url"] != "jijm://chat/bbbb0001" {
		t.Fatalf("url = %v, want the bot chat link", got["url"])
	}
}

func TestHandleBotToolNotifyUsesExplicitTitleAndURL(t *testing.T) {
	f := newBotToolFixture(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()
	f.app.cfg.Bark = &bark.Config{Key: "k1", Server: srv.URL}

	_, err := f.app.handleBotTool("bbbb0001", "notify",
		json.RawMessage(`{"title":"发布提醒","body":"v0.1.85 已上线","url":"https://example.com/release"}`))
	if err != nil {
		t.Fatalf("handleBotTool: %v", err)
	}
	if got["title"] != "发布提醒" || got["url"] != "https://example.com/release" {
		t.Fatalf("payload = %#v", got)
	}
}

func TestHandleBotToolNotifyRequiresConfiguredBark(t *testing.T) {
	f := newBotToolFixture(t)
	_, err := f.app.handleBotTool("bbbb0001", "notify", json.RawMessage(`{"body":"x"}`))
	if !errors.Is(err, bark.ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}
