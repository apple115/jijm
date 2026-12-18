//go:build darwin

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/egoist/mygo"

	"jijm/internal/i18n"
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
	if path, err := exec.LookPath("jijm-host"); err == nil {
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
	cmd := exec.Command(exe, "permissions", "guide", permission)
	cmd.Env = os.Environ()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		a.notify(i18n.Tf("Cannot open the permission guide: %v", "无法打开权限引导：%v", err), true)
		return
	}
	_ = cmd.Process.Release()
}
