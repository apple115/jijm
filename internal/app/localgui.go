package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

// guiHostOwned reports that the separate host process owns this switch. The
// GUI refuses to change it instead of racing the host's config file.
func (a *App) guiHostOwned() error {
	if a.guiClient {
		return errors.New("此设置由本机 host 进程管理")
	}
	return nil
}

// guiClientMode reports that this process is the desktop UI only: a separate
// jijm-host owns the documents, executes chats and serves phones. It is an
// explicit opt-in until the split becomes the default.
func guiClientMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("JIJM_ROLE"))) {
	case "gui", "client":
		return true
	}
	return false
}

// guiDocsDir is the GUI's own replica of the workspace. It must differ from
// the host's docs directory, which the host process holds a lock on.
func guiDocsDir() string {
	if dir := strings.TrimSpace(os.Getenv("JIJM_GUI_DOCS")); dir != "" {
		return dir
	}
	path := core.SettingsPath()
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "gui-docs")
}

// docsDir is where this process opens its document service: the host's
// authoritative directory, or the GUI's replica.
func (a *App) docsDir() string {
	if a.guiClient {
		return guiDocsDir()
	}
	return localDocsDir()
}

func joinGUIWorkspace(service *localDocsService, ep remote.LocalEndpoint) error {
	if ep.HostID == service.DeviceID() {
		return errors.New("GUI 副本与本机 host 使用了同一个设备 ID")
	}
	return service.AdoptWorkspace(ep.WorkspaceID)
}

func (a *App) watchLocalHost(ctx context.Context, service *localDocsService, mgr *remoteHostManager) {
	path := core.LocalEndpointPath()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ep, err := remote.ReadLocalEndpoint(path); err == nil {
			if err := joinGUIWorkspace(service, ep); err != nil {
				a.submit(func() { a.notify("加入本机 host 工作区失败："+err.Error(), true) })
				return
			}
			cacheErr := remote.WriteLocalEndpoint(guiEndpointCache(service.Dir()), ep)
			a.submit(func() {
				if a.stopping || a.remoteHosts != mgr || a.localDocs != service {
					return
				}
				if err := mgr.AddLocalHost(localHostRecord(ep, service.DeviceID())); err != nil {
					a.notify("连接本机 host 失败："+err.Error(), true)
					return
				}
				a.localHostEndpoint = &ep
				service.SetReplicaHost(ep.HostID)
				a.closeRemoteChatLink(ep.HostID)
				a.syncRemoteChatLink()
				if cacheErr != nil {
					a.notify("保存本机 host 地址失败："+cacheErr.Error(), true)
				}
			})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func guiEndpointCache(dir string) string { return filepath.Join(dir, "host.local.json") }

func localHostRecord(ep remote.LocalEndpoint, deviceID string) mobilehost.HostRecord {
	return mobilehost.HostRecord{
		HostID:      ep.HostID,
		Name:        "本机",
		Kind:        ep.HostKind,
		WorkspaceID: ep.WorkspaceID,
		DeviceID:    deviceID,
		Local:       true,
		Socket:      ep.Socket,
	}
}

func (a *App) localExecutionHostID() string {
	if !a.guiClient {
		return a.localDeviceID()
	}
	if a.localHostEndpoint != nil {
		return a.localHostEndpoint.HostID
	}
	return ""
}

func (a *App) chatHostID(c *chatState) string {
	if c == nil {
		return ""
	}
	hostID := strings.TrimSpace(c.meta.HostID)
	if a.guiClient && (hostID == "" || hostID == a.localDeviceID()) {
		return a.localExecutionHostID()
	}
	return hostID
}
