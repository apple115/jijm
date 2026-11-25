package app

import "github.com/egoist/mygo/ui"

type mobilePairingQRState struct {
	qr ui.ImageSource
}

func (s *mobilePairingQRState) setQRPNG(png []byte) error {
	src, err := ui.DecodeImage(png)
	if err != nil {
		return err
	}
	s.qr = src
	return nil
}

func (s *mobilePairingQRState) clearQR() {
	s.qr = nil
}
