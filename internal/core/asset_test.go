package core

import "testing"

func TestNormalizeAssetURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"localhost:5173/checkout", "http://localhost:5173/checkout", false},
		{"127.0.0.1:8080/docs", "http://127.0.0.1:8080/docs", false},
		{"[::1]:3000", "http://[::1]:3000", false},
		{"10.8.0.14:9000/ui", "http://10.8.0.14:9000/ui", false},
		{"staging.pay.internal/admin", "https://staging.pay.internal/admin", false},
		{"http://example.com/a", "http://example.com/a", false},
		{"HTTPS://Example.com/b", "https://Example.com/b", false},
		{"//cdn.example.com/doc", "https://cdn.example.com/doc", false},
		{"", "", true},
		{"javascript:alert(1)", "", true},
		{"file:///etc/passwd", "", true},
		{"ftp://example.com", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeAssetURL(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeAssetURL(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("NormalizeAssetURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseRemoteEndpoint(t *testing.T) {
	cases := []struct {
		kind     AssetKind
		raw      string
		port     int
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{AssetKindRDP, "10.8.0.14", 0, "10.8.0.14", 3389, false},
		{AssetKindRDP, "rdp://win-srv.local:13389", 0, "win-srv.local", 13389, false},
		{AssetKindVNC, "10.8.0.22:5901", 0, "10.8.0.22", 5901, false},
		{AssetKindVNC, "vnc://[::1]:5902", 0, "::1", 5902, false},
		{AssetKindVNC, "mac-mini.tail.ts.net", 0, "mac-mini.tail.ts.net", 5900, false},
		{AssetKindRDP, "", 0, "", 0, true},
		{AssetKindRDP, "10.8.0.14:70000", 0, "", 0, true},
		{AssetKindRDP, "10.8.0.14:abc", 0, "", 0, true},
		{AssetKindVNC, "bad host", 0, "", 0, true},
	}
	for _, tc := range cases {
		h, p, err := ParseRemoteEndpoint(tc.kind, tc.raw, tc.port)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseRemoteEndpoint(%s, %q, %d) err=%v wantErr=%v", tc.kind, tc.raw, tc.port, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && (h != tc.wantHost || p != tc.wantPort) {
			t.Errorf("ParseRemoteEndpoint(%s, %q, %d) = (%q, %d), want (%q, %d)", tc.kind, tc.raw, tc.port, h, p, tc.wantHost, tc.wantPort)
		}
	}
}

func TestAssetHostHintAndDisplayTitle(t *testing.T) {
	if got := AssetHostHint("http://127.0.0.1:5173/checkout"); got != ":5173" {
		t.Fatalf("got %q, want :5173", got)
	}
	if got := AssetHostHint("http://localhost:8080/docs"); got != ":8080" {
		t.Fatalf("got %q, want :8080", got)
	}
	if got := AssetHostHint("https://staging.pay/admin"); got != "staging.pay" {
		t.Fatalf("got %q, want staging.pay", got)
	}
	a := Asset{URL: "http://127.0.0.1:5173/checkout"}
	if got := a.DisplayTitle(); got != "127.0.0.1:5173/checkout" {
		t.Fatalf("got %q, want 127.0.0.1:5173/checkout", got)
	}
	a.Title = "本地预览"
	if got := a.DisplayTitle(); got != "本地预览" {
		t.Fatalf("got %q, want 本地预览", got)
	}
	rdp := Asset{Kind: AssetKindRDP, Host: "10.8.0.14", Port: 3389}
	if got := rdp.DisplayTitle(); got != "10.8.0.14" {
		t.Fatalf("rdp default title got %q", got)
	}
	if got := rdp.RemoteHint(); got != "RDP" {
		t.Fatalf("rdp default hint got %q", got)
	}
	vnc := Asset{Kind: AssetKindVNC, Host: "10.8.0.22", Port: 5901}
	if got := vnc.RemoteHint(); got != "VNC :5901" {
		t.Fatalf("vnc custom port hint got %q", got)
	}
}

func TestNormalizeAssets(t *testing.T) {
	webID := NewAssetID()
	rdpID := NewAssetID()
	vncID := NewAssetID()
	got := NormalizeAssets([]Asset{
		{ID: webID, URL: "localhost:5173"}, // legacy empty kind defaults to web
		{ID: webID, URL: "https://dup.example"},
		{ID: "bad", URL: "https://bad.example"},
		{ID: NewAssetID(), URL: "javascript:void(0)"},
		{ID: rdpID, Kind: AssetKindRDP, Host: "10.8.0.14:3390", Username: " Administrator "},
		{ID: vncID, Kind: AssetKindVNC, Host: "10.8.0.22"},
		{ID: NewAssetID(), Kind: AssetKindRDP, Host: ""},
	})
	if len(got) != 3 {
		t.Fatalf("expected 3 normalized assets, got %#v", got)
	}
	if got[0].EffectiveKind() != AssetKindWeb || got[0].URL != "http://localhost:5173" {
		t.Fatalf("unexpected web asset: %#v", got[0])
	}
	if got[1].Kind != AssetKindRDP || got[1].Host != "10.8.0.14" || got[1].Port != 3390 || got[1].Username != "Administrator" {
		t.Fatalf("unexpected rdp asset: %#v", got[1])
	}
	if got[2].Kind != AssetKindVNC || got[2].Host != "10.8.0.22" || got[2].Port != 5900 {
		t.Fatalf("unexpected vnc asset: %#v", got[2])
	}
}
