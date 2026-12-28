package hostcore

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

type Server interface {
	Start() error
	Stop()
	Publish()
	Notice(text string, isError bool)
	Connected() int
	SetDevices([]model.Device)
	Devices() []model.Device
	PairingURI(deviceID, deviceName string, hosts []string) (string, error)
	SetRelay(relayURL, room string)
	ServeStream(stream core.StreamConn, remoteAddr string, closeFn func())
}

type Relay interface {
	Start(serve func(stream core.StreamConn, remoteAddr string, closeFn func())) error
	Stop()
	Connected() bool
	LastError() string
}

type Deps struct {
	Path          func() string
	Backend       func() core.Backend
	Post          func(func())
	RunOnUI       func(func())
	Notice        func(text string, isError bool)
	Invalidate    func()
	AfterStart    func()
	Identity      func() (workspaceID, hostID, hostKind string)
	Version       func() string
	NewServer     func(core.RemoteConfig, core.Backend, func(func())) Server
	SSHLogs       model.SSHLogsPort
	NewRelay      func(core.RelayConfig, func(string, ...any)) Relay
	RestoreDelays func() []time.Duration
	Logf          func(string, ...any)
}

type Host struct {
	Config          Config
	Server          Server
	Relay           Relay
	RelayErr        string
	LastError       string
	RestoreTimer    *time.Timer
	RestoreGen      int
	RestoreAttempts int
	Loaded          bool
	HostAddrs       []string

	deps   Deps
	writer core.AsyncFileWriter
	pump   atomic.Pointer[publishPump]
}

type asyncPublisher interface {
	CollectPublish() core.PublishBatch
	FlushPublish(core.PublishBatch)
}

type publishPump struct {
	stop    chan struct{}
	wake    chan struct{}
	batches chan core.PublishBatch
	mu      sync.Mutex
	busy    bool
	pending bool
	last    time.Time
}

var (
	ErrPortLocked     = errors.New("已配对设备时不能修改端口，请先移除全部配对设备")
	ErrRelayURLNeeded = errors.New("请先填写中转地址")
	ErrRelayHTTPS     = errors.New("中转地址必须是 https:// 开头")
	// ErrRelayOnlyNeedsRelay fails relay-only mode closed: with no direct
	// listener to fall back on, an incomplete relay must not start the host.
	ErrRelayOnlyNeedsRelay = errors.New("仅中转模式需要先启用完整的中转（relay 的 url、room 和 host_key 都不能缺）")
)

const (
	publishFloor    = 40 * time.Millisecond
	publishFallback = time.Second
)

func NewHost(deps Deps) *Host {
	if deps.NewServer == nil {
		deps.NewServer = func(cfg core.RemoteConfig, backend core.Backend, post func(func())) Server {
			if pairedServerFactory == nil {
				return nil
			}
			return pairedServerFactory.NewServer(cfg, backend, post, deps.SSHLogs)
		}
	}
	if deps.NewRelay == nil {
		deps.NewRelay = func(cfg core.RelayConfig, logf func(string, ...any)) Relay {
			if pairedServerFactory == nil {
				return nil
			}
			return pairedServerFactory.NewRelay(cfg, logf)
		}
	}
	if deps.RunOnUI == nil {
		deps.RunOnUI = deps.Post
	}
	if deps.RestoreDelays == nil {
		deps.RestoreDelays = func() []time.Duration {
			return []time.Duration{time.Second, 3 * time.Second, 10 * time.Second, 30 * time.Second}
		}
	}
	return &Host{Config: Default(), deps: deps}
}

func (h *Host) fileWriter() core.AsyncFileWriter {
	if h.writer == nil {
		h.writer = makeAsyncFileWriter(200 * time.Millisecond)
	}
	return h.writer
}

