//go:build !darwin || ios

package app

import "jijm/internal/i18n"

func (a *App) openHostPermissionGuide(string) {
	a.notify(i18n.T("macOS only.", "仅限 macOS。"), true)
}
