package app

import (
	"errors"
	"fmt"
	"log"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

type localDocumentsOpen struct {
	service       *localDocsService
	err           error
	notices       []notice
	migrationDone bool
	// endpoint is this machine's host discovery when the service is the
	// GUI's replica rather than the host's own documents.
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
	dir, open, gui := a.docsDir(), openLocalDocs, a.guiClient
	if gui {
		open = localstore.OpenReplica
	}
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
		if gui {
			ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath())
			if err == nil {
				if err := joinGUIWorkspace(service, ep); err != nil {
					opened.notices = append(opened.notices, notice{text: "加入本机 host 工作区失败：" + err.Error(), isErr: true})
				} else {
					opened.endpoint = &ep
					if err := remote.WriteLocalEndpoint(guiEndpointCache(dir), ep); err != nil {
						opened.notices = append(opened.notices, notice{text: "保存本机 host 地址失败：" + err.Error(), isErr: true})
					}
					return opened
				}
			}
			ep, err = remote.ReadLocalEndpoint(guiEndpointCache(dir))
			if err == nil && ep.WorkspaceID == service.WorkspaceID() && ep.HostID != service.DeviceID() {
				opened.endpoint = &ep
			}
			return opened
		}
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
	if !a.guiClient {
		// The host executes chats; the GUI replica must never claim a turn.
		a.installChatExecutorAtStart(service, nil)
		go a.scanStartupChatExec(service)
	}
	// The main group is one document per workspace. On the host it owns
	// dispatch; on the GUI it is a read/write replica of the same feed.
	a.startMainGroup(service)
	service.SweepOrphanBlobsAsync(blobOrphanGrace, func(err error) {
		a.submit(func() {
			if !a.stopping {
				a.notify("清理未引用图片失败："+err.Error(), true)
			}
		})
	})
	return nil
}

// scanStartupChatExec is the open-time walk off the UI thread. Candidates run
// on the UI thread after the scan, so a window or the headless executor can
// take them.
func (a *App) scanStartupChatExec(service *localDocsService) {
	candidates, err := service.StartupChatExecScan()
	if err != nil && !errors.Is(err, errLocalDocsClosed) {
		a.submit(func() {
			if !a.stopping {
				a.notify("标记中断消息失败："+err.Error(), true)
			}
		})
	}
	a.submit(func() {
		if a.stopping || a.localDocs != service {
			return
		}
		if err := service.LoadWarning(); err != nil {
			a.notify("部分聊天历史无法读取，其余聊天已载入："+err.Error(), true)
		}
		for _, chatID := range candidates {
			a.pumpChatExec(chatID)
		}
	})
}
