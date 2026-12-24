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
