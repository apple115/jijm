package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// Mobile projection limits (spec 8.2, 9.5).
const (
	remoteChatItems        = 200
	remoteChatTextLimit    = 16 << 10
	remoteToolSummaryLimit = 2 << 10
	remoteTerminalLimit    = 64 << 10
	remotePreviewRunes     = 120
)

// Snapshot projects the desktop's in-memory state for the mobile client.
// It is called on the UI thread and performs no I/O.
func (a *App) Snapshot() remote.Snapshot {
	snapshot := remote.Snapshot{Version: a.state.Seq}
	snapshot.Chats = make([]remote.ChatSummary, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		updated := c.meta.Updated
		if updated == 0 {
			updated = c.meta.Created * 1000
		}
		status, needsApproval := remoteChatStatus(c, a.runs)
		snapshot.Chats = append(snapshot.Chats, remote.ChatSummary{
			ID:            c.meta.ID,
			Title:         c.meta.Title,
			ProjectID:     c.meta.ProjectID,
			ProjectName:   a.remoteProjectName(c.meta.ProjectID),
			UpdatedMS:     updated,
			Preview:       remoteChatPreview(c.items),
			Status:        status,
			NeedsApproval: needsApproval,
			RunIDs:        remoteChatRunIDs(c.meta.ID, a.runs),
		})
	}
	snapshot.Runs = make([]remote.RunSummary, 0, len(a.runs))
	for _, r := range a.runs {
		snapshot.Runs = append(snapshot.Runs, remote.RunSummary{
			ID:         r.ID,
			Terminal:   r.Terminal,
			Kind:       r.Kind,
			ProjectID:  r.Project,
			ChatID:     r.ChatID,
			Host:       r.Host,
			Name:       r.Name,
			Cwd:        r.Cwd,
			State:      r.State,
			Status:     r.Status,
			StatusKind: r.StatusKind,
			StatusMsg:  r.StatusMsg,
			Turn:       int(r.Turn),
			CreatedMS:  int64(r.CreatedMS),
			FinishedMS: int64(r.FinishedMS),
		})
	}
	snapshot.Projects = make([]remote.ProjectSummary, 0, len(a.projects))
	for _, p := range a.projects {
		snapshot.Projects = append(snapshot.Projects, remote.ProjectSummary{
			ID:      p.ID,
			Name:    p.Name,
			Machine: p.Host(),
			Path:    p.Path,
		})
	}
	return snapshot
}

// Chat returns the projection of one open chat, capped at 200 items and the
// protocol's per-field limits.
func (a *App) Chat(chatID string) (remote.ChatSnapshot, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSnapshot{}, remote.ErrUnknownChat
	}
	start := 0
	truncated := false
	if len(c.items) > remoteChatItems {
		start = len(c.items) - remoteChatItems
		truncated = true
	}
	items := make([]remote.ChatItem, 0, len(c.items)-start)
	for _, item := range c.items[start:] {
		items = append(items, remoteChatItem(item))
	}
	return remote.ChatSnapshot{
		Version:   uint64(c.itemsRev),
		Items:     items,
		Truncated: truncated,
	}, nil
}

// SubscribeChat replays a chat's transcript if this process has not tried
// yet. The replay reads the transcript in the background.
func (a *App) SubscribeChat(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !a.historyTried[chatID] {
		a.replayChatHistory(c)
	}
	return nil
}

// Send delivers a message from the phone. It never writes the desktop
// draft.
func (a *App) Send(chatID, text string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	return a.sendToChat(c, text)
}

// sendToChat queues one text turn for a specific chat without touching the
// composer draft.
func (a *App) sendToChat(c *chatState, text string) error {
	text = strings.TrimSpace(text)
	if c == nil || a.chatByID(c.meta.ID) != c {
		return remote.ErrUnknownChat
	}
	if text == "" {
		return nil
	}
	a.adoptLegacyOrch(c)
	if c.sending {
		return remote.ErrBusy
	}
	if c.orch == nil && a.runCtx == nil {
		return remote.ErrNotReady
	}
	c.busyNotified = false
	a.sendTurn(c, text, nil)
	return nil
}

