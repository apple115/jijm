package remote

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/localsync"
)

type concurrentSyncTestBackend struct {
	*syncTestBackend
	mu             sync.Mutex
	concurrentCall int
	lastPolicy     localsync.Policy
}

func (b *concurrentSyncTestBackend) SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	b.concurrentCall++
	b.lastPolicy = policy
	b.mu.Unlock()
	b.SetSyncPolicy(deviceID, policy)
	return b.Sync(deviceID, messages)
}

func TestServerSyncRunsOffUIThreadWhenConcurrentBackend(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}

	hostStore := newMemorySyncStore("0123456789abcdef")
	applyTestOps(t, hostStore, "workspace", testWorkspaceOps(t, "host-device")...)
	backend := &concurrentSyncTestBackend{
		syncTestBackend: &syncTestBackend{
			fakeBackend: newFakeBackend(),
			engine:      localsync.New(hostStore, "0123456789abcdef", "host-device"),
		},
	}

	releaseUI := make(chan struct{})
	var closeOnce sync.Once
	unlockUI := func() { closeOnce.Do(func() { close(releaseUI) }) }
	t.Cleanup(unlockUI)

	srv := New(Config{
		Addr:      "127.0.0.1:0",
		Port:      DefaultPort,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
		Devices:   []Device{device},
		SyncEpoch: "epoch-test-1",
	}, backend, func(fn func()) {
		<-releaseUI
		fn()
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	clientStore := newMemorySyncStore("0123456789abcdef")
	clientEngine := localsync.New(clientStore, "0123456789abcdef", "client-device")
	hello, err := clientEngine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}

	payload, err := json.Marshal(map[string]any{
		"id":     int64(77),
		"method": "sync",
		"params": map[string]any{"messages": []localsync.Message{hello}},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, payload)

	raw, err := client.readFrame(500 * time.Millisecond)
	if err != nil {
		t.Fatalf("sync RPC blocked on stalled UI thread: %v", err)
	}
	var msg serverMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if !msg.OK {
		t.Fatalf("sync failed: %+v", msg.Error)
	}

	backend.mu.Lock()
	calls := backend.concurrentCall
	policy := backend.lastPolicy
	backend.mu.Unlock()
	if calls != 1 {
		t.Fatalf("SyncWithPolicy calls = %d, want 1", calls)
	}
	if policy.Epoch != "epoch-test-1" || policy.Trusted || !policy.BindAuthors {
		t.Fatalf("unexpected sync policy = %+v", policy)
	}
}

func TestCallUISkipsCallbackAfterTimeout(t *testing.T) {
	oldTimeout := uiCallTimeout
	uiCallTimeout = 30 * time.Millisecond
	t.Cleanup(func() { uiCallTimeout = oldTimeout })

	queue := make(chan func(), 4)
	srv := New(Config{}, newFakeBackend(), func(fn func()) {
		queue <- fn
	})

	var ran atomic.Bool
	if ok := srv.callUI(func() { ran.Store(true) }); ok {
		t.Fatal("callUI returned true before UI queue drained")
	}

	select {
	case fn := <-queue:
		fn()
	default:
		t.Fatal("expected queued UI callback")
	}
	if ran.Load() {
		t.Fatal("timed-out callUI callback still executed after timeout")
	}
}

func TestServerSlowCallUIDoesNotBlockConcurrentRPC(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}

	releaseUI := make(chan struct{})
	var closeOnce sync.Once
	unlockUI := func() { closeOnce.Do(func() { close(releaseUI) }) }
	t.Cleanup(unlockUI)

	backend := newFakeBackend()

	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) {
		go func() {
			<-releaseUI
			fn()
		}()
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	setModelReq, err := json.Marshal(map[string]any{
		"id":     int64(101),
		"method": "chat.set_model",
		"params": map[string]any{"chat_id": "chat-1", "value": "opus"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, setModelReq)

	pingReq, err := json.Marshal(map[string]any{
		"id":     int64(102),
		"method": "ping",
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, pingReq)

	raw, err := client.readFrame(500 * time.Millisecond)
	if err != nil {
		t.Fatalf("ping RPC blocked behind slow chat.set_model: %v", err)
	}
	var pingResp serverMessage
	if err := json.Unmarshal(raw, &pingResp); err != nil {
		t.Fatalf("decode ping response: %v", err)
	}
	if pingResp.ID != 102 || !pingResp.OK {
		t.Fatalf("unexpected first response: %+v", pingResp)
	}

	unlockUI()

	raw, err = client.readFrame(2 * time.Second)
	if err != nil {
		t.Fatalf("chat.set_model did not complete after releasing UI: %v", err)
	}
	var setModelResp serverMessage
	if err := json.Unmarshal(raw, &setModelResp); err != nil {
		t.Fatalf("decode chat.set_model response: %v", err)
	}
	if setModelResp.ID != 101 || !setModelResp.OK {
		t.Fatalf("unexpected chat.set_model response: %+v", setModelResp)
	}
}
