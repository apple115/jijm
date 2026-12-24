package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// botProjectsDialogState is the bot's project manager: the local work
// projects it may take over and the assignment confirmation opened from one.
type botProjectsDialogState struct {
	open       bool
	homeID     string
	botID      string
	confirm    *botOwnerChange
	err        string
	submitting bool
}

// botOwnerChange is one project assignment awaiting confirmation. Both ids
// empty clears the owner.
type botOwnerChange struct {
	projectID string
	homeID    string
	botID     string
}

// openBotProjects shows every local work project a bot may take over. The bot
// is named by its storage home and its own key.
func (a *App) openBotProjects(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if _, _, ok := a.managedBot(projectID, botID); !ok {
		return
	}
	a.botProjectsDialog = botProjectsDialogState{open: true, homeID: projectID, botID: botID}
	a.publishUI()
}

func (a *App) closeBotProjects() {
	a.botProjectsDialog = botProjectsDialogState{}
	a.publishUI()
}

// requestBotOwnerChange opens the confirmation for one project. A project the
// bot already owns confirms the clear; otherwise the confirmation assigns or
// transfers it.
func (a *App) requestBotOwnerChange(d *botProjectsDialogState, project Project) {
	change := &botOwnerChange{projectID: strings.TrimSpace(project.ID)}
	if !a.projectOwnedBy(project, d.homeID, d.botID) {
		change.homeID, change.botID = d.homeID, d.botID
	}
	d.confirm = change
	d.err = ""
	d.submitting = false
	a.publishUI()
}

func (a *App) projectOwnedBy(project Project, homeID, botID string) bool {
	return strings.TrimSpace(project.OwnerHomeID) == strings.TrimSpace(homeID) &&
		normalizeChatRef(project.OwnerBotID) == normalizeChatRef(botID)
}

// confirmBotOwnerChange submits the confirmed assignment to the host.
func (a *App) confirmBotOwnerChange(d *botProjectsDialogState) {
	change := d.confirm
	if change == nil || d.submitting {
		return
	}
	d.submitting = true
	d.err = ""
	a.publishUI()
	a.submitBotOwnerChange(change.projectID, change.homeID, change.botID, func(err error) {
		d.submitting = false
		if err != nil {
			d.err = err.Error()
			a.publishUI()
			return
		}
		d.confirm = nil
		a.publishUI()
	})
}

// botProjectsDialogKey snapshots what the dialog draws, so its body is
// rebuilt only when the content changes. Keying it on the repaint revision
// rebuilt the buttons every frame, replacing them between pointer down and
// up so clicks never landed.
type botProjectsDialogKey struct {
	hasConfirm                                    bool
	confirmProjectID, confirmHomeID, confirmBotID string
	err                                           string
	submitting                                    bool
	botOK                                         bool
	botName                                       string
	choices                                       string
}

func (a *App) botProjectsDialogSnapshot(d *botProjectsDialogState) botProjectsDialogKey {
	k := botProjectsDialogKey{err: d.err, submitting: d.submitting}
	if d.confirm != nil {
		k.hasConfirm = true
		k.confirmProjectID, k.confirmHomeID, k.confirmBotID = d.confirm.projectID, d.confirm.homeID, d.confirm.botID
	}
	if _, bot, ok := a.managedBot(d.homeID, d.botID); ok {
		k.botOK = true
		k.botName = botEntryName(bot, nil)
	}
	var choices strings.Builder
	for _, project := range a.botProjectChoices(d.homeID) {
		fmt.Fprintf(&choices, "%q|%q|%q|%q|%q|%q\n",
			project.ID, project.Name, project.Path, project.OwnerHomeID, project.OwnerBotID, a.projectOwnerName(project))
	}
	k.choices = choices.String()
	return k
}

// botProjectsDialogView draws the project manager or its confirmation.
func (a *App) botProjectsDialogView() {
	d := &a.botProjectsDialog
	snapshot := sel(a, func() botProjectsDialogKey { return a.botProjectsDialogSnapshot(d) })
	ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
		panel.Style(jui.DialogMotion())
		ui.DynamicOn(snapshot.Get, func(botProjectsDialogKey) {
			dialogBody(dialogWidthForm, func() {
				if d.confirm != nil {
					a.botOwnerConfirmBody(d)
					return
				}
				a.botProjectsListBody(d)
			})
		})
	})
}