func (h *Host) LoadConfig() {
	if h.Loaded {
		return
	}
	h.Loaded = true
	cfg := Default()
	path := h.deps.Path()
	if path != "" {
		raw, err := h.fileWriter().ReadPendingOrDisk(path)
		switch {
		case err == nil:
			decoded, decodeErr := Decode(raw)
			if decodeErr != nil {
				h.notice("移动端配置损坏，已使用默认值", true)
				cfg = Default()
			} else {
				cfg = decoded
			}
		case !os.IsNotExist(err):
			h.notice("无法读取移动端配置，已使用默认值", true)
		}
	}
	h.Config = cfg
}

func (h *Host) notice(text string, isError bool) {
	if h.deps.Notice != nil {
		h.deps.Notice(text, isError)
	}
}

func (h *Host) SaveConfig() error {
	return h.saveConfig(h.Config)
}

func (h *Host) saveConfig(cfg Config) error {
	path := h.deps.Path()
	if path == "" {
		return nil
	}
	if h.writer != nil {
		_ = h.writer.Flush(context.Background())
	}
	return Save(path, cfg)
}

func (h *Host) SaveConfigAsync() {
	path := h.deps.Path()
	if path == "" {
		return
	}
	data, err := Encode(h.Config)
	if err != nil {
		return
	}
	h.fileWriter().Write(path, data, fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o755,
		NoSync:  true,
	}, false)
}

func (h *Host) FlushConfig(ctx context.Context) error {
	return h.fileWriter().Flush(ctx)
}

func (h *Host) SetEnabled(on bool) error {
	if on {
		return h.Start()
	}
	h.Stop()
	h.Config.Enabled = false
	h.LastError = ""
	return h.SaveConfig()
}

func (h *Host) Start() error {
	if h.Server != nil {
		return nil
	}
	// Engine credentials stored on this host, if any, join the process
	// environment before any engine subprocess spawns. Absent store is a
	// no-op; a corrupt one must not block serving.
	_ = ApplyEngineEnv()
	cfg := h.Config
	if cfg.Port == 0 {
		cfg.Port = model.DefaultPort
	}
	if err := ValidatePort(cfg.Port); err != nil {
		h.LastError = err.Error()
		return err
	}
	if err := cfg.ensureCertificate(); err != nil {
		h.LastError = err.Error()
		return err
	}
	relayURL, room := cfg.Relay.endpoint()
	workspaceID, hostID, hostKind := h.workspaceIdentity()
	version := ""
	if h.deps.Version != nil {
		version = h.deps.Version()
	}
	logf := h.deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var srv Server
	srv = h.deps.NewServer(core.RemoteConfig{
		Port:        cfg.Port,
		CertPEM:     []byte(cfg.CertPEM),
		KeyPEM:      []byte(cfg.KeyPEM),
		Devices:     append([]model.Device(nil), cfg.Devices...),
		Hosts:       h.Hosts,
		Version:     version,
		Logf:        logf,
		RelayURL:    relayURL,
		Room:        room,
		WorkspaceID: workspaceID,
		HostID:      hostID,
		HostKind:    hostKind,
		OnDeviceSeen: func() {
			h.deps.Post(func() {
				if h.Server == srv && h.SyncLastSeen() && h.deps.Invalidate != nil {
					h.deps.Invalidate()
				}
			})
		},
		OnPublishInterest: func() {
			h.deps.Post(func() {
				if h.Server == srv {
					h.PublishSoon()
				}
			})
		},
	}, h.deps.Backend(), h.deps.Post)
	// Relay-only hosts never bind the direct listener: in a TCP-only-egress
	// environment that bind is at best wasted, at worst (UDP refused) the
	// thing that keeps the relay from ever starting. ServeStream, which the
	// relay feeds, does not depend on the listener having been bound.
	var startErr error
	switch {
	case cfg.Relay.Only && !cfg.Relay.complete():
		startErr = ErrRelayOnlyNeedsRelay
	case !cfg.Relay.Only:
		startErr = srv.Start()
	}
	if startErr != nil {
		cfg.Enabled = false
		h.Config = cfg
		h.LastError = startErr.Error()
		_ = h.SaveConfig()
		return startErr
	}
	cfg.Enabled = true
	h.Config = cfg
	h.Server = srv
	h.HostAddrs = h.Hosts()
	h.LastError = ""
	if err := h.SaveConfig(); err != nil {
		srv.Stop()
		h.Server = nil
		h.Config.Enabled = false
		h.LastError = err.Error()
		return err
	}
	if err := h.StartRelay(); err != nil {
		h.notice("中转连接失败："+err.Error(), true)
	}
	h.StartPublish()
	if h.deps.AfterStart != nil {
		h.deps.AfterStart()
	}
	return nil
}

