//go:build darwin && !ios

package app

import (
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"jijm/internal/i18n"
	"jijm/internal/platform"
)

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

func (a *App) openHostPermissionGuide(permission string) {
	exe := hostPermissionGuideExecutable()
	if exe == "" {
		a.notify(i18n.T("jijm-host missing", "缺 jijm-host，请重装"), true)
		return
	}
	if err := platform.StartDetached(exe, "permissions", "guide", permission); err != nil {
		a.notify(i18n.Tf("Guide failed: %v", "引导失败：%v", err), true)
	}
}
