package hostcore

import (
	"context"
	"os"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

// SSHLogsPort is the SSH-logs bridge the chat runtime needs: start the
// per-chat MCP bridge and report whether a project has an active SSH
// log resource. The production adapter lives in cmd/jijm-host (the
// composition root); tests inject their own. A nil port disables SSH
// log resources.
type SSHLogsPort interface {
	StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error)
	ListActive(filename, project string) (bool, error)
}

// EnginePort is the chat-engine surface the runtime needs: open a turn
// session, report catalog capabilities, and discover native models.
// The production adapter lives in cmd/jijm-host; the in-package
// startRuntimeSession seam remains for tests. A nil port disables
// engine-backed starts (ErrEngineUnsupported) unless tests override
// the seam.
type EnginePort interface {
	Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error)
	CapabilitiesFor(id model.EngineID) model.EngineCapabilities
	DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error)
}

// syncStoreFactory and newFileWriter are composition-root wiring for
// the concrete localstore sync stores and file writer. cmd/jijm-host
// sets both in init; unwired, sync stores are nil (callers answer
// unavailable) and file writes go straight to disk via the stub.
var (
	syncStoreFactory core.SyncStoreFactory
	newFileWriter    func(delay time.Duration) core.AsyncFileWriter
)

// SetSyncStoreFactory wires the sync store factory (cmd/jijm-host).
func SetSyncStoreFactory(factory core.SyncStoreFactory) { syncStoreFactory = factory }

// SetFileWriterFactory wires the async file writer constructor
// (cmd/jijm-host).
func SetFileWriterFactory(factory func(delay time.Duration) core.AsyncFileWriter) {
	newFileWriter = factory
}

func newSyncStore(docs core.DocService, boundOnly bool) core.SyncStore {
	if syncStoreFactory == nil {
		return nil
	}
	return syncStoreFactory.NewSyncStore(docs, boundOnly)
}

func newClientSyncStore(docs core.DocService, hostID string, beginApply, endApply func()) core.SyncStore {
	if syncStoreFactory == nil {
		return nil
	}
	return syncStoreFactory.NewClientSyncStore(docs, hostID, beginApply, endApply)
}

func makeAsyncFileWriter(delay time.Duration) core.AsyncFileWriter {
	if newFileWriter != nil {
		return newFileWriter(delay)
	}
	return &directFileWriter{}
}

// directFileWriter is the unwired fallback: writes land immediately,
// so reads never miss pending data. It loses only the debounce.
type directFileWriter struct {
	onError func(path string, err error)
}

func (w directFileWriter) Write(path string, data []byte, opts fileutil.AtomicWriteOptions, urgent bool) {
	if err := fileutil.WriteFileAtomic(path, data, opts); err != nil && w.onError != nil {
		w.onError(path, err)
	}
}

func (directFileWriter) ReadPendingOrDisk(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func (directFileWriter) Flush(context.Context) error { return nil }

func (w *directFileWriter) SetErrorHandler(fn func(path string, err error)) { w.onError = fn }

// transportFactory and serverFactory are the composition roots'
// concrete remote transports and servers. cmd/jijm-host and the
// desktop app wire them in init; unwired dials answer unavailable.
type transportFactory interface {
	Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error)
	ClientConfigFor(spec core.DialSpec) core.ClientConfig
	DialConfigFor(spec core.DialSpec) core.ClientConfig
	NewLocalTransport(socket string) core.Transport
	RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool)
	NewDirectTransport() core.Transport
}

type serverFactory interface {
	NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) Server
	NewRelay(cfg core.RelayConfig, logf func(string, ...any)) Relay
}

var (
	pairedTransportFactory transportFactory
	pairedServerFactory    serverFactory
)

// SetTransportFactory wires the paired-host transport factory
// (cmd/jijm-host, desktop app).
func SetTransportFactory(factory transportFactory) { pairedTransportFactory = factory }

// SetServerFactory wires the paired-host server factory
// (cmd/jijm-host, desktop app).
func SetServerFactory(factory serverFactory) { pairedServerFactory = factory }

// dialPairedHost is the production dial: the factory's Dial. It is
// the default PairedHostManagerConfig.Dial and the value
// isProductionDial recognizes.
func dialPairedHost(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	if pairedTransportFactory == nil {
		return nil, ErrLocalDocumentsUnavailable
	}
	return pairedTransportFactory.Dial(ctx, cfg)
}

func newLocalTransport(socket string) core.Transport {
	if pairedTransportFactory == nil {
		return nil
	}
	return pairedTransportFactory.NewLocalTransport(socket)
}

func relayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool) {
	if pairedTransportFactory == nil {
		return nil, false
	}
	return pairedTransportFactory.RelayDialer(base, spec)
}

// relayClientTransport opens every logical connection through the
// manager's dial seam with the relay fallback dialer installed, so an
// injected dial observes the same config the production dialer receives.
type relayClientTransport struct {
	cfg  core.ClientConfig
	dial func(context.Context, core.ClientConfig) (core.PairedClient, error)
}

func (t relayClientTransport) OpenClient(ctx context.Context, _ core.ClientConfig) (core.PairedClient, error) {
	return t.dial(ctx, t.cfg)
}

func (t relayClientTransport) Close() error { return nil }

func newDirectTransport() core.Transport {
	if pairedTransportFactory == nil {
		return nil
	}
	return pairedTransportFactory.NewDirectTransport()
}

func clientConfigFor(spec core.DialSpec) (core.ClientConfig, error) {
	if pairedTransportFactory == nil {
		return core.ClientConfig{}, ErrLocalDocumentsUnavailable
	}
	return pairedTransportFactory.ClientConfigFor(spec), nil
}

func dialConfigFor(spec core.DialSpec) (core.ClientConfig, error) {
	if pairedTransportFactory == nil {
		return core.ClientConfig{}, ErrLocalDocumentsUnavailable
	}
	return pairedTransportFactory.DialConfigFor(spec), nil
}
