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

	SetToolStyle(tool string, colorHex string, width float64)

	SetPencilOnly(only bool)

	SetReadOnly(readOnly bool)

	Undo()

	Redo()

	Clear()

	CanUndoRedo() UndoState

	ExportPNG() ([]byte, error)

	SaveDrawing() ([]byte, error)

	LoadDrawing(data []byte) error

	ExportStrokesJSON() ([]byte, error)

	LoadRemoteStrokesJSON(data []byte) error

	OnChanged(f func(canUndo, canRedo bool)) io.Closer

	OnStrokesChanged(f func(addedJSON, deletedIDsJSON string)) io.Closer

	OnPencilAction(f func(action string)) io.Closer
}