func (a *App) botProjectsListBody(d *botProjectsDialogState) {
	_, bot, ok := a.managedBot(d.homeID, d.botID)
	if !ok {
		a.closeBotProjects()
		return
	}
	dialogHeader(jui.IconBot, i18n.T("Bot projects", "Bot 的项目"), "",
		"cancel bot projects", func() { a.closeBotProjects() })
	ui.Column().Label("manage bot projects").Style(s.Width(s.Fill), s.Gap(jui.Space12)).Children(func() {
		ui.Text(i18n.Tf(
			"Assign local projects to %s. Each project keeps its own chats, files and memory.",
			"把本地项目交给 %s 负责。每个项目保留自己的对话、文件和记忆。", botEntryName(bot, nil))).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		choices := a.botProjectChoices(d.homeID)
		if len(choices) == 0 {
			ui.Text(i18n.T("No local projects to assign.", "没有可分配的本地项目。")).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space8, 0))
			return
		}
		ui.ScrollView().Label("bot project list").Style(s.Width(s.Fill), s.MaxHeight(330), s.MinHeight(0)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
				for _, project := range choices {
					a.botProjectRow(d, project)
				}
			})
		})
	})
	ui.Show(func() bool { return d.err != "" }, func() {
		ui.Text(func() string { return d.err }).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
	})
	jui.DialogRule()
	dialogActionsAuto("esc", func() {
		actionButton(actionNeutral, i18n.T("Done", "完成"), "close bot projects", "", false, func() {
			a.closeBotProjects()
		})
	})
}

// botProjectRow is one assignable project: its name and path, its current
// owner, and the one action that assigns or clears it.
func (a *App) botProjectRow(d *botProjectsDialogState, project Project) {
	ownerName := a.projectOwnerName(project)
	owned := a.projectOwnedBy(project, d.homeID, d.botID)
	actionText, actionTip := i18n.T("Assign", "指派给这个 Bot"), i18n.T("Assign this project to the Bot", "把这个项目交给这个 Bot 负责")
	if owned {
		actionText, actionTip = i18n.T("Remove", "解除负责"), i18n.T("Stop this Bot from owning the project", "让这个 Bot 不再负责这个项目")
	} else if ownerName != "" {
		actionText = i18n.T("Change owner", "更改负责人")
	}
	ownerText := i18n.T("Unassigned", "未分配")
	if ownerName != "" {
		ownerText = i18n.T("Current owner: "+ownerName, "当前负责人："+ownerName)
	}
	ui.Column().Label("bot project "+project.ID).
		Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM),
			s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(project.Name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500),
					s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				ui.Spacer()
				actionButton(actionNeutral, actionText, "change bot owner "+project.ID, actionTip,
					false, func() { a.requestBotOwnerChange(d, project) })
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(project.Path).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)),
					s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				ui.Spacer()
				ui.Text(ownerText).Style(s.FontSize(textSize(textInterface, -0.5)),
					s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
}

// botOwnerConfirmBody names the assignment or the clear in both directions.
func (a *App) botOwnerConfirmBody(d *botProjectsDialogState) {
	change := d.confirm
	target, ok := a.projectByID(change.projectID)
	if !ok {
		d.confirm = nil
		return
	}
	_, bot, _ := a.managedBot(change.homeID, change.botID)
	newName := botEntryName(bot, nil)
	oldName := a.projectOwnerName(target)
	clear := change.homeID == "" && change.botID == ""
	title, detail := i18n.T("Assign owner", "指派负责人"), ""
	if clear {
		title = i18n.T("Remove owner", "解除负责")
		if oldName == "" {
			oldName = BotDefaultName
		}
		detail = i18n.Tf("%s no longer owns this project", "%s 不再负责这个项目", oldName)
	} else if oldName != "" {
		title = i18n.T("Transfer ownership", "转移所有权")
		detail = i18n.Tf("from %s to %s", "从 %s 转给 %s", oldName, newName)
	} else {
		detail = i18n.Tf("%s will own this project", "%s 将负责这个项目", newName)
	}
	dialogHeader(jui.IconBot, title, target.Name, "cancel bot owner change", func() {
		d.confirm = nil
		a.publishUI()
	})
	ui.Column().Label("confirm bot owner").Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		ui.Text(detail).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(500), s.TextColor(s.Palette.Text))
	})
	ui.Show(func() bool { return d.err != "" }, func() {
		ui.Text(func() string { return d.err }).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
	})
	jui.DialogRule()
	dialogActionsAuto("esc", func() {
		actionButton(actionNeutral, i18n.T("Cancel", "取消"), "cancel bot owner", "", false, func() {
			d.confirm = nil
			a.publishUI()
		})
		actionButton(actionPrimary, i18n.T("Confirm", "确认"), "confirm bot owner", "",
			d.submitting, func() { a.confirmBotOwnerChange(d) })
	})
}
