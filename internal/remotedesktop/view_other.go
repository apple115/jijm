//go:build !darwin || ios

package remotedesktop

func NewSurfacePresenter() SurfacePresenter {
	return newBitmapPresenter()
}
