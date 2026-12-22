// Package iossketch wraps PencilKit PKCanvasView as a MyGo iOS native view.
package iossketch

import (
	"io"

	"github.com/egoist/mygo/native"
)

// UndoState reports undo/redo availability.
type UndoState struct {
	CanUndo bool
	CanRedo bool
}

// SketchCanvas provides an Apple Pencil and finger drawing surface.
//
//mygo:native
type SketchCanvas interface {
	native.View
	io.Closer
	// SetTool selects "pen" or "eraser" and sets the stroke width in points.
	SetTool(tool string, width float64)
	// Undo reverts the last stroke.
	Undo()
	// Redo reapplies the last undone stroke.
	Redo()
	// Clear empties the canvas.
	Clear()
	// CanUndoRedo returns the current undo/redo availability.
	CanUndoRedo() UndoState
	// ExportPNG renders the drawing on white paper as PNG bytes.
	ExportPNG() ([]byte, error)
	// SaveDrawing returns serialized PKDrawing data.
	SaveDrawing() ([]byte, error)
	// LoadDrawing restores serialized PKDrawing data.
	LoadDrawing(data []byte) error
	// OnChanged notifies Go when strokes or undo availability change.
	OnChanged(f func(canUndo, canRedo bool)) io.Closer
}
