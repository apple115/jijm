package hostcore

import (
	"context"
	"os"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

type SSHLogsPort interface {
	StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error)
	ListActive(filename, project string) (bool, error)
}

type EnginePort interface {
	Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error)
	CapabilitiesFor(id model.EngineID) model.EngineCapabilities
	DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error)
}

var (
	syncStoreFactory core.SyncStoreFactory
	newFileWriter    func(delay time.Duration) core.AsyncFileWriter
)

type Wiring struct {
	SyncStore  core.SyncStoreFactory
	Transport  TransportFactory
	Server     ServerFactory
	FileWriter func(delay time.Duration) core.AsyncFileWriter
}

func Wire(w Wiring) {
	if w.SyncStore != nil {
		syncStoreFactory = w.SyncStore
	}
	if w.Transport != nil {
		pairedTransportFactory = w.Transport
	}
	if w.Server != nil {
		pairedServerFactory = w.Server
	}
	if w.FileWriter != nil {
		newFileWriter = w.FileWriter
	}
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

type TransportFactory interface {
	Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error)
	ClientConfigFor(spec core.DialSpec) core.ClientConfig
	DialConfigFor(spec core.DialSpec) core.ClientConfig
	NewLocalTransport(socket string) core.Transport
	RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool)
	NewDirectTransport() core.Transport
}

type ServerFactory interface {
	NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) Server
	NewRelay(cfg core.RelayConfig, logf func(string, ...any)) Relay
}

var (
	pairedTransportFactory TransportFactory
	pairedServerFactory    ServerFactory
)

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
