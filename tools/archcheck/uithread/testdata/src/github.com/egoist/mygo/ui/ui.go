package ui

type Element struct{}
type Handle struct{}
type Context struct{}

func Text(s string) Element { return Element{} }
