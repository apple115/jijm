package hostcore

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

func TestSynchronousConfigSaveSupersedesPendingWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mobile.json")
	h := NewHost(Deps{Path: func() string { return path }})
	h.writer = localstore.NewAsyncFileWriter(time.Hour)
	h.Config.Enabled = true
	h.SaveConfigAsync()
	h.Config.Enabled = false
	if err := h.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	if err := h.FlushConfig(t.Context()); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled {
		t.Fatal("an earlier asynchronous write re-enabled mobile access")
	}
}

type fakeAsyncServer struct {
	connected int32
	collects  atomic.Int32
	flushes   atomic.Int32
	sync      atomic.Int32
	flushed   chan struct{}
}

func (f *fakeAsyncServer) Start() error { return nil }
func (f *fakeAsyncServer) Stop()        {}

func (f *fakeAsyncServer) Publish() { f.sync.Add(1) }

func (f *fakeAsyncServer) Notice(string, bool) {}

func (f *fakeAsyncServer) NotifiesDeviceSeen() bool { return true }

func (f *fakeAsyncServer) Connected() int { return int(atomic.LoadInt32(&f.connected)) }

func (f *fakeAsyncServer) SetDevices([]remote.Device) {}

func (f *fakeAsyncServer) Devices() []remote.Device { return nil }

func (f *fakeAsyncServer) PairingURI(string, string, []string) (string, error) { return "", nil }

func (f *fakeAsyncServer) SetRelay(string, string) {}

func (f *fakeAsyncServer) ServeStream(remote.StreamConn, string, func()) {}

func (f *fakeAsyncServer) CollectPublish() core.PublishBatch {
	f.collects.Add(1)
	return &remote.PublishBatch{}
}

func (f *fakeAsyncServer) FlushPublish(core.PublishBatch) {
	f.flushes.Add(1)
	select {
	case f.flushed <- struct{}{}:
	default:
	}
}

func TestHostPublishesThroughCollectAndFlush(t *testing.T) {
	srv := &fakeAsyncServer{connected: 1, flushed: make(chan struct{}, 1)}
	ui := make(chan func(), 8)
	h := NewHost(Deps{
		Path:      func() string { return "" },
		Backend:   func() remote.Backend { return nil },
		Post:      func(fn func()) { fn() },
		RunOnUI:   func(fn func()) { ui <- fn },
		NewServer: func(remote.Config, remote.Backend, func(func())) Server { return srv },
	})
	h.Config.Port = remote.DefaultPort
	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(h.Stop)

	deadline := time.After(3 * time.Second)
	for srv.flushes.Load() == 0 {
		select {
		case fn := <-ui:
			fn()
		case <-srv.flushed:
		case <-deadline:
			t.Fatal("no publish batch was flushed")
		}
	}
	if srv.collects.Load() == 0 {
		t.Fatal("the batch was flushed without a UI-thread collection")
	}
	if srv.sync.Load() != 0 {
		t.Fatal("the async server was published synchronously")
	}

	before := srv.flushes.Load()
	h.PublishSoon()
	for srv.flushes.Load() == before {
		select {
		case fn := <-ui:
			fn()
		case <-srv.flushed:
		case <-deadline:
			t.Fatal("PublishSoon produced no batch")
		}
	}
}

type gateServer struct {
	fakeAsyncServer
	release chan struct{}
}

func (g *gateServer) CollectPublish() core.PublishBatch {
	g.collects.Add(1)
	<-g.release
	return &remote.PublishBatch{}
}

func TestHostPublishKeepsWakeDuringBusyCollect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &gateServer{fakeAsyncServer: fakeAsyncServer{connected: 1}, release: make(chan struct{})}
		ui := make(chan func(), 8)
		h := NewHost(Deps{RunOnUI: func(fn func()) { ui <- fn }})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		if len(ui) != 1 {
			t.Fatalf("initial collect posted %d owner callbacks, want 1", len(ui))
		}

		h.PublishSoon()
		synctest.Wait()

		fn := <-ui
		go fn()
		time.Sleep(3 * publishFloor)
		synctest.Wait()
		if done := srv.collects.Load(); done != 1 {
			t.Fatalf("collects while gated = %d, want 1", done)
		}

		close(srv.release)
		synctest.Wait()
		if got := srv.flushes.Load(); got != 1 {
			t.Fatalf("flushes = %d, want 1", got)
		}
		if len(ui) != 1 {
			t.Fatalf("the wake sent during the busy collect was lost: %d pending collects", len(ui))
		}
		fn = <-ui
		fn()
		synctest.Wait()
		if got := srv.flushes.Load(); got != 2 {
			t.Fatalf("flushes after the wake = %d, want 2", got)
		}
	})
}

func TestHostPublishCoalescesRapidWakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &fakeAsyncServer{connected: 1}
		ui := make(chan func(), 8)
		h := NewHost(Deps{RunOnUI: func(fn func()) { ui <- fn }})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		fn := <-ui
		fn()
		synctest.Wait()
		if got := srv.collects.Load(); got != 1 {
			t.Fatalf("initial collects = %d, want 1", got)
		}

		for range 5 {
			h.PublishSoon()
		}
		synctest.Wait()
		if got := srv.collects.Load(); got != 1 {
			t.Fatalf("rapid wakes forced %d collects inside the floor", got-1)
		}
		time.Sleep(publishFloor)
		synctest.Wait()
		if len(ui) != 1 {
			t.Fatalf("coalesced wakes posted %d collects, want 1", len(ui))
		}
		fn = <-ui
		fn()
		synctest.Wait()
		if got := srv.collects.Load(); got != 2 {
			t.Fatalf("collects after the floor = %d, want 2", got)
		}
	})
}

