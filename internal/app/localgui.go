package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/remote"

	"jijm/internal/i18n"
)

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

// docsDir is the GUI's cache directory: the endpoint cache and the
// durable local write queue live there; the document library itself
// belongs to the local host process.
// never a writable store of its own.
func (a *App) docsDir() string { return guiCacheDir() }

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
				// Publish the endpoint before reading the proxy's
				// device id: the proxy resolves its identity from
				// effectiveEndpoint, which reads localHostEndpoint,
				// and the registry refuses a local record with an
				// empty device id.
				a.localHostEndpoint = &ep
				var deviceID string
				if a.localDocs != nil {
					deviceID = a.localDocs.DeviceID()
				}
				if err := mgr.addLocalHost(localHostRecord(ep, deviceID)); err != nil {
					a.notify("连接本机 host 失败："+err.Error(), true)
					return
				}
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

func localHostRecord(ep remote.LocalEndpoint, deviceID string) hostcore.HostRecord {
	return hostcore.HostRecord{
		HostID:      ep.HostID,
		Name:        i18n.T("This Mac", "本机"),
		Kind:        ep.HostKind,
		WorkspaceID: ep.WorkspaceID,
		DeviceID:    deviceID,
		Local:       true,
		Socket:      ep.Socket,
	}
}

func (a *App) localExecutionHostID() string {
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
	if a.mobileMode {
		if hostID == "" || hostID == a.localDeviceID() {
			return a.mobilePrimaryHostID()
		}
		return hostID
	}
	if hostID == "" || hostID == a.localDeviceID() {
		return a.localExecutionHostID()
	}
	return hostID
}
