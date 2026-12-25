package hostwire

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

func Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return remote.Dial(ctx, cfg)
}

func WireHostCore() {
	hostcore.Wire(hostcore.Wiring{
		SyncStore: syncStoreFactory{},
		Transport: transportFactory{},
		Server:    serverFactory{},
		FileWriter: func(delay time.Duration) core.AsyncFileWriter {
			return localstore.NewAsyncFileWriter(delay)
		},
	})
}

func WireEngine() {
	engine.Wire(claudeStarter{}, nativeFactory{})
}

func WireAll() {
	WireEngine()
	WireHostCore()
}

func EnginePort() hostcore.EnginePort {
	return enginePort{}
}

type syncStoreFactory struct{}

func (syncStoreFactory) NewSyncStore(docs core.DocService, boundOnly bool) core.SyncStore {
	return localstore.NewSyncStore(docs.(*localstore.Service), boundOnly)
}

func (syncStoreFactory) NewClientSyncStore(docs core.DocService, hostID string, beginApply, endApply func()) core.SyncStore {
	return localstore.NewClientSyncStore(docs.(*localstore.Service), hostID, beginApply, endApply)
}

type transportFactory struct{}

func (transportFactory) Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return remote.Dial(ctx, cfg)
}

func (transportFactory) ClientConfigFor(spec core.DialSpec) core.ClientConfig {
	return remote.ClientConfigFor(spec)
}

func (transportFactory) DialConfigFor(spec core.DialSpec) core.ClientConfig {
	return remote.DialConfigFor(spec)
}

func (transportFactory) NewLocalTransport(socket string) core.Transport {
	return remote.NewLocalTransport(socket)
}

func (transportFactory) RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool) {
	relay, ok := remote.RelayConfigFor(spec)
	if !ok {
		return nil, false
	}
	return remote.RelayFallbackDialer(base, relay), true
}

func (transportFactory) NewDirectTransport() core.Transport {
	return remote.NewDirectTransport()
}

type serverFactory struct{}

func (serverFactory) NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) hostcore.Server {
	return remote.New(cfg, backend, post).WithSSHLogs(sshLogs)
}

func (serverFactory) NewRelay(cfg core.RelayConfig, logf func(string, ...any)) hostcore.Relay {
	return remote.NewRelay(cfg, logf)
}

type claudeStarter struct{}

func (claudeStarter) Start(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeSession, error) {
	return claude.Start(ctx, opts)
}

func (claudeStarter) StartBot(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeBotSession, error) {
	return claude.StartBot(ctx, opts)
}

func (claudeStarter) LocalModels() []model.ClaudeModelInfo {
	return claude.LocalModels()
}

type nativeFactory struct{}

func (nativeFactory) Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error) {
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

func (nativeFactory) OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts core.ClaudeOptions, resume, handoff string) (core.NativeSession, error) {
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

type enginePort struct{}

func (enginePort) Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error) {
	return engine.Open(ctx, id, opts)
}

func (enginePort) CapabilitiesFor(id model.EngineID) model.EngineCapabilities {
	return engine.CapabilitiesFor(id)
}

func (enginePort) DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error) {
	return engine.DiscoverModels(ctx, id, cwd)
}
