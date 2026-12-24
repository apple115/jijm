package iossketch

import (
	"io"

	"github.com/egoist/mygo/native"
)

type UndoState struct {
	CanUndo bool
	CanRedo bool
}

//mygo:native
type SketchCanvas interface {
	native.View
	io.Closer

	SetTool(tool string, width float64)

	Undo()

	Redo()

	Clear()

	CanUndoRedo() UndoState

	ExportPNG() ([]byte, error)

	SaveDrawing() ([]byte, error)

	LoadDrawing(data []byte) error

	OnChanged(f func(canUndo, canRedo bool)) io.Closer
}