func TestHostWakePublishWakesFromAnotherGoroutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &fakeAsyncServer{connected: 1}
		ui := make(chan func(), 8)
		h := NewHost(Deps{RunOnUI: func(fn func()) { ui <- fn }})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		fn := <-ui
		fn()
		synctest.Wait()
		if got := srv.collects.Load(); got != 1 {
			t.Fatalf("initial collects = %d, want 1", got)
		}

		done := make(chan struct{})
		go func() {
			for range 5 {
				h.WakePublish()
			}
			close(done)
		}()
		<-done
		synctest.Wait()
		if got := srv.collects.Load(); got != 1 {
			t.Fatalf("off-loop wakes forced %d collects inside the floor", got-1)
		}
		time.Sleep(publishFloor)
		synctest.Wait()
		if len(ui) != 1 {
			t.Fatalf("coalesced wakes posted %d collects, want 1", len(ui))
		}
		fn = <-ui
		fn()
		synctest.Wait()
		if got := srv.collects.Load(); got != 2 {
			t.Fatalf("collects after the floor = %d, want 2", got)
		}
	})
}

func TestHostWakePublishNeverPublishesOnTheCallersThread(t *testing.T) {
	srv := &fakeSyncServer{}
	h := NewHost(Deps{})
	h.Server = srv
	h.WakePublish()
	if got := srv.publishes.Load(); got != 0 {
		t.Fatalf("WakePublish on a sync server = %d publishes, want 0", got)
	}
}

func TestHostPublishFallsBackWhileConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &fakeAsyncServer{connected: 1}
		ui := make(chan func(), 16)
		h := NewHost(Deps{RunOnUI: func(fn func()) { ui <- fn }})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		fn := <-ui
		fn()
		synctest.Wait()

		time.Sleep(publishFallback - publishFloor)
		synctest.Wait()
		if len(ui) != 0 {
			t.Fatalf("fallback fired early: %d pending collects", len(ui))
		}
		time.Sleep(publishFloor)
		synctest.Wait()
		if len(ui) != 1 {
			t.Fatalf("fallback collect = %d, want 1", len(ui))
		}
	})
}

func TestHostPublishAlwaysCollectsThroughTheOwnerLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &fakeAsyncServer{connected: 1}
		var ownerCalls atomic.Int32
		h := NewHost(Deps{RunOnUI: func(fn func()) {
			ownerCalls.Add(1)
			fn()
		}})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		if srv.collects.Load() == 0 {
			t.Fatal("the background publication did not run")
		}
		if n := ownerCalls.Load(); n == 0 {
			t.Fatal("the publish collected off the owner loop")
		}
		h.PublishSoon()
		time.Sleep(publishFloor)
		synctest.Wait()
		if srv.flushes.Load() == 0 {
			t.Fatal("PublishSoon did not wake the background publication")
		}
	})
}

type activityServer struct {
	fakeAsyncServer
	changes chan struct{}
	checks  atomic.Int32
}

func (s *activityServer) Connected() int {
	s.checks.Add(1)
	return s.fakeAsyncServer.Connected()
}

func (s *activityServer) ConnectionChanges() <-chan struct{} { return s.changes }

func TestHostPublishSleepsUntilAConnectionArrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &activityServer{changes: make(chan struct{}, 1)}
		h := NewHost(Deps{RunOnUI: func(fn func()) { fn() }})
		h.Server = srv
		h.StartPublish()
		defer h.Stop()
		synctest.Wait()
		checks := srv.checks.Load()
		time.Sleep(10 * publishFallback)
		synctest.Wait()
		if got := srv.checks.Load(); got != checks {
			t.Fatalf("idle publish checked connection count %d times", got-checks)
		}

		atomic.StoreInt32(&srv.connected, 1)
		srv.changes <- struct{}{}
		time.Sleep(2 * publishFloor)
		synctest.Wait()
		if srv.flushes.Load() == 0 {
			t.Fatal("publish did not wake when a device connected")
		}

		atomic.StoreInt32(&srv.connected, 0)
		srv.changes <- struct{}{}
		synctest.Wait()
		checks = srv.checks.Load()
		time.Sleep(10 * publishFallback)
		synctest.Wait()
		if got := srv.checks.Load(); got != checks {
			t.Fatalf("publish kept checking after the last device left: %d checks", got-checks)
		}
	})
}

func TestHostPublishFallsBackForSyncServers(t *testing.T) {
	srv := &fakeSyncServer{}
	h := NewHost(Deps{
		Path:      func() string { return "" },
		Backend:   func() remote.Backend { return nil },
		Post:      func(fn func()) { fn() },
		RunOnUI:   func(fn func()) { fn() },
		NewServer: func(remote.Config, remote.Backend, func(func())) Server { return srv },
	})
	h.Config.Port = remote.DefaultPort
	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(h.Stop)
	h.PublishSoon()
	if srv.publishes.Load() != 1 {
		t.Fatalf("PublishSoon on a sync server = %d publishes, want 1", srv.publishes.Load())
	}
}

type fakeSyncServer struct{ publishes atomic.Int32 }

func (f *fakeSyncServer) Start() error { return nil }
func (f *fakeSyncServer) Stop()        {}

func (f *fakeSyncServer) Publish() { f.publishes.Add(1) }

func (f *fakeSyncServer) Notice(string, bool) {}

func (f *fakeSyncServer) Connected() int { return 0 }

func (f *fakeSyncServer) SetDevices([]remote.Device) {}

func (f *fakeSyncServer) Devices() []remote.Device { return nil }

func (f *fakeSyncServer) PairingURI(string, string, []string) (string, error) { return "", nil }

func (f *fakeSyncServer) SetRelay(string, string) {}

func (f *fakeSyncServer) ServeStream(remote.StreamConn, string, func()) {}
