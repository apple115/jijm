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

func guiCacheDir() string {
	if dir := strings.TrimSpace(os.Getenv("JIJM_GUI_CACHE")); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("JIJM_GUI_DOCS")); dir != "" {
		return dir
	}
	path := core.SettingsPath()
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "gui-cache")
}

func (a *App) docsDir() string {
	if a.guiClient {
		return guiCacheDir()
	}
	return localDocsDir()
}

func (a *App) watchLocalHost(ctx context.Context, mgr *remoteHostManager) {
	path := core.LocalEndpointPath()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ep, err := remote.ReadLocalEndpoint(path); err == nil {
			cacheErr := remote.WriteLocalEndpoint(guiEndpointCache(guiCacheDir()), ep)
			a.submit(func() {
				if a.stopping || a.remoteHosts != mgr {
					return
				}
				var deviceID string
				if a.localDocs != nil {
					deviceID = a.localDocs.DeviceID()
				}
				if err := mgr.addLocalHost(localHostRecord(ep, deviceID)); err != nil {
					a.notify("连接本机 host 失败："+err.Error(), true)
					return
				}
				a.localHostEndpoint = &ep
				if a.projection != nil {
					a.projection.SetHostIdentity(ep.WorkspaceID, ep.HostID)
					a.projection.AssignOutboxHost("", ep.HostID)
				}
				a.closeRemoteChatLink(ep.HostID)
				a.syncRemoteChatLink()
				a.flushOutboxHost(ep.HostID)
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
