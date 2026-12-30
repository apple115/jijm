//go:build darwin && !ios

package remotedesktop

import "github.com/egoist/mygo/ui"

func (p *darwinPresenter) FallbackBitmap() *ui.Bitmap { return nil }
