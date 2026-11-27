package app

import (
	"runtime"

	"jijm/internal/layerfs"
)

func (a *App) canCreateLayerFSChat(p Project) bool {
	return runtime.GOOS == "darwin" && !a.stopping && !a.layerFSCreating &&
		a.runCtx != nil && p.Path != "" && projectPathIsLocal(p.Machine, p.HostID, a.localDeviceID())
}

func (a *App) newLayerFSChat(p Project) {
	if !a.canCreateLayerFSChat(p) {
		return
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), p.ID)
	a.bindNewChatHost(c, p.ID, "")
	c.meta.LayerFSProject = "jijm/p-" + p.ID
	project, chatID := c.meta.LayerFSProject, c.meta.ID
	ctx := a.runCtx
	a.layerFSCreating = true
	a.notify("正在准备 LayerFS 工作区…", false)
	go func() {
		cwd, err := layerfs.Create(ctx, project, p.Path, chatID)
		a.submit(func() {
			a.layerFSCreating = false
			if a.stopping {
				return
			}
			if err != nil {
				a.notify("无法创建 LayerFS 聊天："+err.Error(), true)
				return
			}
			current, ok := a.projectByID(p.ID)
			if !ok || current.Path != p.Path || !a.canCreateLayerFSChat(current) {
				a.notify("LayerFS 工作区已创建，但项目路径或 host 已变更", true)
				return
			}
			a.bindNewChatHost(c, p.ID, "")
			c.meta.Title = defaultChatTitle(len(a.chats) + 1)
			c.layerFSCwd = cwd
			a.openNewChat(c)
		})
	}()
}

func (a *App) canSaveLayerFSChat(c *chatState) bool {
	return !a.stopping && a.runCtx != nil && !a.chatIsRemote(c) && c.layerFSCwd != "" &&
		!c.layerFSSaving && !c.orchStarting && !c.orchWorking && !c.sending && c.orchQueued == 0
}

func (a *App) saveLayerFSChat(c *chatState) {
	if !a.canSaveLayerFSChat(c) {
		return
	}
	ctx, chatID := a.runCtx, c.meta.ID
	c.layerFSSaving = true
	go func() {
		err := layerfs.Checkpoint(ctx, chatID)
		a.submit(func() {
			c.layerFSSaving = false
			if a.stopping {
				return
			}
			if err != nil {
				a.notify("保存 LayerFS 工作区失败："+err.Error(), true)
				return
			}
			a.notify("已保存 LayerFS 工作区", false)
		})
	}()
}
