package app

import (
	"errors"
	"log"
	"path/filepath"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type localDocumentsOpen struct {
	service    localDocsAPI
	projection *projectionStore
	err        error
	notices    []notice
	endpoint   *remote.LocalEndpoint
}

func (opened localDocumentsOpen) close() {
	if opened.service != nil {
		_ = opened.service.Close()
	}
	// Desktop split: the proxy's Close is a no-op, so the projection
	// staging store it was opened beside must be closed here or the
	// abandoned-open path leaks its database handle.
	if opened.projection != nil {
		_ = opened.projection.Close()
	}
}

func (a *App) localDocumentsOpener() func() localDocumentsOpen {
	if a.localDocs != nil || a.docsOverride != nil {
		return func() localDocumentsOpen { return localDocumentsOpen{} }
	}
	return a.guiDocumentsOpener()
}

func (a *App) guiDocumentsOpener() func() localDocumentsOpen {
	dir := a.docsDir()
	return func() localDocumentsOpen {
		if dir == "" {
			return localDocumentsOpen{
				err:     errors.New("local documents unavailable: no cache directory"),
				notices: []notice{{text: "本地缓存目录不可用，本窗口不会保存离线记录", isErr: true}},
			}
		}
		cache, err := openProjectionStore(dir)
		if err != nil {
			return localDocumentsOpen{
				err:     err,
				notices: []notice{{text: "打开本地投影缓存失败：" + err.Error(), isErr: true}},
			}
		}
		opened := localDocumentsOpen{projection: cache}
		// The bundled local host starts beside the GUI and writes its
		// endpoint a moment later; on the very first launch there is
		// no cached endpoint either. The projection cache is never the
		// document service (§7.3 step 3: it stops being a data source),
		// so wait briefly for the endpoint file to appear (only when
		// neither the live file nor the cache has one yet) and otherwise
		// open the proxy with an absent endpoint below.
		ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath())
		if err != nil {
			if _, cacheErr := remote.ReadLocalEndpoint(guiEndpointCache(dir)); cacheErr != nil {
				for range 15 {
					time.Sleep(100 * time.Millisecond)
					ep, err = remote.ReadLocalEndpoint(core.LocalEndpointPath())
					if err == nil {
						break
					}
				}
			}
		}
		if err == nil {
			opened.endpoint = &ep
			if cacheErr := remote.WriteLocalEndpoint(guiEndpointCache(dir), ep); cacheErr != nil {
				opened.notices = append(opened.notices, notice{text: "保存本机 host 地址失败：" + cacheErr.Error(), isErr: true})
			}
		} else if cached, cacheErr := remote.ReadLocalEndpoint(guiEndpointCache(dir)); cacheErr == nil {
			opened.endpoint = &cached
		}
		// Desktop (§7): the GUI's document service is always the proxy to
		// the local host's document library, resolved lazily per Call
		// because the link may not exist yet. opened.projection stays the
		// projection cache: outbox, pending queues and landed live rows
		// keep using it as a staging layer, but it is never assigned as
		// the service. With no endpoint (local host never started) the
		// proxy carries an empty endpoint: reads fail with the offline
		// error until the endpoint appears, and the UI shows its
		// existing not-synced states instead of projection data.
		var endpoint remote.LocalEndpoint
		if opened.endpoint != nil {
			cache.SetHostIdentity(opened.endpoint.WorkspaceID, opened.endpoint.HostID)
			endpoint = *opened.endpoint
		}
		opened.service = newLocalHostDocStore(
			lazyLocalHostDocCaller{app: a, hostID: endpoint.HostID}, endpoint, dir)
		return opened
	}
}

// mobileDocsDir is the phone sandbox document library: a "docs" subdirectory
// of the gui-cache directory that holds the old projection.db. The local
// document store gets its own directory so the legacy projection file is
// never opened, migrated, or written by the new store (spec 2026-12-24 §7,
// step 2: the phone holds its own document library and syncs it directly
// with each paired host).
func (a *App) mobileDocsDir() string {
	dir := a.docsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "docs")
}

// mobileDocumentsOpener opens the sandbox localstore.Service as the phone's
// document library, replacing the projection store as a.localDocs. The
// returned open carries no projection: the phone no longer opens
// projection.db at all, so the outbox/pending queues that live there stay
// dormant and writes ride the document log instead (see
// chatPresentationLink).
func (a *App) mobileDocumentsOpener() func() localDocumentsOpen {
	if a.localDocs != nil || a.docsOverride != nil {
		return func() localDocumentsOpen { return localDocumentsOpen{} }
	}
	dir := a.mobileDocsDir()
	return func() localDocumentsOpen {
		if dir == "" {
			return localDocumentsOpen{
				err:     errors.New("local documents unavailable: no cache directory"),
				notices: []notice{{text: "本地缓存目录不可用，本窗口不会保存离线记录", isErr: true}},
			}
		}
		svc, err := openLocalDocs(dir)
		if err != nil {
			return localDocumentsOpen{
				err:     err,
				notices: []notice{{text: "打开本地文档库失败：" + err.Error(), isErr: true}},
			}
		}
		return localDocumentsOpen{service: svc}
	}
}

func (a *App) openLocalDocuments() error {
	if a.docsOverride != nil {
		if a.localDocs != nil {
			return nil
		}
		return errors.New("local documents unavailable: a test document store is injected")
	}
	return a.installLocalDocuments(a.localDocumentsOpener()())
}

func (a *App) installLocalDocuments(opened localDocumentsOpen) error {
	for _, n := range opened.notices {
		a.notify(n.text, n.isErr)
	}
	if opened.err != nil {
		a.localDocsFailed = true
		return opened.err
	}
	service := opened.service
	if service == nil {
		return nil
	}
	a.localDocs = service
	a.projection = opened.projection
	a.localDocsFailed = false
	if opened.projection != nil {
		// Land sends queued by older builds into the document
		// library once; afterwards the outbox table only ever drains.
		a.importLegacyOutboxRows()
	}
	// Replay chat writes queued while the local host was unreachable.
	// Started only after a.localDocs is assigned above, so the replay
	// goroutine never races the assignment.
	a.startLocalWriteQueueReplay()
	if opened.endpoint != nil {
		ep := *opened.endpoint
		a.localHostEndpoint = &ep
		service.SetReplicaHost(ep.HostID)
	}
	service.SetBlobPruneLogf(func(format string, args ...any) {
		log.Printf("jijm blobs: "+format, args...)
	})
	service.SetWriteErrorHook(func(err error) {
		a.submit(func() {
			if a.stopping {
				return
			}
			a.notify("本地文档写入失败："+err.Error(), true)
		})
	})
	service.SweepOrphanBlobsAsync(blobOrphanGrace, func(err error) {
		a.submit(func() {
			if !a.stopping {
				a.notify("清理未引用图片失败："+err.Error(), true)
			}
		})
	})
	return nil
}

// onLocalDocumentChanged schedules work for one document change. A workspace
// change refreshes the chat list; a chat document refreshes its projection.
func (a *App) onLocalDocumentChanged(docID string) {
	a.submit(func() {
		if a.localDocs == nil || a.stopping {
			return
		}
		if docID == "" || docID == syncWorkspaceDoc {
			a.refreshProjects()
			a.refreshChats()
		} else if chatID, ok := syncChatID(docID); ok {
			a.refreshChatDocProjection(chatID)
		}
	})
}
