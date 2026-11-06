//go:build darwin

package native

func (b *backend) Permissions() Permissions {
	var permissions Permissions
	if cg, err := coreGraphics(); err == nil {
		permissions.ScreenCapture = cg.preflightScreenCaptureAccess()
		permissions.PostEvent = cg.preflightPostEventAccess()
	}
	if app, err := applicationServices(); err == nil {
		permissions.Accessibility = app.axIsProcessTrusted()
	}
	return permissions
}

func (b *backend) RequestScreenCapture() bool {
	cg, err := coreGraphics()
	if err != nil {
		return false
	}
	return cg.requestScreenCaptureAccess()
}
