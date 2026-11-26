package app

import (
	"context"

	"jijm/internal/screencast"
)

// ScreenCastAvailable advertises the GUI's own recording permission.
func (a *App) ScreenCastAvailable() bool { return screencast.Available() }

func (a *App) CaptureScreen(ctx context.Context, config screencast.Config, deliver func(context.Context, screencast.Frame) error) error {
	return screencast.Capture(ctx, config, deliver)
}

func (a *App) CanControlScreen() bool { return screencast.CanControl() }

func (a *App) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}

func (a *App) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {
	return screencast.Windows(ctx)
}

func (a *App) requestScreenRecording() {
	a.requestScreenCastPermission(screencast.RequestRecording, "请在 macOS 系统设置的屏幕录制权限中允许 jijm，再重新打开应用")
}

func (a *App) requestScreenControl() {
	a.requestScreenCastPermission(screencast.RequestControl, "请在 macOS 系统设置的辅助功能权限中允许 jijm")
}

func (a *App) requestScreenCastPermission(request func() bool, guidance string) {
	go func() {
		ok := request()
		a.submit(func() {
			if ok {
				a.notify("已授权，手机重新连接后可使用", false)
			} else {
				a.notify(guidance, false)
			}
		})
	}()
}
