package app

import (
	"strings"

	"jijm/internal/iosnative/iossketch"
	"jijm/internal/iosnative/iosspeech"
)

type mobileSketchState struct {
	canvas       iossketch.SketchCanvas
	tool         string
	color        string
	width        float64
	pencilOnly   bool
	pencilInit   bool
	canUndo      bool
	canRedo      bool
	confirmClear bool
	errMsg       string
}

type mobileDictationState struct {
	svc iosspeech.Dictation
}

func (a *App) toggleMobileDictation() {
	if a.mobileUI.dictating {
		a.mobileUI.dictating = false
		if a.mobileDictation.svc != nil {
			a.mobileDictation.svc.Stop()
		}
		a.publishUI()
		return
	}
	if a.mobileDictation.svc == nil {
		svc, err := iosspeech.NewDictation()
		if err != nil {
			a.mobileUI.dictationErr = "当前设备不支持语音识别"
			a.notify(a.mobileUI.dictationErr, true)
			a.publishUI()
			return
		}
		a.mobileDictation.svc = svc
	}
	a.mobileUI.dictating = true
	a.mobileUI.dictationErr = ""
	a.mobileUI.dictationBase = a.draft
	a.mobileUI.dictationText = ""
	a.publishUI()

	err := a.mobileDictation.svc.Start("zh-CN", func(transcript string, isFinal bool, errMsg string) {
		a.submit(func() {
			if errMsg != "" {
				a.mobileUI.dictating = false
				a.mobileUI.dictationErr = errMsg
				a.notify("语音输入："+errMsg, true)
				a.publishUI()
				return
			}
			if transcript != "" {
				a.mobileUI.dictationText = transcript
				sep := ""
				if base := a.mobileUI.dictationBase; base != "" && !strings.HasSuffix(base, " ") && !strings.HasSuffix(base, "\n") {
					sep = " "
				}
				a.draft = a.mobileUI.dictationBase + sep + transcript
			}
			if isFinal {
				a.mobileUI.dictating = false
			}
			a.publishUI()
		})
	})
	if err != nil {
		a.mobileUI.dictating = false
		a.mobileUI.dictationErr = err.Error()
		a.notify("启动语音输入失败："+err.Error(), true)
		a.publishUI()
	}
}

func (a *App) ensureSketchCanvas() iossketch.SketchCanvas {
	st := &a.mobileSketch
	if st.canvas != nil {
		return st.canvas
	}
	if st.tool == "" {
		st.tool = "pen"
	}
	if st.color == "" {
		st.color = "#C4342F"
	}
	if st.width <= 0 {
		st.width = 3.0
	}
	if !st.pencilInit {
		st.pencilInit = true
		st.pencilOnly = true
	}
	v, err := iossketch.NewSketchCanvas()
	if err != nil {
		st.errMsg = "当前设备不支持 PencilKit 画板"
		return nil
	}
	v.SetToolStyle(st.tool, st.color, st.width)
	v.SetPencilOnly(st.pencilOnly && !a.paper.phoneRedPen)
	v.OnChanged(func(canUndo, canRedo bool) {
		a.submit(func() {
			st.canUndo = canUndo
			st.canRedo = canRedo
			a.publishUI()
		})
	})
	v.OnStrokesChanged(func(addedJSON, deletedIDsJSON string) {
		a.submit(func() {
			a.applySketchStrokeDiff(addedJSON, deletedIDsJSON)
		})
	})
	v.OnPencilAction(func(action string) {
		a.submit(func() {
			if strings.HasSuffix(action, ":eraser") {
				st.tool = "eraser"
			} else if strings.HasSuffix(action, ":pen") {
				st.tool = "pen"
			}
			a.publishUI()
		})
	})
	st.canvas = v
	st.errMsg = ""
	a.syncSketchCanvasFromActivePage()
	return v
}

func (a *App) sendSketchToDraft() {
	if a.mobileSketch.canvas == nil {
		return
	}
	pngData, err := a.mobileSketch.canvas.ExportPNG()
	if err != nil || len(pngData) == 0 {
		a.notify("导出草图失败", true)
		return
	}
	a.attachClipboardImageData(pngData)
	a.mobileUI.sketchOpen = false
	a.mobileUI.activeMod = mobileModChat
	a.publishUI()
}