func (h *Host) workspaceIdentity() (string, string, string) {
	if h.deps.Identity != nil {
		workspaceID, hostID, hostKind := h.deps.Identity()
		if workspaceID != "" {
			return workspaceID, hostID, hostKind
		}
	}
	return "", "", ""
}

func (h *Host) Stop() {
	h.CancelRestore()
	h.StopRelay()
	if pump := h.pump.Swap(nil); pump != nil {
		close(pump.stop)
	}
	if h.Server != nil {
		h.Server.Stop()
		h.Server = nil
	}
}

func (h *Host) Listening() bool { return h.Server != nil }

func (h *Host) ConnectedCount() int {
	if h.Server == nil {
		return 0
	}
	return h.Server.Connected()
}

func (h *Host) Notice(text string, isError bool) {
	if h.Server != nil {
		h.Server.Notice(text, isError)
	}
}

func (h *Host) SetPort(port int) error {
	if err := ValidatePort(port); err != nil {
		return err
	}
	if len(h.Config.Devices) > 0 {
		return ErrPortLocked
	}
	wasRunning := h.Server != nil
	if wasRunning {
		h.Stop()
	}
	h.Config.Port = port
	if !wasRunning {
		return h.SaveConfig()
	}
	return h.Start()
}

func (h *Host) StartIfEnabled() {
	if !h.Config.Enabled || h.Server != nil {
		return
	}
	if h.RestoreTimer != nil || h.RestoreAttempts > 0 {
		return
	}
	h.RestoreGen++
	h.restoreTry(h.RestoreGen)
}

func (h *Host) restoreTry(gen int) {
	if gen != h.RestoreGen {
		return
	}
	h.RestoreTimer = nil
	if h.Server != nil || !h.Config.Enabled {
		return
	}
	first := h.RestoreAttempts == 0
	err := h.Start()
	if err == nil {
		h.RestoreAttempts = 0
		return
	}
	h.Config.Enabled = true
	h.LastError = err.Error()
	_ = h.SaveConfig()
	if first {
		h.notice("移动端监听失败："+err.Error(), true)
	} else if h.deps.Logf != nil {
		h.deps.Logf("mobile listener restore retry failed: %v", err)
	}
	h.scheduleRestore(gen)
}

func (h *Host) scheduleRestore(gen int) {
	if gen != h.RestoreGen || h.Server != nil || !h.Config.Enabled {
		return
	}
	delays := h.deps.RestoreDelays()
	if h.RestoreAttempts >= len(delays) {
		return
	}
	delay := delays[h.RestoreAttempts]
	h.RestoreAttempts++
	h.RestoreTimer = time.AfterFunc(delay, func() {
		h.deps.Post(func() { h.restoreTry(gen) })
	})
}

func (h *Host) CancelRestore() {
	h.RestoreGen++
	if h.RestoreTimer != nil {
		h.RestoreTimer.Stop()
		h.RestoreTimer = nil
	}
	h.RestoreAttempts = 0
}

func (h *Host) StartPublish() {
	srv := h.Server
	if srv == nil {
		return
	}
	pump := &publishPump{
		stop: make(chan struct{}), wake: make(chan struct{}, 1), batches: make(chan core.PublishBatch, 1),
	}
	h.pump.Store(pump)
	if pub, ok := srv.(asyncPublisher); ok {
		go h.flushPublishes(srv, pub, pump)
		go h.collectPublishes(srv, pub, pump)
		return
	}
	go func() {
		ticker := time.NewTicker(publishFallback)
		defer ticker.Stop()
		for {
			select {
			case <-pump.stop:
				return
			case <-ticker.C:
				if srv.Connected() == 0 {
					continue
				}
				h.deps.RunOnUI(func() {
					srv.Publish()
					if h.SyncLastSeen() && h.deps.Invalidate != nil {
						h.deps.Invalidate()
					}
				})
			}
		}
	}()
}

