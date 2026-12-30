package app

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	rd "jijm/internal/remotedesktop"
)

type memSecretStore struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{data: make(map[string]string)}
}

func (m *memSecretStore) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[key], nil
}

func (m *memSecretStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if value == "" {
		delete(m.data, key)
		return nil
	}
	m.data[key] = value
	return nil
}

func (m *memSecretStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

type fakeRDSession struct {
	mu          sync.Mutex
	closed      bool
	keys        []uint16
	releasedAll int
	cadCount    int
	clipboard   string
	resizedW    int
	resizedH    int
}

func (f *fakeRDSession) SendPointer(int, int, uint8)  {}
func (f *fakeRDSession) SendWheel(int, int, int, int) {}
func (f *fakeRDSession) SendKey(sc uint16, _ bool, _ uint32, down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if down {
		f.keys = append(f.keys, sc)
	}
}
func (f *fakeRDSession) SendUnicode(rune) {}
func (f *fakeRDSession) SendCAD() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cadCount++
}
func (f *fakeRDSession) Resize(w, h int, _ float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizedW, f.resizedH = w, h
}
func (f *fakeRDSession) SetClipboard(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = text
}
func (f *fakeRDSession) ReleaseAllKeys() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releasedAll++
}
func (f *fakeRDSession) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

type fakePresenter struct {
	scaleMode rd.ScaleMode
	closed    bool
}

func (p *fakePresenter) NativeView() uintptr                             { return 0 }
func (p *fakePresenter) PresentBGRA([]byte, int, int, int, rd.DirtyRect) {}
func (p *fakePresenter) SetScaleMode(m rd.ScaleMode)                     { p.scaleMode = m }
func (p *fakePresenter) SetBackingScale(float64)                         {}
func (p *fakePresenter) FrameSize() (int, int)                           { return 1280, 720 }
func (p *fakePresenter) FallbackBitmap() *ui.Bitmap                      { return nil }
func (p *fakePresenter) Close()                                          { p.closed = true }

func TestRemoteDesktopInlineCreateSecretsCertAndCleanup(t *testing.T) {
	a := newWebAssetTestApp(t)
	// Route submit through a queue drained below: with no window/frame loop
	// the default submitRaw drops callbacks, so OnCertPrompt would never land.
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	secrets := newMemSecretStore()
	a.assets.secrets = secrets

	var mu sync.Mutex
	var gotCfg rd.ConnectConfig
	var gotSession *fakeRDSession
	connected := make(chan struct{}, 2)

	mgr := a.remoteDesktop()
	mgr.newPresenter = func() rd.SurfacePresenter { return &fakePresenter{} }
	mgr.startRDP = func(cfg rd.ConnectConfig, _ rd.SurfacePresenter, cb rd.Callbacks) (rd.Session, error) {
		mu.Lock()
		gotCfg = cfg
		sess := &fakeRDSession{}
		gotSession = sess
		mu.Unlock()
		if cfg.TrustedCertFP == "" {
			cb.OnCertPrompt(rd.CertPrompt{
				Host:        cfg.Host,
				Port:        cfg.Port,
				Fingerprint: "aa:bb:cc",
				Subject:     cfg.Host,
			})
			return sess, nil
		}
		cb.OnState(rd.StateConnected, "")
		connected <- struct{}{}
		return sess, nil
	}

	proj := Project{ID: "proj-ops", Name: "ops", Path: t.TempDir()}
	a.projects = append(a.projects, proj)
	a.newChatForProject(proj.ID)
	chat := a.active()

	// Create RDP asset via inline sidebar form.
	a.openAssetInlineAddForChat(chat.meta.ID, core.AssetKindRDP)
	a.assets.inline.host = "10.0.0.8:3390"
	a.assets.inline.username = `CORP\Administrator`
	a.assets.inline.password = "s3cr3t!"
	a.assets.inline.title = "Prod Win"
	a.submitWebAssetInline()

	if len(a.assets.items) != 1 {
		t.Fatalf("expected 1 asset, got %d", len(a.assets.items))
	}
	asset := a.assets.items[0]
	if asset.Kind != core.AssetKindRDP || asset.Host != "10.0.0.8" || asset.Port != 3390 || asset.Domain != "CORP" || asset.Username != "Administrator" {
		t.Fatalf("unexpected saved RDP asset: %+v", asset)
	}
	if a.assets.inline.password != "" {
		t.Fatalf("plaintext password was not cleared from inline form")
	}
	if pw, _ := secrets.Get(assetSecretKey(asset.ID)); pw != "s3cr3t!" {
		t.Fatalf("expected password in Keychain store, got %q", pw)
	}

	// Wait briefly for async startRDP goroutine to emit cert prompt.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case fn := <-posted:
			fn()
			continue
		default:
		}
		if e := a.remoteDesktopEntry(asset.ID); e != nil && e.certPrompt != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	entry := a.remoteDesktopEntry(asset.ID)
	if entry == nil || entry.certPrompt == nil || entry.certPrompt.Fingerprint != "aa:bb:cc" {
		t.Fatalf("expected pending cert prompt, got %+v", entry)
	}

	// Accept cert -> stores trusted fingerprint and reconnects.
	a.acceptRemoteDesktopCert(asset.ID)
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reconnect after trusting cert")
	}
	mu.Lock()
	if gotCfg.TrustedCertFP != "aa:bb:cc" || gotCfg.Password != "s3cr3t!" {
		t.Fatalf("unexpected reconnect cfg: %+v", gotCfg)
	}
	sess := gotSession
	mu.Unlock()

	// Wait for submit() to apply StateConnected.
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		select {
		case fn := <-posted:
			fn()
			continue
		default:
		}
		if e := a.remoteDesktopEntry(asset.ID); e != nil && e.state == rd.StateConnected && e.session != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Verify Cmd+C remaps to Ctrl+C (scancode 0x1D + 0x2E).
	a.setRemoteDesktopFocus(asset.ID, true)
	if !a.remoteDesktopFocused() {
		t.Fatal("expected remoteDesktopFocused() == true")
	}
	handled := a.handleRemoteDesktopKey(asset.ID, ui.KeyEvent{Key: ui.KeyC, Code: ui.CodeKeyC, Mods: ui.Cmd}, true)
	if !handled {
		t.Fatal("expected Cmd+C to be handled by remote desktop")
	}
	sess.mu.Lock()
	keys := append([]uint16(nil), sess.keys...)
	sess.mu.Unlock()
	if len(keys) != 2 || keys[0] != 0x1D || keys[1] != 0x2E {
		t.Fatalf("expected Ctrl(0x1D)+C(0x2E), got %x", keys)
	}

	// Local reserved shortcut Cmd+\ should NOT be consumed.
	if a.handleRemoteDesktopKey(asset.ID, ui.KeyEvent{Key: ui.KeyBackslash, Code: ui.CodeBackslash, Mods: ui.Cmd}, true) {
		t.Fatal("Cmd+\\ must remain a local app shortcut")
	}

	// Deleting the asset must close the session and remove the Keychain secret.
	a.deleteWebAsset(asset.ID)
	if pw, _ := secrets.Get(assetSecretKey(asset.ID)); pw != "" {
		t.Fatalf("expected password deleted from Keychain, got %q", pw)
	}
	sess.mu.Lock()
	closed := sess.closed
	sess.mu.Unlock()
	if !closed {
		t.Fatal("expected remote desktop session closed on asset delete")
	}
}
