package app

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/i18n"
	rd "jijm/internal/remotedesktop"
	"jijm/internal/remotedesktop/vnc"
)

const (
	remoteDesktopIdleDisconnectAfter = 10 * time.Minute
	remoteDesktopMaxLiveSessions     = 2
	remoteDesktopResizeDebounce      = 250 * time.Millisecond
)

type remoteDesktopCertPrompt struct {
	Fingerprint string
	Subject     string
	PreviousFP  string
	Mismatch    bool
}

type remoteDesktopEntry struct {
	assetID       string
	kind          core.AssetKind
	state         rd.State
	err           string
	certPrompt    *remoteDesktopCertPrompt
	userDraft     string
	passwordDraft string
	showPassword  bool

	presenter    rd.SurfacePresenter
	session      rd.Session
	scaleMode    rd.ScaleMode
	rawModifiers bool

	remoteW         int
	remoteH         int
	viewW           float32
	viewH           float32
	backingScale    float64
	lastResizeW     int
	lastResizeH     int
	lastResizeScale float64
	frameRev        uint64

	buttons      uint8
	pointerX     int
	pointerY     int
	lastMoveSent time.Time
	focused      bool
	lastUsed     time.Time
	resizeTimer  *time.Timer
	connSeq      uint64
}

type remoteDesktopManager struct {
	entries      map[string]*remoteDesktopEntry
	idleTimer    *time.Timer
	focusedID    string
	startRDP     func(rd.ConnectConfig, rd.SurfacePresenter, rd.Callbacks) (rd.Session, error)
	startVNC     func(rd.ConnectConfig, rd.SurfacePresenter, rd.Callbacks) (rd.Session, error)
	newPresenter func() rd.SurfacePresenter
}

func (a *App) remoteDesktop() *remoteDesktopManager {
	if a.assets.rd == nil {
		a.assets.rd = &remoteDesktopManager{
			entries: make(map[string]*remoteDesktopEntry),
			startRDP: func(cfg rd.ConnectConfig, p rd.SurfacePresenter, cb rd.Callbacks) (rd.Session, error) {
				return rd.StartRDPSession(cfg, p, cb)
			},
			startVNC: func(cfg rd.ConnectConfig, p rd.SurfacePresenter, cb rd.Callbacks) (rd.Session, error) {
				return vnc.StartSession(cfg, p, cb)
			},
			newPresenter: rd.NewSurfacePresenter,
		}
	}
	if a.assets.rd.entries == nil {
		a.assets.rd.entries = make(map[string]*remoteDesktopEntry)
	}
	return a.assets.rd
}

func trustedRDPCertKey(host string, port int) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if port <= 0 {
		port = core.DefaultPortForKind(core.AssetKindRDP)
	}
	return host + ":" + strconv.Itoa(port)
}

func (a *App) restoreTrustedRDPCerts(certs map[string]string) {
	if len(certs) == 0 {
		a.assets.trustedRDPCerts = nil
		return
	}
	out := make(map[string]string, len(certs))
	for k, v := range certs {
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.ToLower(strings.TrimSpace(v))
		if k != "" && v != "" {
			out[k] = v
		}
	}
	a.assets.trustedRDPCerts = out
}

func (a *App) trustedRDPCert(host string, port int) string {
	if len(a.assets.trustedRDPCerts) == 0 {
		return ""
	}
	return a.assets.trustedRDPCerts[trustedRDPCertKey(host, port)]
}

func (a *App) trustRDPCert(host string, port int, fingerprint string) {
	key := trustedRDPCertKey(host, port)
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if key == "" || fp == "" {
		return
	}
	if a.assets.trustedRDPCerts == nil {
		a.assets.trustedRDPCerts = make(map[string]string)
	}
	a.assets.trustedRDPCerts[key] = fp
	snapshot := make(map[string]string, len(a.assets.trustedRDPCerts))
	for k, v := range a.assets.trustedRDPCerts {
		snapshot[k] = v
	}
	queueSettings(func(s *settingsState) {
		s.TrustedRDPCerts = snapshot
	})
}

func (a *App) remoteDesktopEntry(id string) *remoteDesktopEntry {
	if a.assets.rd == nil {
		return nil
	}
	return a.assets.rd.entries[id]
}