func (h *Host) PublishSoon() {
	srv := h.Server
	if srv == nil {
		return
	}
	if _, ok := srv.(asyncPublisher); !ok {
		srv.Publish()
		return
	}
	pump := h.pump.Load()
	if pump == nil {
		srv.Publish()
		return
	}
	select {
	case pump.wake <- struct{}{}:
	default:
	}
}

func (h *Host) WakePublish() {
	pump := h.pump.Load()
	if pump == nil {
		return
	}
	select {
	case pump.wake <- struct{}{}:
	default:
	}
}

func (h *Host) collectPublishes(srv Server, pub asyncPublisher, pump *publishPump) {
	var changes <-chan struct{}
	if observable, ok := srv.(interface{ ConnectionChanges() <-chan struct{} }); ok {
		changes = observable.ConnectionChanges()
	}
	var ticker *time.Ticker
	var ticks <-chan time.Time
	for {
		live := changes == nil || srv.Connected() > 0
		if live && ticker == nil {
			ticker = time.NewTicker(publishFallback)
			ticks = ticker.C
			h.collectPublish(srv, pub, pump)
		} else if !live && ticker != nil {
			ticker.Stop()
			ticker, ticks = nil, nil
		}
		select {
		case <-pump.stop:
			if ticker != nil {
				ticker.Stop()
			}
			return
		case <-changes:
		case <-pump.wake:
			h.wakePublish(srv, pub, pump)
		case <-ticks:
			h.collectPublish(srv, pub, pump)
		}
	}
}

func (h *Host) wakePublish(srv Server, pub asyncPublisher, pump *publishPump) {
	pump.mu.Lock()
	wait := publishFloor - time.Since(pump.last)
	pump.mu.Unlock()
	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-pump.stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	select {
	case <-pump.wake:
	default:
	}
	h.collectPublish(srv, pub, pump)
}

func (h *Host) collectPublish(srv Server, pub asyncPublisher, pump *publishPump) {
	if srv.Connected() == 0 {
		return
	}
	pump.mu.Lock()
	if pump.busy {
		pump.pending = true
		pump.mu.Unlock()
		return
	}
	pump.busy = true
	pump.last = time.Now()
	pump.mu.Unlock()
	collect := func() {
		select {
		case <-pump.stop:
			pump.mu.Lock()
			pump.busy = false
			pump.mu.Unlock()
			return
		default:
		}
		batch := pub.CollectPublish()
		select {
		case pump.batches <- batch:
		case <-pump.stop:
			pump.mu.Lock()
			pump.busy = false
			pump.mu.Unlock()
		}
	}
	h.deps.RunOnUI(collect)
}

func (h *Host) flushPublishes(srv Server, pub asyncPublisher, pump *publishPump) {
	notifier, _ := srv.(interface{ NotifiesDeviceSeen() bool })
	pollSeen := notifier == nil || !notifier.NotifiesDeviceSeen()
	for {
		select {
		case <-pump.stop:
			return
		case batch := <-pump.batches:
			pub.FlushPublish(batch)
			pump.mu.Lock()
			pump.busy = false
			pending := pump.pending
			pump.pending = false
			pump.mu.Unlock()
			if pending {
				select {
				case pump.wake <- struct{}{}:
				default:
				}
			}
			if batch == nil || !pollSeen {
				continue
			}
			h.deps.RunOnUI(func() {
				if h.pump.Load() == pump && h.SyncLastSeen() && h.deps.Invalidate != nil {
					h.deps.Invalidate()
				}
			})
		}
	}
}

