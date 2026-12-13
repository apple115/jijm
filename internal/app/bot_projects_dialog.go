package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// botProjectsDialogState is the bot's project manager: the projects it may
// work in, each with its current owner, and the one ownership confirmation
// the person has opened from a row.
type botProjectsDialogState struct {
	open   bool
	homeID string
	botID  string
	// confirm is the pending assignment, shown in place of the list. It
	// changes nothing until confirmed.
	confirm *botOwnerChange
	err     string
}

// botOwnerChange is one project assignment awaiting confirmation.
type botOwnerChange struct {
	projectID string
	homeID    string
	botID     string
}

// openBotProjects shows every work project a bot may take over. The bot is
// named by the project that holds its record and its own key.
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

// requestBotOwnerChange opens the confirmation for one project. The current
// owner is read here, not on confirm, so the dialog names what will change.
func (a *App) requestBotOwnerChange(d *botProjectsDialogState, project Project) {
	d.confirm = &botOwnerChange{
		projectID: strings.TrimSpace(project.ID),
		homeID:    d.homeID,
		botID:     d.botID,
	}
	d.err = ""
	a.publishUI()
}

// confirmBotOwnerChange applies the confirmed assignment. The list stays open
// on an error, with the reason under it.
func (a *App) confirmBotOwnerChange(d *botProjectsDialogState) {
	change := d.confirm
	if change == nil {
		return
	}
	if err := a.assignBotOwner(change.projectID, change.homeID, change.botID); err != nil {
		d.err = err.Error()
		a.publishUI()
		return
	}
	d.confirm = nil
	d.err = ""
	a.publishUI()
}

// botProjectsDialogView draws the project manager or its confirmation.
func (a *App) botProjectsDialogView() {
	d := &a.botProjectsDialog
	ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
		ui.DynamicOn(a.workbenchRepaint().Get, func(uint64) {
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
	ui.Column().Label("manage bot projects").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text(i18n.Tf(
			"Assign local projects to %s. Each project keeps its own chats, files and memory.",
			"把本地项目交给 %s 负责。每个项目保留自己的对话、文件和记忆。", botEntryName(bot, nil))).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		choices := a.botProjectChoices()
		if len(choices) == 0 {
			ui.Text(i18n.T("No local projects to assign.", "没有可分配的本地项目。")).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(6, 0))
			return
		}
		ui.ScrollView().Label("bot project list").Style(s.Width(s.Fill), s.MaxHeight(330), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, project := range choices {
					a.botProjectRow(d, project, bot)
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
// owner, and whether the managed bot is a collaborator there today.
func (a *App) botProjectRow(d *botProjectsDialogState, project Project, bot Bot) {
	ownerName := a.projectOwnerName(project)
	if ownerName == "" {
		ownerName = i18n.T("nobody", "无")
	}
	member := botIsProjectMember(project, d.homeID, d.botID)
	ui.Column().Label("bot project "+project.ID).
		Style(s.Width(s.Fill), s.Gap(4), s.Padding(8, 9), s.Radius(8),
			s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(project.Name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500),
					s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				if member {
					ui.Text(i18n.T("Collaborator", "协作者")).Style(
						s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted),
						s.Padding(1, 5), s.Radius(4), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
				}
				ui.Spacer()
				actionButton(actionNeutral, i18n.T("Change owner", "更改负责人"),
					"change bot owner "+project.ID,
					i18n.T("Assign this project to the Bot", "把这个项目交给这个 Bot 负责"),
					false, func() { a.requestBotOwnerChange(d, project) })
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(project.Path).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)),
					s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				ui.Spacer()
				ui.Text(i18n.T("Current owner: "+ownerName, "当前负责人："+ownerName)).Style(
					s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
}

// botOwnerConfirmBody names the transfer in both directions and the project's
// own bot, whose access an assignment never removes.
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
	if oldName == "" {
		oldName = i18n.T("nobody", "无")
	}
	title, detail := i18n.T("Transfer ownership", "转移所有权"),
		i18n.Tf("from %s to %s", "从 %s 转给 %s", oldName, newName)
	if oldName == newName {
		title = i18n.T("Confirm owner", "确认负责人")
		detail = i18n.Tf("%s stays the owner", "%s 继续担任负责人", newName)
	}
	dialogHeader(jui.IconBot, title, target.Name, "cancel bot owner change", func() {
		d.confirm = nil
		a.publishUI()
	})
	ui.Column().Label("confirm bot owner").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(detail).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(500), s.TextColor(s.Palette.Text))
		ui.Text(i18n.Tf("%s keeps collaborator access to the project",
			"%s 保留这个项目的协作者身份", projectPrimaryBotName(target))).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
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
		actionButton(actionPrimary, i18n.T("Confirm", "确认"), "confirm bot owner", "", false, func() {
			a.confirmBotOwnerChange(d)
		})
	})
}