// NewChat creates a chat in the project (or the current one when empty) and
// returns its id. The desktop switches to it, which is acceptable because
// the same person is operating both.
func (a *App) NewChat(projectID string) (string, error) {
	if a.stopping || a.runCtx == nil {
		return "", remote.ErrNotReady
	}
	a.newChatForProject(strings.TrimSpace(projectID))
	c := a.active()
	if c == nil {
		return "", remote.ErrNotReady
	}
	return c.meta.ID, nil
}

// ResolveApproval answers a pending permission card.
func (a *App) ResolveApproval(chatID string, permissionID int, allow bool) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for _, item := range c.items {
		if item.Kind != ChatPermission || item.PermissionID != permissionID ||
			item.PermissionState != permissionPending {
			continue
		}
		if _, ok := c.orch.(interface{ DecidePermission(int, bool) error }); !ok {
			return remote.ErrUnsupported
		}
		a.decidePermission(c, item, allow)
		return nil
	}
	return remote.ErrStale
}

// Interrupt validates a run on the UI thread and starts the hc interrupt in
// the background, exactly like the run card's button.
func (a *App) Interrupt(runID string) error {
	r, ok := a.runByID(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	if a.workerRPC() == nil {
		return remote.ErrNotReady
	}
	if a.workerBusy(r.ID) {
		return nil
	}
	a.interruptRun(r)
	return nil
}

// Terminal returns the latest cached terminal projection and whether a read
// is in flight. The returned Address is empty when hc is unavailable, which
// the server maps to not_ready.
func (a *App) Terminal(runID string) (remote.TerminalText, bool) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || (a.hc == nil && a.hcWorker == nil) {
		return remote.TerminalText{}, false
	}
	text := remote.TerminalText{Address: r.Terminal}
	if out := a.outputs[r.Terminal]; out != nil {
		text.Text = truncateUTF8(out.Text, remoteTerminalLimit)
		text.Complete = out.Complete
		if !out.At.IsZero() {
			text.AtMS = out.At.UnixMilli()
		}
	}
	return text, a.reading[r.Terminal]
}

// RequestTerminal schedules a background terminal.read for a subscribed run.
// readLater keeps at most one read in flight per address.
func (a *App) RequestTerminal(runID string) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || a.hc == nil {
		return
	}
	a.readLater(r.Terminal, historyLines)
}

// remoteProjectName resolves the display name of a chat's project.
func (a *App) remoteProjectName(projectID string) string {
	if projectID == "" {
		return ""
	}
	if p, ok := a.projectByID(projectID); ok {
		return p.Name
	}
	return ""
}

// remoteChatStatus maps a chat's runs and pending permissions onto the
// mobile status vocabulary.
func remoteChatStatus(c *chatState, runs []Run) (string, bool) {
	needsApproval := false
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending {
			needsApproval = true
			break
		}
	}
	anyRun, live, working, blocked := false, false, false, false
	for _, r := range runs {
		if r.ChatID != c.meta.ID {
			continue
		}
		anyRun = true
		if r.State != "live" {
			continue
		}
		live = true
		switch r.Status {
		case "working":
			working = true
		case "blocked":
			blocked = true
		}
	}
	switch {
	case needsApproval || blocked:
		return "blocked", needsApproval
	case working:
		return "running", false
	case live:
		return "idle", false
	case anyRun:
		return "done", false
	default:
		return "idle", false
	}
}

// remoteChatRunIDs lists the runs attached to one chat.
func remoteChatRunIDs(chatID string, runs []Run) []string {
	ids := make([]string, 0, 2)
	seen := make(map[string]bool)
	for _, r := range runs {
		if r.ChatID != chatID || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		ids = append(ids, r.ID)
	}
	return ids
}

// remoteChatPreview is the last displayable text in a chat, at most
// remotePreviewRunes runes.
func remoteChatPreview(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(items[i].Text)
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > remotePreviewRunes {
			return string(r[:remotePreviewRunes])
		}
		return text
	}
	return ""
}

// remoteChatItem maps one row, applying the mobile field limits.
func remoteChatItem(item ChatItem) remote.ChatItem {
	return remote.ChatItem{
		ID:              item.ID,
		Kind:            string(item.Kind),
		Text:            truncateUTF8(item.Text, remoteChatTextLimit),
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      item.ToolDetail,
		ToolSummary:     truncateUTF8(item.ToolSummary, remoteToolSummaryLimit),
		ToolDone:        item.ToolDone,
		ToolOK:          item.ToolOK,
		ToolUnknown:     item.ToolUnknown,
		PermissionID:    item.PermissionID,
		PermissionState: item.PermissionState,
		PermissionNote:  item.PermissionNote,
		PermissionError: item.PermissionError,
		HasImages:       len(item.Images) > 0,
	}
}