func (h *Host) SyncLastSeen() bool {
	if h.Server == nil {
		return false
	}
	seen := make(map[string]int64)
	for _, device := range h.Server.Devices() {
		seen[device.ID] = device.LastSeen
	}
	changed := false
	for i := range h.Config.Devices {
		if last := seen[h.Config.Devices[i].ID]; last > h.Config.Devices[i].LastSeen {
			h.Config.Devices[i].LastSeen = last
			changed = true
		}
	}
	if changed {
		h.SaveConfigAsync()
	}
	return changed
}

func (h *Host) State() State {
	h.LoadConfig()
	addr := ""
	devices := h.Config.Devices
	if h.Server != nil {
		devices = h.Server.Devices()
		addr = h.Addr()
	}
	return StateFor(h.Config, h.Server != nil, addr, h.LastError, devices)
}

func (h *Host) Addr() string {
	if server, ok := h.Server.(interface{ Addr() net.Addr }); ok {
		if addr := server.Addr(); addr != nil {
			return addr.String()
		}
	}
	return ""
}

func (h *Host) Hosts() []string {
	addrs, _ := net.InterfaceAddrs()
	return OrderHosts(addrs)
}

// PairingHosts is the address list a pairing link carries: none in relay-only
// mode, where the phone must come through the relay (pairing validation
// already accepts a relay-only link: hosts may be empty when relay is set).
func (h *Host) PairingHosts() []string {
	if h.Config.Relay.Only {
		return nil
	}
	return h.Hosts()
}

func (h *Host) SetRelayURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if h.Config.Relay.Enabled {
			return ErrRelayURLNeeded
		}
	} else if err := ValidateRelayURL(raw); err != nil {
		return err
	}
	next := h.Config.Relay
	if raw == next.URL {
		return nil
	}
	next.URL = raw
	return h.ApplyRelayConfig(next)
}

func (h *Host) SetRelayEnabled(on bool) error {
	next := h.Config.Relay
	if on {
		raw := strings.TrimSpace(next.URL)
		if raw == "" {
			return ErrRelayURLNeeded
		}
		if err := ValidateRelayURL(raw); err != nil {
			return err
		}
		next.URL = raw
		if next.Room == "" || next.HostKey == "" {
			room, err := model.GenerateRelayRoom()
			if err != nil {
				return err
			}
			key, err := model.GenerateRelayHostKey()
			if err != nil {
				return err
			}
			next.Room, next.HostKey = room, key
		}
	}
	next.Enabled = on
	return h.ApplyRelayConfig(next)
}

// SetRelayOnly toggles relay-only mode and persists it. Enabling it
// requires a complete relay (see ErrRelayOnlyNeedsRelay); the listener
// change itself applies on the next Start, not to a running server.
func (h *Host) SetRelayOnly(on bool) error {
	next := h.Config.Relay
	next.Only = on
	if on && !next.complete() {
		return ErrRelayOnlyNeedsRelay
	}
	return h.ApplyRelayConfig(next)
}

func (h *Host) RegenerateRelayRoom() error {
	room, err := model.GenerateRelayRoom()
	if err != nil {
		return err
	}
	key, err := model.GenerateRelayHostKey()
	if err != nil {
		return err
	}
	next := h.Config.Relay
	next.Room, next.HostKey = room, key
	return h.ApplyRelayConfig(next)
}

func (h *Host) ApplyRelayConfig(next RelayConfig) error {
	old := h.Config.Relay
	h.Config.Relay = next
	if err := h.SaveConfig(); err != nil {
		h.Config.Relay = old
		return err
	}
	if next.Enabled {
		if err := h.StartRelay(); err != nil {
			h.Config.Relay = old
			_ = h.SaveConfig()
			_ = h.StartRelay()
			return err
		}
	} else {
		h.StopRelay()
	}
	h.SyncRelayServer()
	if h.deps.AfterStart != nil {
		h.deps.AfterStart()
	}
	return nil
}

