package app

func (a *App) onStateLoop(fn func()) {
	if a.post == nil {
		fn()
		return
	}
	done := make(chan struct{})
	a.post(func() {
		defer close(done)
		fn()
	})
	<-done
}
