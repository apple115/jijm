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
	service  localDocsAPI
	err      error
	notices  []notice
	endpoint *remote.LocalEndpoint
}

func (opened localDocumentsOpen) close() {
	if opened.service != nil {
		_ = opened.service.Close()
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
		opened := localDocumentsOpen{}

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

		var endpoint remote.LocalEndpoint
		if opened.endpoint != nil {
			endpoint = *opened.endpoint
		}
		opened.service = newLocalHostDocStore(
			lazyLocalHostDocCaller{app: a, hostID: endpoint.HostID}, endpoint, dir)
		return opened
	}
}

func (a *App) mobileDocsDir() string {
	dir := a.docsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "docs")
}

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
	a.localDocsFailed = false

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
