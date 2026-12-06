package app

import (
	"errors"
	"fmt"
	"log"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type localDocumentsOpen struct {
	service       localDocsAPI
	projection    *projectionStore
	err           error
	notices       []notice
	migrationDone bool
	endpoint      *remote.LocalEndpoint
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
	if a.guiClient {
		return a.guiDocumentsOpener()
	}
	dir, open := a.docsDir(), openLocalDocs
	return func() localDocumentsOpen {
		if dir == "" {
			return localDocumentsOpen{
				err:     errors.New("local documents unavailable: no docs directory"),
				notices: []notice{{text: "本地文档目录不可用，本窗口不会保存聊天记录", isErr: true}},
			}
		}
		service, err := open(dir)
		if err != nil {
			text := "打开本地文档失败，本窗口不会保存聊天记录：" + err.Error()
			if errors.Is(err, errLocalDocsLocked) {
				text = "本地文档已在另一个 jijm 窗口中打开；本窗口不会保存聊天记录"
			}
			return localDocumentsOpen{err: err, notices: []notice{{text: text, isErr: true}}}
		}
		opened := localDocumentsOpen{service: service, migrationDone: service.MigrationDone()}
		if repaired, err := service.RepairChatProjectBindings(); err != nil {
			opened.notices = append(opened.notices, notice{text: "恢复会话的项目归属失败：" + err.Error(), isErr: true})
		} else if repaired > 0 {
			opened.notices = append(opened.notices, notice{text: fmt.Sprintf("已恢复 %d 个会话的项目归属", repaired)})
		}
		if repaired, err := service.RepairChatSessionHosts(); err != nil {
			opened.notices = append(opened.notices, notice{text: "恢复会话的 host 归属失败：" + err.Error(), isErr: true})
		} else if repaired > 0 {
			opened.notices = append(opened.notices, notice{text: fmt.Sprintf("已恢复 %d 个会话的 host 归属", repaired)})
		}
		return opened
	}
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
		opened := localDocumentsOpen{service: cache, projection: cache, migrationDone: true}
		ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath())
		if err == nil {
			opened.endpoint = &ep
			if cacheErr := remote.WriteLocalEndpoint(guiEndpointCache(dir), ep); cacheErr != nil {
				opened.notices = append(opened.notices, notice{text: "保存本机 host 地址失败：" + cacheErr.Error(), isErr: true})
			}
		} else if cached, cacheErr := remote.ReadLocalEndpoint(guiEndpointCache(dir)); cacheErr == nil {
			opened.endpoint = &cached
		}
		if opened.endpoint != nil {
			cache.SetHostIdentity(opened.endpoint.WorkspaceID, opened.endpoint.HostID)
		}
		return opened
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
	if opened.endpoint != nil {
		ep := *opened.endpoint
		a.localHostEndpoint = &ep
		service.SetReplicaHost(ep.HostID)
	}
	if !a.guiClient && !opened.migrationDone {
		a.holdStartupChatForMigration()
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
	// The main group is one document per workspace. On the host it owns
	// dispatch; on the GUI it is a read/write replica of the same feed.
	a.startMainGroup(a.localStore())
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
		if a.guiClient {
			if docID == "" || docID == syncWorkspaceDoc {
				a.refreshProjects()
				a.refreshChats()
			} else if chatID, ok := syncChatID(docID); ok {
				a.refreshChatDocProjection(chatID)
			}
			return
		}
		if docID == "" || docID == syncWorkspaceDoc {
			// A synced row may carry a host binding a replica invented while it
			// lacked the row. Move such a chat back to its session's owner, so a
			// remote transcript is never resumed here. The scan is a no-op once
			// every row matches, and the open-time call already reported the
			// count, so a sync stays quiet.
			if _, err := a.localDocs.RepairChatSessionHosts(); err != nil {
				a.notify("恢复会话的 host 归属失败："+err.Error(), true)
			}
			// A synced mode or host binding is chat metadata. Refresh the
			// document's list so open views show what the document brought.
			a.refreshChats()
			return
		}
		if chatID, ok := syncChatID(docID); ok {
			// A synced row lives in the document. Refresh an open projection
			// so the person sees the host's reply without switching chats or
			// restarting.
			a.refreshChatDocProjection(chatID)
		}
	})
}
