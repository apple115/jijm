package main

import (
	"context"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/hostcore"
	"jijm/internal/localstore"
	"jijm/internal/model"
	"jijm/internal/remote"
)

type engineAdapter struct{}

func (engineAdapter) Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error) {
	return engine.Open(ctx, id, opts)
}

func (engineAdapter) CapabilitiesFor(id model.EngineID) model.EngineCapabilities {
	return engine.CapabilitiesFor(id)
}

func (engineAdapter) DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error) {
	return engine.DiscoverModels(ctx, id, cwd)
}

type claudeStarterAdapter struct{}

func (claudeStarterAdapter) Start(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeSession, error) {
	return claude.Start(ctx, opts)
}

func (claudeStarterAdapter) StartBot(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeBotSession, error) {
	return claude.StartBot(ctx, opts)
}

func (claudeStarterAdapter) LocalModels() []model.ClaudeModelInfo {
	return claude.LocalModels()
}

type nativeFactoryAdapter struct{}

func (nativeFactoryAdapter) Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error) {
	switch id {
	case model.Codex:
		return chatengine.CodexEngine{}.Models(ctx, cwd)
	case model.Agy:
		return chatengine.AgyEngine{}.Models(ctx, cwd)
	case model.Pi:
		return chatengine.PiEngine{}.Models(ctx, cwd)
	default:
		return nil, model.ErrEngineUnsupported
	}
}

func (nativeFactoryAdapter) OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts core.ClaudeOptions, resume, handoff string) (core.NativeSession, error) {
	var native chatengine.Engine
	switch id {
	case model.Agy:
		native = chatengine.AgyEngine{Path: path}
	case model.Codex:
		native = chatengine.CodexEngine{Path: path}
	case model.Pi:
		native = chatengine.PiEngine{Path: path}
	default:
		return nil, model.ErrEngineUnsupported
	}
	return chatengine.OpenNativeSessionEngine(ctx, id, native, opts, resume, handoff)
}

func init() {
	engine.SetClaudeStarter(claudeStarterAdapter{})
	engine.SetNativeFactory(nativeFactoryAdapter{})
	hostcore.SetSyncStoreFactory(syncStoreFactoryAdapter{})
	hostcore.SetTransportFactory(transportFactoryAdapter{})
	hostcore.SetServerFactory(serverFactoryAdapter{})
	hostcore.SetFileWriterFactory(func(delay time.Duration) core.AsyncFileWriter {
		return localstore.NewAsyncFileWriter(delay)
	})
}

type syncStoreFactoryAdapter struct{}

func (syncStoreFactoryAdapter) NewSyncStore(docs core.DocService, boundOnly bool) core.SyncStore {
	return localstore.NewSyncStore(docs.(*localstore.Service), boundOnly)
}

func (syncStoreFactoryAdapter) NewClientSyncStore(docs core.DocService, hostID string, beginApply, endApply func()) core.SyncStore {
	return localstore.NewClientSyncStore(docs.(*localstore.Service), hostID, beginApply, endApply)
}

type transportFactoryAdapter struct{}

func (transportFactoryAdapter) Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return remote.Dial(ctx, cfg)
}

func (transportFactoryAdapter) ClientConfigFor(spec core.DialSpec) core.ClientConfig {
	return pairedHostDial(spec).ClientConfig()
}

func (transportFactoryAdapter) DialConfigFor(spec core.DialSpec) core.ClientConfig {
	return pairedHostDial(spec).DialConfig()
}

func (transportFactoryAdapter) NewLocalTransport(socket string) core.Transport {
	return remote.NewLocalTransport(socket)
}

func (transportFactoryAdapter) RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool) {
	relay, ok := pairedHostDial(spec).RelayConfig()
	if !ok {
		return nil, false
	}
	return remote.RelayFallbackDialer(base, relay), true
}

func (transportFactoryAdapter) NewDirectTransport() core.Transport {
	return remote.NewDirectTransport()
}

func pairedHostDial(spec core.DialSpec) remote.PairedHostDial {
	return remote.PairedHostDial{
		Local:           spec.Local,
		Socket:          spec.Socket,
		Addrs:           spec.Addrs,
		CertFingerprint: spec.CertFingerprint,
		DeviceID:        spec.DeviceID,
		DeviceName:      spec.DeviceName,
		PSK:             spec.PSK,
		Link:            spec.Link,
		RelayURL:        spec.RelayURL,
		Room:            spec.Room,
		DialTimeout:     spec.DialTimeout,
	}
}

type serverFactoryAdapter struct{}

func (serverFactoryAdapter) NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) hostcore.Server {
	return remote.New(cfg, backend, post).WithSSHLogs(sshLogs)
}

func (serverFactoryAdapter) NewRelay(cfg core.RelayConfig, logf func(string, ...any)) hostcore.Relay {
	return remote.NewRelay(cfg, logf)
}