func (a *App) ensureRemoteDesktopEntry(asset core.Asset) *remoteDesktopEntry {
	mgr := a.remoteDesktop()
	entry := mgr.entries[asset.ID]
	if entry == nil {
		entry = &remoteDesktopEntry{
			assetID:      asset.ID,
			kind:         asset.EffectiveKind(),
			state:        rd.StateDisconnected,
			scaleMode:    rd.ScaleFit,
			backingScale: 2.0,
		}
		mgr.entries[asset.ID] = entry
	}
	entry.kind = asset.EffectiveKind()
	if entry.userDraft == "" && asset.Username != "" {
		if asset.Domain != "" {
			entry.userDraft = asset.Domain + `\` + asset.Username
		} else {
			entry.userDraft = asset.Username
		}
	}
	entry.lastUsed = time.Now()
	return entry
}

func (a *App) remoteDesktopFocused() bool {
	if a.assets.rd == nil || a.assets.activeID == "" {
		return false
	}
	if a.assets.rd.focusedID != a.assets.activeID {
		return false
	}
	entry := a.assets.rd.entries[a.assets.activeID]
	return entry != nil && entry.focused && entry.state == rd.StateConnected
}

func releaseRemoteDesktopInput(entry *remoteDesktopEntry) {
	if entry == nil {
		return
	}
	buttons := entry.buttons
	entry.buttons = 0
	if entry.session == nil {
		return
	}
	if buttons != 0 {
		entry.session.SendPointer(entry.pointerX, entry.pointerY, 0)
	}
	entry.session.ReleaseAllKeys()
}

// releaseAllRemoteDesktopInput lifts every remote key and mouse button when
// the app loses keyboard focus (Cmd+Tab, clicking another app, hiding the
// window). macOS does not deliver the key-up events for keys held across
// that switch, so without this the remote machine keeps them stuck down.
func (a *App) releaseAllRemoteDesktopInput() {
	if a.assets.rd == nil {
		return
	}
	for _, entry := range a.assets.rd.entries {
		releaseRemoteDesktopInput(entry)
	}
}

func (a *App) setRemoteDesktopFocus(id string, focused bool) {
	mgr := a.remoteDesktop()
	entry := mgr.entries[id]
	if entry == nil {
		return
	}
	if entry.focused == focused {
		return
	}
	entry.focused = focused
	if focused {
		mgr.focusedID = id
	} else {
		if mgr.focusedID == id {
			mgr.focusedID = ""
		}
		releaseRemoteDesktopInput(entry)
	}
}

func (a *App) ensureRemoteDesktopOpen(asset core.Asset) {
	entry := a.ensureRemoteDesktopEntry(asset)
	if entry.state == rd.StateDisconnected && entry.certPrompt == nil && entry.err == "" {
		a.connectRemoteDesktopAsset(asset.ID)
	}
}

func (a *App) connectRemoteDesktopAsset(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok || !asset.IsRemoteDesktop() {
		return
	}
	mgr := a.remoteDesktop()
	entry := a.ensureRemoteDesktopEntry(asset)

	// Tear down any existing session cleanly before starting a new one.
	a.closeRemoteDesktopSessionLocked(entry)

	entry.connSeq++
	seq := entry.connSeq
	entry.state = rd.StateConnecting
	entry.err = ""
	entry.certPrompt = nil
	entry.lastUsed = time.Now()

	if entry.presenter == nil {
		entry.presenter = mgr.newPresenter()
		entry.presenter.SetScaleMode(entry.scaleMode)
		if entry.backingScale > 0 {
			entry.presenter.SetBackingScale(entry.backingScale)
		}
	}

	password, err := a.loadAssetPassword(asset.ID)
	if err != nil {
		entry.state = rd.StateError
		entry.err = i18n.Tf("Keychain: %s", "钥匙串错误：%s", err.Error())
		a.publishUI()
		return
	}

	vw, vh, scale := a.resolveRemoteDesktopMetrics(entry)
	entry.backingScale = scale
	entry.presenter.SetBackingScale(scale)
	w, h := remoteDesktopPhysicalSize(vw, vh, scale)
	entry.lastResizeW = w
	entry.lastResizeH = h
	entry.lastResizeScale = scale

	proto := rd.ProtocolRDP
	if asset.EffectiveKind() == core.AssetKindVNC {
		proto = rd.ProtocolVNC
	}
	cfg := rd.ConnectConfig{
		Protocol:      proto,
		Host:          asset.Host,
		Port:          asset.EffectivePort(),
		Username:      asset.Username,
		Domain:        asset.Domain,
		Password:      password,
		Width:         w,
		Height:        h,
		Scale:         scale,
		TrustedCertFP: a.trustedRDPCert(asset.Host, asset.EffectivePort()),
	}

	presenter := entry.presenter
	cb := rd.Callbacks{
		OnState: func(state rd.State, message string) {
			a.submit(func() {
				cur := a.remoteDesktopEntry(id)
				if cur == nil || cur.connSeq != seq {
					return
				}
				// Don't overwrite a pending cert prompt with a trailing disconnect.
				if cur.certPrompt != nil && state == rd.StateDisconnected {
					return
				}
				cur.state = state
				if state == rd.StateError && message != "" {
					cur.err = message
				} else if state == rd.StateConnected {
					cur.err = ""
					cur.certPrompt = nil
				}
				a.publishUI()
			})
		},
		OnFrame: func(fw, fh int) {
			a.submit(func() {
				cur := a.remoteDesktopEntry(id)
				if cur == nil || cur.connSeq != seq {
					return
				}
				sizeChanged := cur.remoteW != fw || cur.remoteH != fh
				cur.remoteW = fw
				cur.remoteH = fh
				if cur.presenter != nil && cur.presenter.NativeView() == 0 {
					cur.frameRev++
					a.publishUI()
				} else if sizeChanged {
					a.publishUI()
				}
			})
		},
		OnCertPrompt: func(prompt rd.CertPrompt) {
			a.submit(func() {
				cur := a.remoteDesktopEntry(id)
				if cur == nil || cur.connSeq != seq {
					return
				}
				cur.certPrompt = &remoteDesktopCertPrompt{
					Fingerprint: prompt.Fingerprint,
					Subject:     prompt.Subject,
					PreviousFP:  prompt.PreviousFP,
					Mismatch:    prompt.Mismatch,
				}
				cur.state = rd.StateDisconnected
				cur.err = ""
				a.publishUI()
			})
		},
		OnClipboard: func(text string) {
			a.submit(func() {
				if a.uiCtx != nil && text != "" {
					a.uiCtx.WriteClipboard(text)
				}
			})
		},
	}

	starter := mgr.startRDP
	if proto == rd.ProtocolVNC {
		starter = mgr.startVNC
	}
	a.publishUI()

	go func() {
		sess, startErr := starter(cfg, presenter, cb)
		a.submit(func() {
			cur := a.remoteDesktopEntry(id)
			if cur == nil || cur.connSeq != seq {
				if sess != nil {
					_ = sess.Close()
				}
				return
			}
			if startErr != nil {
				cur.state = rd.StateError
				cur.err = startErr.Error()
				a.publishUI()
				return
			}
			cur.session = sess
			a.reclaimRemoteDesktopSessions(time.Now())
			a.publishUI()
		})
	}()
}

func (a *App) retryRemoteDesktopWithPassword(id string) {
	a.syncBindings()
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	if asset, idx, ok := a.webAssetByID(id); ok && asset.EffectiveKind() == core.AssetKindRDP {
		domain, user := splitDomainUser(entry.userDraft)
		if user != asset.Username || domain != asset.Domain {
			asset.Username = user
			asset.Domain = domain
			a.assets.items[idx] = asset
			a.syncUpsertWebAsset(asset)
		}
	}
	if draft := entry.passwordDraft; draft != "" {
		if err := a.saveAssetPassword(id, draft); err != nil {
			entry.err = i18n.Tf("Save failed: %s", "保存失败：%s", err.Error())
			a.publishUI()
			return
		}
		entry.passwordDraft = ""
		a.syncBindings()
	}
	a.connectRemoteDesktopAsset(id)
}

func (a *App) acceptRemoteDesktopCert(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	entry := a.remoteDesktopEntry(id)
	if entry == nil || entry.certPrompt == nil {
		return
	}
	fp := entry.certPrompt.Fingerprint
	entry.certPrompt = nil
	a.trustRDPCert(asset.Host, asset.EffectivePort(), fp)
	a.connectRemoteDesktopAsset(id)
}

func (a *App) rejectRemoteDesktopCert(id string) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	entry.certPrompt = nil
	entry.state = rd.StateDisconnected
	entry.err = i18n.T("Cert rejected", "证书已拒")
	a.publishUI()
}

func (a *App) reconnectRemoteDesktopAsset(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok || !asset.IsRemoteDesktop() {
		return
	}
	if a.assets.activeID != id {
		a.openWebAsset(id)
	}
	a.connectRemoteDesktopAsset(id)
}

func (a *App) closeRemoteDesktopSessionLocked(entry *remoteDesktopEntry) {
	if entry == nil {
		return
	}
	if entry.resizeTimer != nil {
		entry.resizeTimer.Stop()
		entry.resizeTimer = nil
	}
	if entry.session != nil {
		_ = entry.session.Close()
		entry.session = nil
	}
	entry.buttons = 0
	entry.focused = false
	if a.assets.rd != nil && a.assets.rd.focusedID == entry.assetID {
		a.assets.rd.focusedID = ""
	}
}

func (a *App) disconnectRemoteDesktopAsset(id string) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	entry.connSeq++
	a.closeRemoteDesktopSessionLocked(entry)
	if entry.presenter != nil {
		entry.presenter.Close()
		entry.presenter = nil
	}
	entry.state = rd.StateDisconnected
	entry.certPrompt = nil
	entry.err = ""
	a.scheduleRemoteDesktopIdleTimer(time.Now())
	a.publishUI()
}

func (a *App) destroyRemoteDesktopSession(id string) {
	if a.assets.rd == nil {
		return
	}
	entry := a.assets.rd.entries[id]
	if entry == nil {
		return
	}
	entry.connSeq++
	a.closeRemoteDesktopSessionLocked(entry)
	if entry.presenter != nil {
		entry.presenter.Close()
		entry.presenter = nil
	}
	delete(a.assets.rd.entries, id)
	a.scheduleRemoteDesktopIdleTimer(time.Now())
}

func (a *App) noteRemoteDesktopInactive(id string, now time.Time) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	entry.lastUsed = now
	a.setRemoteDesktopFocus(id, false)
}

func (a *App) reclaimRemoteDesktopSessions(now time.Time) bool {
	if a.assets.rd == nil {
		return false
	}
	type liveItem struct {
		id       string
		lastUsed time.Time
	}
	var inactive []liveItem
	liveCount := 0
	for id, entry := range a.assets.rd.entries {
		if entry == nil || (entry.session == nil && entry.state != rd.StateConnecting) {
			continue
		}
		liveCount++
		if id == a.assets.activeID {
			continue
		}
		inactive = append(inactive, liveItem{id: id, lastUsed: entry.lastUsed})
	}
	slices.SortFunc(inactive, func(x, y liveItem) int {
		return x.lastUsed.Compare(y.lastUsed)
	})
	changed := false
	for _, item := range inactive {
		overCap := liveCount > remoteDesktopMaxLiveSessions
		idleTooLong := !item.lastUsed.IsZero() && now.Sub(item.lastUsed) >= remoteDesktopIdleDisconnectAfter
		if !overCap && !idleTooLong {
			continue
		}
		if entry := a.assets.rd.entries[item.id]; entry != nil {
			entry.connSeq++
			a.closeRemoteDesktopSessionLocked(entry)
			if entry.presenter != nil {
				entry.presenter.Close()
				entry.presenter = nil
			}
			entry.state = rd.StateDisconnected
			entry.err = ""
			liveCount--
			changed = true
		}
	}
	a.scheduleRemoteDesktopIdleTimer(now)
	return changed
}

func (a *App) scheduleRemoteDesktopIdleTimer(now time.Time) {
	if a.assets.rd == nil {
		return
	}
	if a.assets.rd.idleTimer != nil {
		a.assets.rd.idleTimer.Stop()
		a.assets.rd.idleTimer = nil
	}
	var nextWake time.Time
	for id, entry := range a.assets.rd.entries {
		if entry == nil || (entry.session == nil && entry.state != rd.StateConnecting) || id == a.assets.activeID {
			continue
		}
		last := entry.lastUsed
		if last.IsZero() {
			last = now
			entry.lastUsed = now
		}
		due := last.Add(remoteDesktopIdleDisconnectAfter)
		if nextWake.IsZero() || due.Before(nextWake) {
			nextWake = due
		}
	}
	if nextWake.IsZero() {
		return
	}
	delay := max(time.Until(nextWake), time.Second)
	a.assets.rd.idleTimer = time.AfterFunc(delay, func() {
		a.submit(func() {
			if a.reclaimRemoteDesktopSessions(time.Now()) {
				a.publishUI()
			}
		})
	})
}

func (a *App) sendRemoteDesktopCAD(id string) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil || entry.session == nil || entry.state != rd.StateConnected {
		return
	}
	entry.session.SendCAD()
}

func (a *App) toggleRemoteDesktopScaleMode(id string) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	if entry.scaleMode == rd.ScaleFit {
		entry.scaleMode = rd.ScaleNative
	} else {
		entry.scaleMode = rd.ScaleFit
	}
	if entry.presenter != nil {
		entry.presenter.SetScaleMode(entry.scaleMode)
	}
	a.publishUI()
}

func (a *App) toggleRemoteDesktopRawModifiers(id string) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil {
		return
	}
	entry.rawModifiers = !entry.rawModifiers
	a.publishUI()
}

func remoteDesktopPhysicalSize(viewW, viewH float32, scale float64) (int, int) {
	if scale < 1 {
		scale = 1
	}
	if scale > 2 {
		scale = 2
	}
	pw := int(math.Round(float64(viewW) * scale))
	ph := int(math.Round(float64(viewH) * scale))
	if pw < 640 {
		pw = 640
	} else if pw > 3840 {
		pw = 3840
	}
	if ph < 480 {
		ph = 480
	} else if ph > 2160 {
		ph = 2160
	}
	// MS-RDPEDISP requires even monitor width; align both to even pixels.
	pw &^= 1
	ph &^= 1
	return pw, ph
}

func (a *App) resolveRemoteDesktopMetrics(entry *remoteDesktopEntry) (float32, float32, float64) {
	scale := entry.backingScale
	if a.uiCtx != nil {
		if sc := float64(a.uiCtx.Scale().Peek()); sc >= 1 {
			scale = sc
		}
	}
	if scale < 1 {
		scale = 1
	}
	if scale > 2 {
		scale = 2
	}
	if entry.viewW >= 100 && entry.viewH >= 100 {
		return entry.viewW, entry.viewH, scale
	}
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Peek()
		vw := sz.Width - a.sidebarWidth - 24
		vh := sz.Height - 16
		if vw >= 320 && vh >= 240 {
			return vw, vh, scale
		}
	}
	return 1440, 900, scale
}

func (a *App) scheduleRemoteDesktopResize(id string, w, h float32, scale float64) {
	entry := a.remoteDesktopEntry(id)
	if entry == nil || w < 100 || h < 100 {
		return
	}
	if scale < 1 {
		scale = 1
	}
	if scale > 2 {
		scale = 2
	}
	entry.viewW = w
	entry.viewH = h
	entry.backingScale = scale
	if entry.presenter != nil {
		entry.presenter.SetBackingScale(scale)
	}
	if entry.kind != core.AssetKindRDP || entry.session == nil || entry.state != rd.StateConnected {
		return
	}
	targetW, targetH := remoteDesktopPhysicalSize(w, h, scale)
	dw := targetW - entry.lastResizeW
	if dw < 0 {
		dw = -dw
	}
	dh := targetH - entry.lastResizeH
	if dh < 0 {
		dh = -dh
	}
	if dw <= 2 && dh <= 2 && math.Abs(scale-entry.lastResizeScale) < 0.05 {
		return
	}
	if entry.resizeTimer != nil {
		entry.resizeTimer.Stop()
	}
	targetScale := scale
	entry.resizeTimer = time.AfterFunc(remoteDesktopResizeDebounce, func() {
		a.submit(func() {
			cur := a.remoteDesktopEntry(id)
			if cur == nil || cur.session == nil || cur.state != rd.StateConnected {
				return
			}
			cur.lastResizeW = targetW
			cur.lastResizeH = targetH
			cur.lastResizeScale = targetScale
			cur.session.Resize(targetW, targetH, targetScale)
		})
	})
}

func (a *App) openRemoteDesktopExternal(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok || !asset.IsRemoteDesktop() {
		return
	}
	if asset.EffectiveKind() == core.AssetKindVNC {
		target := fmt.Sprintf("vnc://%s:%d", asset.Host, asset.EffectivePort())
		_ = openLocalPath(target)
		return
	}
	// Write a minimal .rdp file without passwords so Windows App / Microsoft Remote Desktop opens it.
	var sb strings.Builder
	fmt.Fprintf(&sb, "full address:s:%s:%d\r\n", asset.Host, asset.EffectivePort())
	if asset.Username != "" {
		user := asset.Username
		if asset.Domain != "" {
			user = asset.Domain + `\` + user
		}
		fmt.Fprintf(&sb, "username:s:%s\r\n", user)
	}
	sb.WriteString("prompt for credentials:i:1\r\n")
	sb.WriteString("smart sizing:i:1\r\n")
	path := filepath.Join(os.TempDir(), "jijm-"+asset.ID+".rdp")
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		a.notify(err.Error(), true)
		return
	}
	_ = openLocalPath(path)
}
