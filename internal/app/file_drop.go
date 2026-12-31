package app

import (
	"jijm/internal/remote"
)

// Finder (or any file manager) drag-and-drop: files dropped anywhere on
// the window land in the active chat's draft — images by the image path,
// everything else as a file attachment, exactly like the pickers behind
// the composer buttons. The composer box additionally takes the drop
// itself so it can show it would take the files (OnFileDragOver); the
// window handler gets everything no element takes.

// handleDroppedFiles is the system drop entry point; it hops to the UI
// thread and reads the files off it, like the pickers.
func (a *App) handleDroppedFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	a.submit(func() { a.beginFileDrop(paths) })
}

// beginFileDrop runs on the UI thread: it refuses drops that cannot go to
// the draft, captures the draft limits, then prepares the loads in the
// background and installs them through the pickers' install path, so a
// chat switch while reading drops them with a notice instead of landing
// in the wrong chat.
func (a *App) beginFileDrop(paths []string) {
	if len(paths) == 0 {
		return
	}
	if refusal, refused := a.fileDropRefusal(); refused {
		if refusal != "" {
			a.notify(refusal, true)
		}
		return
	}
	chatID := a.activeChatID
	imgMax := max(0, maxDraftChatImages()-len(a.draftImages))
	imgBudget := max(0, a.draftImageBudget(a.active())-totalImageBytes(a.draftImages))
	attMax := max(0, remote.MaxChatAttachments-len(a.draftAttachments))
	imgPaths, attPaths := partitionDropPaths(paths)
	go func() {
		images := prepareImagePaths(imgPaths, imgMax, imgBudget)
		attachments := prepareAttachmentPaths(attPaths, attMax)
		a.submit(func() {
			if len(images) > 0 {
				a.installPickedImages(chatID, images)
			}
			if len(attachments) > 0 {
				a.installPickedAttachments(chatID, attachments)
			}
		})
	}()
}

// addDroppedPaths is the synchronous form of a drop, for callers already
// on the UI thread; it installs through the same add paths the tests use.
func (a *App) addDroppedPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	if refusal, refused := a.fileDropRefusal(); refused {
		if refusal != "" {
			a.notify(refusal, true)
		}
		return
	}
	imgPaths, attPaths := partitionDropPaths(paths)
	if len(imgPaths) > 0 {
		a.addImagePaths(imgPaths)
	}
	if len(attPaths) > 0 {
		a.addAttachmentPaths(attPaths)
	}
}

// fileDropRefusal reports why a drop cannot go to the draft, with the
// notice to show (empty when the drop is refused silently, behind a
// modal surface, or when refused is false and the drop may proceed).
func (a *App) fileDropRefusal() (string, bool) {
	c := a.active()
	if c == nil {
		return "无打开对话，文件未添加", true
	}
	if c.btw.open {
		return "旁白不支持附件，文件未添加", true
	}
	if a.remoteDesktopFocused() {
		return "远程桌面正在接收输入，拖入的文件未添加", true
	}
	if a.settingsOpen || a.archive.open || a.commandPalette.open {
		return "", true
	}
	return "", false
}

// partitionDropPaths splits dropped paths into images (by extension, the
// same test the image picker path uses) and plain file attachments.
func partitionDropPaths(paths []string) (images, files []string) {
	for _, path := range paths {
		if _, ok := imageMime(path); ok {
			images = append(images, path)
		} else {
			files = append(files, path)
		}
	}
	return images, files
}
