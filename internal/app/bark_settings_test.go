package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jijm/internal/bark"
)

func TestApplySettingsBarkParsesURL(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	a.settingsForm.barkInput = "https://bark.example.com/abc123/"
	if !a.applySettingsBark() {
		t.Fatalf("applySettingsBark: %s", a.settingsForm.barkErr)
	}
	if a.cfg.Bark == nil || a.cfg.Bark.Key != "abc123" || a.cfg.Bark.Server != "https://bark.example.com" {
		t.Fatalf("cfg.Bark = %+v", a.cfg.Bark)
	}
	if a.settingsForm.barkInput != "https://bark.example.com/abc123" {
		t.Fatalf("form input = %q", a.settingsForm.barkInput)
	}

	waitSettings()
	saved, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Bark == nil || saved.Bark.Key != "abc123" || saved.Bark.Server != "https://bark.example.com" {
		t.Fatalf("saved.Bark = %+v", saved.Bark)
	}
}

func TestApplySettingsBarkAcceptsBareKey(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	a.settingsForm.barkInput = "abc123"
	if !a.applySettingsBark() {
		t.Fatalf("applySettingsBark: %s", a.settingsForm.barkErr)
	}
	if a.cfg.Bark == nil || a.cfg.Bark.Key != "abc123" || a.cfg.Bark.Server != "" {
		t.Fatalf("cfg.Bark = %+v", a.cfg.Bark)
	}
}

func TestApplySettingsBarkReportsBadURL(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	a.settingsForm.barkInput = "ftp://bark.example.com/abc123"
	if a.applySettingsBark() {
		t.Fatal("invalid URL accepted")
	}
	if a.settingsForm.barkErr == "" || a.cfg.Bark != nil {
		t.Fatalf("err = %q, cfg = %+v", a.settingsForm.barkErr, a.cfg.Bark)
	}
}

func TestApplySettingsBarkClearsWhenEmpty(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.Bark = &bark.Config{Key: "old"}
	a.openSettings()
	a.settingsForm.barkInput = ""
	if !a.applySettingsBark() {
		t.Fatalf("applySettingsBark: %s", a.settingsForm.barkErr)
	}
	if a.cfg.Bark != nil {
		t.Fatalf("cfg.Bark = %+v", a.cfg.Bark)
	}
	waitSettings()
	saved, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Bark != nil {
		t.Fatalf("saved.Bark = %+v", saved.Bark)
	}
}

func TestTestBarkSendsThroughConfiguredServer(t *testing.T) {
	settingsFile(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()

	a := New("")
	done := make(chan struct{}, 1)
	a.post = func(fn func()) {
		fn()
		done <- struct{}{}
	}
	a.openSettings()
	a.settingsForm.barkInput = srv.URL + "/k1"
	if !a.applySettingsBark() {
		t.Fatalf("applySettingsBark: %s", a.settingsForm.barkErr)
	}
	a.testBark()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("test notification did not finish")
	}
	if a.settingsForm.barkTesting {
		t.Fatal("test still marked in flight")
	}
	if a.settingsForm.barkErr != "" || !strings.Contains(a.settingsForm.barkStatus, "已发送") {
		t.Fatalf("status = %q, err = %q", a.settingsForm.barkStatus, a.settingsForm.barkErr)
	}
	if got["device_key"] != "k1" || got["title"] != "jijm" {
		t.Fatalf("payload = %#v", got)
	}
}

func TestApplySettingsBarkCompletion(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.Bark = &bark.Config{Key: "k1"}
	a.openSettings()
	a.settingsForm.barkCompletion = false
	a.applySettingsBarkCompletion()
	if a.cfg.Bark == nil || a.cfg.Bark.CompletionEnabled() {
		t.Fatalf("cfg.Bark = %+v", a.cfg.Bark)
	}
	waitSettings()
	saved, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Bark == nil || saved.Bark.CompletionEnabled() {
		t.Fatalf("saved.Bark = %+v", saved.Bark)
	}
}

func TestApplySettingsBarkKeepsTheCompletionChoice(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	a.settingsForm.barkInput = "abc123"
	a.settingsForm.barkCompletion = false
	if !a.applySettingsBark() {
		t.Fatalf("applySettingsBark: %s", a.settingsForm.barkErr)
	}
	if a.cfg.Bark == nil || a.cfg.Bark.CompletionEnabled() {
		t.Fatalf("cfg.Bark = %+v", a.cfg.Bark)
	}
}
