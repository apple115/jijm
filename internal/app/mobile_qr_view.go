package app

import (
	"github.com/egoist/mygo/plugins/camera"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobileQRScannerView() {
	open := sel(a, func() bool { return a.mobileUI.qrOpen })
	ui.Show(open, func() {
		var cam *camera.Camera
		camErr := ""
		handled := false
		if a.win != nil {
			var err error
			cam, err = camera.New(a.win, camera.Options{
				OnCode: func(code camera.Code) {
					if handled || code.Text == "" {
						return
					}
					handled = true
					a.submit(func() {
						a.HandleIncomingPairingURL(code.Text)
					})
				},
			})
			if err != nil {
				camErr = err.Error()
			}
		} else {
			camErr = i18n.T("Camera unavailable", "相机不可用")
		}
		if cam != nil {
			c := cam
			ui.OnCleanup(func() { c.Destroy() })
		}

		pairSig := a.bindString(&a.mobileUI.pairInput)
		ui.Column().Label("mobile.qr.cover").Style(
			jui.PageInMotion(),
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Height(46), s.NoShrink(true),
				s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(s.Palette.Surface),
				s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
			).Children(func() {
				a.mobileIconButton(jui.IconClose, "qr.close", i18n.T("Close", "关闭"), nil, func() {
					a.mobileUI.qrOpen = false
					a.publishUI()
				})
				ui.Text(i18n.T("Scan Pairing QR", "扫描配对二维码")).Style(s.Grow(1), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})

			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.Hex("#09090b"))).Children(func() {
				if cam != nil {
					ui.WebView(cam).Style(s.Width(s.Fill), s.Height(s.Fill))
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(jui.Space24), s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconKey).Style(s.FontSize(28), s.TextColor(s.Hex("#a1a1aa")))
					ui.Text(i18n.T("Camera unavailable on this device. Paste the pairing link below.", "当前设备相机不可用，请在下方粘贴配对链接。")).Style(mobileFontSize(13.5), s.TextColor(s.Hex("#e4e4e7")))
					if camErr != "" {
						ui.Text(camErr).Style(mobileFontSize(12), s.TextColor(s.Hex("#a1a1aa")))
					}
				})
			})

			ui.Row().Style(
				s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(s.Palette.Surface),
				s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.TextInput(pairSig).Label("qr.manualField").Placeholder("jijm://pair?...").
					Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						mobileFontSize(13))
				a.mobilePillButton(i18n.T("Connect", "连接"), "qr.manualSubmit", true, func() {
					a.HandleIncomingPairingURL(a.mobileUI.pairInput)
				}).Style(s.Height(36))
			})
		})
	})
}
