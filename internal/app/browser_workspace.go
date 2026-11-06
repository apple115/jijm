package app

// The embedded page has its own inspector, not the host window's inspector.
// mygo forwards these Page methods to the native WebView on each platform.
type browserDevTools interface {
	OpenDevTools()
	CloseDevTools()
	IsDevToolsOpened() bool
}
