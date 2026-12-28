package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

// Engine env editing from the phone: the host's entries are presented as
// one editable export-format text (one export per line, '#' disables,
// [engine] sections scope lines to an engine). Saving replaces the host's
// whole store; the host validates, judges applicability per engine, and
// applies to its engine subprocesses at their next start.
func (a *App) mobileFetchEngineEnv(hostID string) {
	if a.mobileUI.engineEnvLoading && a.mobileUI.engineEnvHostID == hostID {
		return
	}
	a.mobileUI.engineEnvHostID = hostID
	a.mobileUI.engineEnvLoading = true
	a.mobileUI.engineEnvErr = ""
	a.publishUI()
	a.mobileEngineEnvCall(hostID, model.EngineEnvRequest{Action: "get_text"})
}

func (a *App) mobileEngineEnvCall(hostID string, req model.EngineEnvRequest) {
	link, err := a.botHostLink(hostID)
	if err != nil {
		a.mobileUI.engineEnvLoading = false
		a.mobileUI.engineEnvErr = err.Error()
		a.publishUI()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var result model.EngineEnvResult
		callErr := link.Call(ctx, "engine.env", req, &result)
		a.submit(func() {
			if a.stopping || a.mobileUI.engineEnvHostID != hostID {
				return
			}
			a.mobileUI.engineEnvLoading = false
			switch {
			case callErr != nil:
				a.mobileUI.engineEnvErr = callErr.Error()
			case result.Error != "":
				a.mobileUI.engineEnvErr = result.Error
			default:
				a.mobileUI.engineEnvEntries = result.Entries
				if req.Action == "get_text" {
					a.mobileUI.engineEnvText = result.Text
				}
			}
			a.publishUI()
		})
	}()
}

func (a *App) mobileEngineEnvSection(hostID string) {
	textSig := a.bindString(&a.mobileUI.engineEnvText)
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
		ui.Text(i18n.T("Env Vars", "环境变量")).Style(mobileFontSize(11.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		ui.Text(i18n.T("One export per line, stored on this host. '#' disables a line; a [pi]/[claude]/[codex]/[agy] header scopes the lines under it to that engine. Takes effect at the next engine start.", "每行一条 export，保存在这台主机上。# 开头表示停用；[pi]/[claude]/[codex]/[agy] 分段只对该引擎生效。保存后下一会话生效。")).Style(mobileFontSize(11.5), s.TextColor(s.Palette.TextMuted))
		if a.mobileUI.engineEnvHostID == hostID {
			if a.mobileUI.engineEnvLoading {
				ui.Text(i18n.T("Loading…", "加载中…")).Style(mobileFontSize(12), s.TextColor(s.Palette.TextMuted))
			}
			if a.mobileUI.engineEnvErr != "" {
				ui.Text(a.mobileUI.engineEnvErr).Style(mobileFontSize(12), s.TextColor(s.Palette.Danger))
			}
			if len(a.mobileUI.engineEnvEntries) > 0 {
				applied := 0
				for _, e := range a.mobileUI.engineEnvEntries {
					if e.Applied {
						applied++
					}
				}
				ui.Text(fmt.Sprintf(i18n.T("%d entries · %d applied on this host", "%d 条 · %d 条已在本机应用"), len(a.mobileUI.engineEnvEntries), applied)).Style(mobileFontSize(11.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		}
		ui.TextArea(textSig).Label("settings.engineEnv.text").
			Placeholder("# [pi]\n# export OPENCODE_API_KEY=...\n[all]\n# export ANTHROPIC_API_KEY=...").
			Style(s.Width(s.Fill), s.Height(190), s.Padding(jui.Space12), s.Radius(jui.RadiusSM),
				s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Font("monospace"), mobileFontSize(12.5))
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			a.mobilePillButton(i18n.T("Save", "保存"), "settings.engineEnv.save", true, func() {
				a.mobileUI.engineEnvLoading = true
				a.mobileUI.engineEnvErr = ""
				a.publishUI()
				a.mobileEngineEnvCall(hostID, model.EngineEnvRequest{
					Action: "set_text",
					Text:   strings.TrimRight(a.mobileUI.engineEnvText, " \t\r\n") + "\n",
				})
			}).Style(s.Height(36), s.Padding(0, jui.Space12))
			a.mobilePillButton(i18n.T("Reload", "重载"), "settings.engineEnv.reload", false, func() {
				a.mobileFetchEngineEnv(hostID)
			}).Style(s.Height(36), s.Padding(0, jui.Space12))
		})
	})
}
