package iosterm

import (
	"io"

	"github.com/egoist/mygo/native"
)

type TermSize struct {
	Cols int
	Rows int
}

//mygo:native
type TermView interface {
	native.View
	io.Closer

	Feed(data []byte)

	SetAppearance(dark bool, fontSize float64)

	Focus()

	Blur()

	ToggleFocus()

	SendActionKey(key string)

	Reset()

	GetSize() TermSize

	PlainText() string

	OnInput(f func(data []byte)) io.Closer

	OnResize(f func(cols, rows int)) io.Closer
}
