package remote

import (
	"strings"
	"testing"
	"time"
)

type engineEnvFakeBackend struct {
	*fakeBackend
	got []EngineEnvRequest
}

func (b *engineEnvFakeBackend) EngineEnv(req EngineEnvRequest) EngineEnvResult {
	b.got = append(b.got, req)
	return EngineEnvResult{Entries: []EngineEnvEntryView{{
		Key: req.Key, Enabled: true, Applied: true,
	}}}
}

func TestServeStreamEngineEnvRPCReachesBackendWithoutEchoingValue(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	backend := &engineEnvFakeBackend{fakeBackend: newFakeBackend()}
	srv := New(Config{Devices: []Device{device}}, backend, func(fn func()) { fn() })
	t.Cleanup(srv.Stop)
	client, _ := dialStream(t, srv, device, randomNonce())

	msg := client.request(EngineEnvMethod, map[string]any{
		"action": "set", "key": "OPENCODE_API_KEY", "value": "top-secret-value", "engines": []string{"pi"},
	})
	if !msg.OK {
		t.Fatalf("engine.env response not OK: %+v", msg)
	}
	if len(backend.got) != 1 {
		t.Fatalf("backend calls = %d, want 1", len(backend.got))
	}
	got := backend.got[0]
	if got.Action != "set" || got.Key != "OPENCODE_API_KEY" || got.Value != "top-secret-value" || len(got.Engines) != 1 || got.Engines[0] != "pi" {
		t.Fatalf("backend request = %+v", got)
	}
	if strings.Contains(string(msg.Data), "top-secret-value") {
		t.Fatal("engine.env response leaked the secret value")
	}
}

func TestServeStreamEngineEnvRPCUnsupportedBackend(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	client, _ := dialStream(t, srv, device, randomNonce())
	msg := client.request(EngineEnvMethod, map[string]any{"action": "list"})
	if msg.OK {
		t.Fatalf("engine.env on unsupported backend = %+v, want error", msg)
	}
	_ = time.Now()
}
