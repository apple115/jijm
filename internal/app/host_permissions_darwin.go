//go:build darwin && !ios

package app

import (
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"jijm/internal/i18n"
	"jijm/internal/platform"
)

// hostPermissionGuideExecutable is the bundled jijm-host app whose TCC
// identity owns Screen Recording and Accessibility. It is the executable
// that shows permissionflow's drag panel for the same app macOS lists.
func hostPermissionGuideExecutable() string {
	if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
		path := filepath.Join(resources, "jijm-host.app", "Contents", "MacOS", "jijm-host")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path
		}
	}
	if path, err := platform.LookPath("jijm-host"); err == nil {
		return path
	}
	return ""
}

// openHostPermissionGuide opens System Settings with the jijm-host app card
// to drag into the permission list. The helper is detached because it keeps
// its own small native event loop until the permission is granted.
func (a *App) openHostPermissionGuide(permission string) {
	exe := hostPermissionGuideExecutable()
	if exe == "" {
		a.notify(i18n.T("jijm-host was not found; reinstall jijm to grant screen permissions.", "找不到 jijm-host，请重新安装 jijm 后再授权。"), true)
		return
	}
	if err := platform.StartDetached(exe, "permissions", "guide", permission); err != nil {
		a.notify(i18n.Tf("Cannot open the permission guide: %v", "无法打开权限引导：%v", err), true)
	}
}