func (h *Host) StartRelay() error {
	h.StopRelay()
	cfg := h.Config.Relay
	srv := h.Server
	if !cfg.Enabled || srv == nil || strings.TrimSpace(cfg.URL) == "" || cfg.Room == "" || cfg.HostKey == "" {
		return nil
	}
	if err := ValidateRelayURL(cfg.URL); err != nil {
		h.RelayErr = err.Error()
		return err
	}
	var logf func(string, ...any)
	if h.deps.Logf != nil {
		logf = h.deps.Logf
	}
	relay := h.deps.NewRelay(core.RelayConfig{
		URL: cfg.URL, Room: cfg.Room, HostKey: cfg.HostKey,
	}, logf)
	if relay == nil {
		h.RelayErr = "中转客户端不可用"
		return errors.New(h.RelayErr)
	}
	if err := relay.Start(srv.ServeStream); err != nil {
		h.RelayErr = err.Error()
		return err
	}
	h.Relay = relay
	h.RelayErr = ""
	return nil
}

func (h *Host) StopRelay() {
	if h.Relay != nil {
		h.Relay.Stop()
		h.Relay = nil
	}
	h.RelayErr = ""
}

func (h *Host) SyncRelayServer() {
	if h.Server == nil {
		return
	}
	relayURL, room := h.Config.Relay.endpoint()
	h.Server.SetRelay(relayURL, room)
}

func ValidateRelayURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ErrRelayHTTPS
	}
	return nil
}

func PendingPairingExpired(device model.Device, now time.Time) bool {
	return device.LastSeen == 0 && device.PairedAt > 0 &&
		now.Sub(time.UnixMilli(device.PairedAt)) > model.PendingPairingTTL
}

func (h *Host) PruneExpiredDevices() {
	now := time.Now()
	kept := make([]model.Device, 0, len(h.Config.Devices))
	for _, device := range h.Config.Devices {
		if PendingPairingExpired(device, now) {
			continue
		}
		kept = append(kept, device)
	}
	if len(kept) == len(h.Config.Devices) {
		return
	}
	h.Config.Devices = kept
	if h.Server != nil {
		h.Server.SetDevices(kept)
	}
	_ = h.SaveConfig()
}

func (h *Host) SetDevices(devices []model.Device) {
	h.Config.Devices = devices
	if h.Server != nil {
		h.Server.SetDevices(h.Config.Devices)
	}
}

var (
	tailscaleIPv4 = HostCIDR("100.64.0.0/10")
	tailscaleIPv6 = HostCIDR("fd7a:115c:a1e0::/48")
)

func HostCIDR(cidr string) *net.IPNet {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		panic("invalid mobile host CIDR: " + cidr)
	}
	return network
}

func OrderHosts(addrs []net.Addr) []string {
	var tailscale4, tailscale6, lan []string
	seen := map[string]bool{}
	add := func(bucket *[]string, host string) {
		if seen[host] {
			return
		}
		seen[host] = true
		*bucket = append(*bucket, host)
	}
	for _, addr := range addrs {
		ip := HostIP(addr)
		if ip == nil || ip.IsLoopback() {
			continue
		}
		host := ip.String()
		switch {
		case ip.To4() != nil && tailscaleIPv4.Contains(ip):
			add(&tailscale4, host)
		case ip.To4() == nil && tailscaleIPv6.Contains(ip):
			add(&tailscale6, host)
		case ip.To4() != nil:
			add(&lan, host)
		}
	}
	hosts := make([]string, 0, len(tailscale4)+len(tailscale6)+len(lan)+1)
	hosts = append(hosts, tailscale4...)
	hosts = append(hosts, tailscale6...)
	hosts = append(hosts, lan...)
	return append(hosts, "127.0.0.1")
}

func HostIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.IPNet:
		return a.IP
	case *net.IPAddr:
		return a.IP
	default:
		return nil
	}
}

func (h *Host) Devices() []model.Device {
	if h.Server != nil {
		return h.Server.Devices()
	}
	return h.Config.Devices
}
