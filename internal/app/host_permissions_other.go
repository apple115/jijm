//go:build !darwin || ios

package app

import "jijm/internal/i18n"

func (a *App) openHostPermissionGuide(string) {
	a.notify(i18n.T("Screen casting permissions are only used on macOS.", "投屏权限仅在 macOS 上需要。"), true)
}