// truncateUTF8 cuts s to at most limit bytes without splitting a rune.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// mobileConfig is the persisted mobile listener configuration (spec 8.3).
// The certificate and each device's PSK are only generated on first enable
// or pairing and then kept in this file, so the phone can reconnect after
// a desktop restart without pairing again.
type mobileConfig struct {
	Enabled bool            `json:"enabled"`
	Port    int             `json:"port"`
	CertPEM string          `json:"cert_pem"`
	KeyPEM  string          `json:"key_pem"`
	Devices []remote.Device `json:"devices"`
}

// mobileServerAPI is the listener surface the app drives. The real
// implementation is remote.Server; tests replace it through newMobileServer
// so they never bind a socket.
type mobileServerAPI interface {
	Start() error
	Stop()
	Publish()
	Connected() int
	SetDevices([]remote.Device)
	Devices() []remote.Device
	PairingURI(deviceID, deviceName string, hosts []string) (string, error)
}

// newMobileServer is the test seam for the listener.
var newMobileServer = func(cfg remote.Config, backend remote.Backend, post func(func())) mobileServerAPI {
	return remote.New(cfg, backend, post)
}

// mobilePairingState is the pairing modal's state. The URI contains the
// device PSK, so it is never logged, notified, or persisted anywhere but
// mobile.json (spec 8.3).
type mobilePairingState struct {
	open         bool
	deviceName   string
	deviceID     string
	uri          string
	qr           ui.ImageSource
	resetConfirm bool
	err          string
}

const mobilePublishEvery = 100 * time.Millisecond

var (
	errMobilePortLocked = errors.New("已配对设备时不能修改端口，请先移除全部配对设备")
	errMobilePortRange  = fmt.Errorf("端口必须在 %d–%d 之间", remote.MinPort, remote.MaxPort)
)

// mobilePath returns mobile.json's location: an explicit JIJM_MOBILE, else
// next to settings.json in the platform's config directory. Deriving it
// from settingsPath keeps test runs inside their temporary config.
func mobilePath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_MOBILE")); p != "" {
		return p
	}
	settings := settingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "mobile.json")
}

// loadMobileConfig installs mobile.json. A missing file is a first run and
// leaves the listener disabled; a damaged file falls back to defaults and
// reports one notice.
func (a *App) loadMobileConfig() {
	cfg := mobileConfig{Port: remote.DefaultPort}
	path := mobilePath()
	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := json.Unmarshal(raw, &cfg); err != nil {
				cfg = mobileConfig{Port: remote.DefaultPort}
				a.notify("移动端配置损坏，已使用默认值", true)
			}
		case !os.IsNotExist(err):
			a.notify("无法读取移动端配置，已使用默认值", true)
		}
	}
	if cfg.Port == 0 {
		cfg.Port = remote.DefaultPort
	}
	if cfg.Devices == nil {
		cfg.Devices = []remote.Device{}
	}
	a.mobile = cfg
}

