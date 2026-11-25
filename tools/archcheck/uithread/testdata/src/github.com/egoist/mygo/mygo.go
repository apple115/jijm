package mygo

type Window struct{}

func (*Window) Update(fn func()) {}
func (*Window) Focus()           {}
