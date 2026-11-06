package app

import (
	"encoding/json"
	"strings"
)

// IDs carry enough context for a click after a restart or worker removal.
// Old run:<id> notifications remain readable.
type notificationTarget struct {
	Run     string `json:"run,omitempty"`
	Chat    string `json:"chat,omitempty"`
	Project string `json:"project,omitempty"`
}

func notificationID(target notificationTarget) string {
	data, _ := json.Marshal(target)
	return "jijm:" + string(data)
}

func (a *App) RevealNotification(id string) {
	if run, ok := strings.CutPrefix(id, "run:"); ok {
		a.RevealRun(run)
		return
	}
	if id == "settings:notifications" {
		a.submit(func() {
			a.openSettings()
			if a.win != nil {
				a.win.Focus()
			}
		})
		return
	}
	data, ok := strings.CutPrefix(id, "jijm:")
	var target notificationTarget
	if !ok || json.Unmarshal([]byte(data), &target) != nil || target == (notificationTarget{}) {
		return
	}
	if a.win == nil {
		a.notifications.pending = &target
		return
	}
	a.submit(func() {
		a.notifications.pending = &target
		a.applyNotificationTarget()
	})
}

func (a *App) applyNotificationTarget() {
	target := a.notifications.pending
	if target == nil {
		return
	}
	if target.Chat != "" {
		if c := a.chatByID(target.Chat); c != nil {
			a.selectChat(c.meta.ID)
		} else if !a.chatsLoaded {
			return
		}
	}
	if target.Run != "" {
		if _, ok := a.runByID(target.Run); ok {
			a.revealRun(target.Run)
		} else if !a.notifySeeded {
			return
		}
	}
	if target.Chat == "" && target.Project != "" {
		if _, ok := a.projectByID(target.Project); ok {
			a.selectedProjectID = target.Project
		}
	}
	a.notifications.pending = nil
	if a.win != nil {
		a.win.Focus()
	}
}