// saveMobileConfig writes mobile.json atomically with mode 0600. It holds
// each device's PSK, so the file is private.
func (a *App) saveMobileConfig() error {
	path := mobilePath()
	if path == "" {
		return nil
	}
	cfg := a.mobile
	if cfg.Devices == nil {
		cfg.Devices = []remote.Device{}
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mobile-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// startMobile binds the listener and records that the person enabled it.
// Callers on the settings path run it directly; generating one certificate
// and binding one socket are short, and the spec asks the toggle to report
// a listen failure inline (spec 8.4). It is a ruling recorded in the
// ledger: unlike Backend calls, this is a user action, not connection I/O.
func (a *App) startMobile() error {
	if a.mobileServer != nil {
		return nil
	}
	cfg := a.mobile
	if cfg.Port == 0 {
		cfg.Port = remote.DefaultPort
	}
	if err := validateMobilePort(cfg.Port); err != nil {
		a.mobileLastError = err.Error()
		return err
	}
	if cfg.CertPEM == "" || cfg.KeyPEM == "" {
		certPEM, keyPEM, err := remote.GenerateCertificate()
		if err != nil {
			a.mobileLastError = err.Error()
			return err
		}
		cfg.CertPEM, cfg.KeyPEM = string(certPEM), string(keyPEM)
	}
	srv := newMobileServer(remote.Config{
		Port:    cfg.Port,
		CertPEM: []byte(cfg.CertPEM),
		KeyPEM:  []byte(cfg.KeyPEM),
		Devices: append([]remote.Device(nil), cfg.Devices...),
	}, a, a.submit)
	if err := srv.Start(); err != nil {
		cfg.Enabled = false
		a.mobile = cfg
		a.mobileLastError = err.Error()
		_ = a.saveMobileConfig()
		return err
	}
	cfg.Enabled = true
	a.mobile = cfg
	a.mobileServer = srv
	a.mobileHostAddrs = a.mobileHosts()
	a.mobileLastError = ""
	if err := a.saveMobileConfig(); err != nil {
		srv.Stop()
		a.mobileServer = nil
		a.mobile.Enabled = false
		a.mobileLastError = err.Error()
		return err
	}
	a.startMobilePublish()
	a.refreshMobilePairing()
	return nil
}

// stopMobile closes the listener but leaves the saved enabled flag alone:
// quitting jijm must not disable the phone's automatic reconnect. Disabling
// goes through setMobileEnabled, which clears the flag and saves.
func (a *App) stopMobile() {
	if a.mobilePublishStop != nil {
		close(a.mobilePublishStop)
		a.mobilePublishStop = nil
	}
	if a.mobileServer != nil {
		a.mobileServer.Stop()
		a.mobileServer = nil
	}
	a.mobilePairing.open = false
	a.mobilePairing.uri = ""
	a.mobilePairing.qr = nil
}

// setMobileEnabled is the settings toggle. Enabling starts the listener and
// persists enabled=true only after the bind succeeds; a failure keeps the
// toggle off and leaves the error for the settings row.
func (a *App) setMobileEnabled(on bool) error {
	if on {
		return a.startMobile()
	}
	a.stopMobile()
	a.mobile.Enabled = false
	a.mobileLastError = ""
	return a.saveMobileConfig()
}

// startMobileIfEnabled restores the listener after a launch when the person
// had enabled it. A failed restore keeps the switch off and reports why.
func (a *App) startMobileIfEnabled() {
	if !a.mobile.Enabled || a.mobileServer != nil {
		return
	}
	if err := a.startMobile(); err != nil {
		a.mobile.Enabled = false
		a.mobileLastError = err.Error()
		_ = a.saveMobileConfig()
		a.notify("移动端监听失败："+err.Error(), true)
	}
}

// startMobilePublish runs the 100ms publish tick on the UI thread. Publish
// only reads in-memory state and compares encoded bytes (spec 8.2).
func (a *App) startMobilePublish() {
	srv := a.mobileServer
	if srv == nil {
		return
	}
	stop := make(chan struct{})
	a.mobilePublishStop = stop
	go func() {
		ticker := time.NewTicker(mobilePublishEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.submit(srv.Publish)
			}
		}
	}()
}

// mobileListening reports whether the listener is bound.
func (a *App) mobileListening() bool { return a.mobileServer != nil }

// mobileConnectedCount is the number of live phone connections.
func (a *App) mobileConnectedCount() int {
	if a.mobileServer == nil {
		return 0
	}
	return a.mobileServer.Connected()
}

// mobileHosts lists the addresses the phone should try, LAN first and the
// simulator's loopback last (spec 9.1).
func (a *App) mobileHosts() []string {
	seen := map[string]bool{}
	hosts := make([]string, 0, 4)
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP.IsLoopback() || ipNet.IP.To4() == nil {
				continue
			}
			host := ipNet.IP.String()
			if seen[host] {
				continue
			}
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	hosts = append(hosts, "127.0.0.1")
	return hosts
}

// setMobilePort validates and applies a new listen port. A paired phone
// retries its saved port, so the port is locked until every device is
// removed (spec 8.4). A running listener restarts on the new port.
func (a *App) setMobilePort(port int) error {
	if err := validateMobilePort(port); err != nil {
		return err
	}
	if len(a.mobile.Devices) > 0 {
		return errMobilePortLocked
	}
	wasRunning := a.mobileServer != nil
	if wasRunning {
		a.stopMobile()
	}
	a.mobile.Port = port
	if !wasRunning {
		return a.saveMobileConfig()
	}
	return a.startMobile()
}

// mobileLastSeenLabel is the device list's quiet last-seen cell.
func mobileLastSeenLabel(ms int64) string {
	if ms <= 0 {
		return "未连接"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

func validateMobilePort(port int) error {
	if port < remote.MinPort || port > remote.MaxPort {
		return errMobilePortRange
	}
	return nil
}

// openMobilePairing shows the pairing modal. With an existing device it
// reuses the last one so the QR is shown immediately; otherwise the person
// presses 新建设备 to create the first one.
func (a *App) openMobilePairing() {
	p := &a.mobilePairing
	p.open = true
	if strings.TrimSpace(p.deviceName) == "" {
		p.deviceName = "iPhone"
	}
	p.resetConfirm = false
	p.err = ""
	if a.mobileServer == nil {
		p.err = "先启用移动端连接"
		p.uri = ""
		p.qr = nil
		return
	}
	if len(a.mobile.Devices) > 0 {
		p.deviceID = a.mobile.Devices[len(a.mobile.Devices)-1].ID
	}
	a.refreshMobilePairing()
}

// newMobileDevice creates the device that the current QR will pair. The
// device record exists on the server before the phone connects, so the PSK
// in the URI is already trusted.
func (a *App) newMobileDevice() error {
	name := strings.TrimSpace(a.mobilePairing.deviceName)
	if name == "" {
		name = "iPhone"
	}
	device, err := remote.NewDevice(name)
	if err != nil {
		a.mobilePairing.err = err.Error()
		return err
	}
	a.mobile.Devices = append(a.mobile.Devices, device)
	a.mobilePairing.deviceID = device.ID
	a.mobilePairing.resetConfirm = false
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(a.mobile.Devices)
	}
	if err := a.saveMobileConfig(); err != nil {
		a.mobilePairing.err = err.Error()
		return err
	}
	a.refreshMobilePairing()
	return nil
}

// refreshMobilePairing rebuilds the URI and QR for the selected device. The
// URI is derived on demand and never cached outside the modal state.
func (a *App) refreshMobilePairing() {
	p := &a.mobilePairing
	p.uri = ""
	p.qr = nil
	p.err = ""
	if a.mobileServer == nil {
		return
	}
	var device remote.Device
	found := false
	for _, d := range a.mobile.Devices {
		if d.ID == p.deviceID {
			device, found = d, true
			break
		}
	}
	if !found {
		return
	}
	a.mobileHostAddrs = a.mobileHosts()
	uri, err := a.mobileServer.PairingURI(device.ID, device.Name, a.mobileHostAddrs)
	if err != nil {
		p.err = err.Error()
		return
	}
	png, err := qrcode.Encode(uri, qrcode.Medium, 512)
	if err != nil {
		p.err = err.Error()
		return
	}
	src, err := ui.DecodeImage(png)
	if err != nil {
		p.err = err.Error()
		return
	}
	p.uri = uri
	p.qr = src
}

// removeMobileDevice forgets one paired phone and closes its connections on
// the next handshake; the server's device list is updated in place.
func (a *App) removeMobileDevice(id string) error {
	kept := make([]remote.Device, 0, len(a.mobile.Devices))
	for _, d := range a.mobile.Devices {
		if d.ID != id {
			kept = append(kept, d)
		}
	}
	a.mobile.Devices = kept
	if a.mobilePairing.deviceID == id {
		a.mobilePairing.deviceID = ""
	}
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(a.mobile.Devices)
	}
	if err := a.saveMobileConfig(); err != nil {
		return err
	}
	a.refreshMobilePairing()
	return nil
}

// resetMobilePairing removes every device. The modal asks for confirmation
// before calling this.
func (a *App) resetMobilePairing() {
	a.mobile.Devices = []remote.Device{}
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(nil)
	}
	a.mobilePairing.deviceID = ""
	a.mobilePairing.uri = ""
	a.mobilePairing.qr = nil
	a.mobilePairing.resetConfirm = false
	a.mobilePairing.err = ""
	_ = a.saveMobileConfig()
}
