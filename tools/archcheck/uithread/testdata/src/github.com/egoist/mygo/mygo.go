package mygo

type Window struct{}

func (*Window) Update(fn func()) {}
func (*Window) Focus()           {}

func RunOnMain(fn func()) {}
