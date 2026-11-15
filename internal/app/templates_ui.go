package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// The local machine gets its own key so a remote that happens to be called
// "local" cannot share its precheck (docs/architecture.md 4.5).
const localTemplateKey = "\x00local"

// remoteHomeLine asks a remote shell for its home. hc does not expand ~,
// so the template path is always built from the target machine's own
// $HOME; a missing answer is an error, never a guessed path.
const remoteHomeLine = `printf %s "$HOME"`

// installTimeout covers InstallTemplates' own read pass plus up to three
// writes: a cold remote may exceed the read timeout, while a partial
// install must still be reported (docs/architecture.md 4.5).
const installTimeout = 30 * time.Second

// templateCheckState is one machine's cached template precheck. Every
// field is plain data, owned by the UI thread.
type templateCheckState struct {
	precheck   TemplatePrecheck
	home       string
	homeErr    string
	loading    bool
	installing bool
	checked    bool
	at         time.Time
	selected   TemplateKind
	// installErr is an install failure kept in the details pane. It stays
	// until the next explicit install or refresh, not for a toast's four
	// seconds.
	installErr string
}

// templateSummary is a precheck sorted into the three states the UI draws.
type templateSummary struct {
	Installed []TemplateKind
	Missing   []TemplateKind
	Failed    []TemplateKind
}

func (s templateSummary) hasIssue() bool {
	return len(s.Missing) > 0 || len(s.Failed) > 0
}

// canInstall is true only when there is something missing and no read
// failure: InstallTemplates refuses to write after a failed read.
func (s templateSummary) canInstall() bool {
	return len(s.Missing) > 0 && len(s.Failed) == 0
}

// templateKindState is what one row of the modal shows.
type templateKindState int

const (
	templateInstalled templateKindState = iota
	templateMissing
	templateFailed
)

// summarizePrecheck partitions a precheck. A home failure makes every kind
// unreadable, including when there are no statuses to partition.
func summarizePrecheck(precheck TemplatePrecheck, homeErr string) templateSummary {
	var summary templateSummary
	if homeErr != "" && len(precheck.Statuses) == 0 {
		summary.Failed = append(summary.Failed, templateKinds...)
		return summary
	}
	for _, status := range precheck.Statuses {
		switch {
		case homeErr != "" || status.Err != nil:
			summary.Failed = append(summary.Failed, status.Kind)
		case status.Missing:
			summary.Missing = append(summary.Missing, status.Kind)
		default:
			summary.Installed = append(summary.Installed, status.Kind)
		}
	}
	return summary
}

func kindState(status TemplateStatus, homeErr string) templateKindState {
	switch {
	case homeErr != "" || status.Err != nil:
		return templateFailed
	case status.Missing:
		return templateMissing
	default:
		return templateInstalled
	}
}

// installEnabled is the install button's rule: something is missing, no
// read failed, and neither a check nor an install is in flight.
func installEnabled(summary templateSummary, loading, installing bool) bool {
	return !loading && !installing && summary.canInstall()
}

// templateButtonState is how a machine row's template button looks. It is
// never hidden: a clean machine keeps a muted button so the modal and a
// manual precheck stay reachable.
type templateButtonState int

const (
	templateButtonClean templateButtonState = iota
	templateButtonWarning
	templateButtonDanger
)

func templateButtonStateFor(summary templateSummary, checked bool) templateButtonState {
	if !checked {
		return templateButtonClean
	}
	switch {
	case len(summary.Failed) > 0:
		return templateButtonDanger
	case len(summary.Missing) > 0:
		return templateButtonWarning
	default:
		return templateButtonClean
	}
}

// cleanHome turns what os.UserHomeDir or $HOME said into the absolute path
// TemplatePath joins with. An empty or relative answer is an error; it is
// never replaced with a guess.
func cleanHome(raw string) (string, error) {
	home := strings.TrimSpace(raw)
	if home == "" {
		return "", errors.New("empty home")
	}
	home = filepath.Clean(home)
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("home %q is not absolute", home)
	}
	return home, nil
}

// homeFromExec reads machine.exec's answer to remoteHomeLine. A nonzero
// exit, a signal (nil Code) and a timeout are failures, not empty homes.
func homeFromExec(result hc.ExecResult, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if result.TimedOut {
		return "", errors.New("home lookup timed out")
	}
	if result.Code == nil {
		return "", errors.New("home lookup ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return "", fmt.Errorf("home lookup exited %d: %s", *result.Code, msg)
		}
		return "", fmt.Errorf("home lookup exited %d", *result.Code)
	}
	return cleanHome(result.Stdout)
}

func remoteHome(ctx context.Context, client execCaller, on string) (string, error) {
	return homeFromExec(client.Exec(ctx, hc.ExecSpec{On: on, Line: remoteHomeLine}))
}

// emptyPrecheck names every kind so a home failure still has rows to draw.
func emptyPrecheck(on string) TemplatePrecheck {
	precheck := TemplatePrecheck{On: on}
	for _, kind := range templateKinds {
		precheck.Statuses = append(precheck.Statuses, TemplateStatus{Kind: kind})
	}
	return precheck
}

func machineTemplateKey(m Machine) string {
	if m.Local {
		return localTemplateKey
	}
	return m.Name
}

func templateOn(key string) string {
	if key == localTemplateKey {
		return ""
	}
	return key
}

func kindList(kinds []TemplateKind) string {
	names := make([]string, len(kinds))
	for i, kind := range kinds {
		names[i] = "jijm-" + string(kind)
	}
	return strings.Join(names, ", ")
}

func templateIssueTip(summary templateSummary) string {
	var parts []string
	if len(summary.Missing) > 0 {
		parts = append(parts, "缺失 "+kindList(summary.Missing))
	}
	if len(summary.Failed) > 0 {
		parts = append(parts, "读取失败 "+kindList(summary.Failed))
	}
	return strings.Join(parts, "；")
}

// installResultText reports an install's outcome. A partial install is a
// failure that names what was written before it stopped.
func installResultText(installed []TemplateKind, err error) (text string, isErr bool) {
	switch {
	case err != nil && len(installed) > 0:
		return "模板安装失败（已安装 " + kindList(installed) + "）：" + err.Error(), true
	case err != nil:
		return "模板安装失败：" + err.Error(), true
	case len(installed) == 0:
		return "模板已安装", false
	default:
		return "模板已安装：" + kindList(installed), false
	}
}

func installTip(summary templateSummary, loading, installing bool) string {
	switch {
	case installing:
		return "安装中"
	case loading:
		return "预检中"
	case len(summary.Failed) > 0:
		return "读取失败：" + kindList(summary.Failed)
	case len(summary.Missing) == 0:
		return "已安装"
	default:
		return "安装 " + kindList(summary.Missing)
	}
}

// templateState returns the cached check for key, creating an empty one.
// It runs on the UI thread only.
func (a *App) templateState(key string) *templateCheckState {
	state := a.templates[key]
	if state == nil {
		state = &templateCheckState{}
		a.templates[key] = state
	}
	return state
}

// precheckAllTemplates checks this machine and every connected remote once.
// A machine already in the cache keeps its result until a person refreshes
// or installs.
func (a *App) precheckAllTemplates() {
	if a.hc == nil {
		return
	}
	for _, m := range a.machines {
		if !m.Local && m.State != "connected" {
			continue
		}
		key := machineTemplateKey(m)
		if _, ok := a.templates[key]; ok {
			continue
		}
		a.precheckTemplates(key)
	}
}

// precheckTemplates resolves the machine's home and reads the three
// templates in the background. Only plain data crosses to the goroutine;
// the result lands on the UI thread through submit.
func (a *App) precheckTemplates(key string) {
	client := a.hc
	if client == nil {
		return
	}
	state := a.templateState(key)
	if state.loading || state.installing {
		return
	}
	state.loading = true
	on := templateOn(key)
	local := key == localTemplateKey

	go func() {
		var home string
		var homeErr error
		if local {
			home, homeErr = os.UserHomeDir()
			if homeErr == nil {
				home, homeErr = cleanHome(home)
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			home, homeErr = remoteHome(ctx, client, on)
			cancel()
		}

		var precheck TemplatePrecheck
		if homeErr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			precheck = PrecheckTemplates(ctx, client, on, home)
			cancel()
		}

		a.submit(func() {
			state := a.templateState(key)
			state.loading = false
			state.checked = true
			state.at = time.Now()
			if homeErr != nil {
				state.home = ""
				state.homeErr = homeErr.Error()
				state.precheck = emptyPrecheck(on)
				return
			}
			state.home = home
			state.homeErr = ""
			state.precheck = precheck
		})
	}()
}

// openTemplates shows one machine's modal and starts a precheck, including
// for a machine that is not connected: the failure lands in the modal
// instead of leaving it stale. Precheck only reads; it never writes.
func (a *App) openTemplates(key string) {
	a.templateModalOn = key
	a.templateModalOpen = true
	a.templateState(key).installErr = ""
	a.precheckTemplates(key)
}

// installTemplates writes only the missing files, and only after this
// explicit click. A successful or failed install is reported with a toast
// and followed by a fresh precheck.
func (a *App) installTemplates(key string) {
	client := a.hc
	state := a.templates[key]
	if client == nil || state == nil || state.loading || state.installing ||
		state.home == "" || state.homeErr != "" {
		return
	}
	summary := summarizePrecheck(state.precheck, state.homeErr)
	if !summary.canInstall() {
		return
	}

	on, home := templateOn(key), state.home
	state.installing = true
	state.installErr = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
		defer cancel()
		installed, err := InstallTemplates(ctx, client, on, home)
		a.submit(func() {
			if state := a.templates[key]; state != nil {
				state.installing = false
			}
			text, isErr := installResultText(installed, err)
			if state := a.templates[key]; state != nil && isErr {
				state.installErr = text
			}
			a.notify(text, isErr)
			a.precheckTemplates(key)
		})
	}()
}

// machineTemplateButton is a sidebar row's always-present template button:
// warning or danger with the issue in its tooltip, and a muted template
// glyph when the machine is clean, unchecked, or not connected. Clicking it
// always opens the modal, where a precheck can be run by hand.
func (a *App) machineTemplateButton(t *ui.Theme, m Machine) (ic *ui.SVG, color ui.Color, tip string) {
	state := a.templates[machineTemplateKey(m)]
	if state == nil {
		return iconTemplate, t.TextMuted, "模板"
	}
	summary := summarizePrecheck(state.precheck, state.homeErr)
	switch templateButtonStateFor(summary, state.checked) {
	case templateButtonDanger:
		return sbError.rest, t.Danger, templateIssueTip(summary)
	case templateButtonWarning:
		return sbError.rest, t.Warning, templateIssueTip(summary)
	default:
		return iconTemplate, t.TextMuted, "模板"
	}
}

// templatesView separates the machine's template choices from the selected result.
func (a *App) templatesView(c *ui.Context) {
	key := a.templateModalOn
	dialogPanel(c, &a.templateModalOpen, "templates dialog", 450, func(width, height float32) {
		t := c.Theme()
		dialogHeader(c, iconTemplate, "模板", a.machineSummary(templateOn(key)), "close",
			func() { a.templateModalOpen = false })
		state := a.templateState(key)
		if len(state.precheck.Statuses) == 0 {
			ui.Column(c).Grow(1).MinHeight(0).Children(func() {
				switch {
				case state.loading:
					a.spinner(c, "templates:"+key, t.TextMuted)
				case state.homeErr != "":
					ui.Scroll(c).Grow(1).FillWidth().Children(func() {
						ui.Text(c, state.homeErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
					})
				case a.hc == nil:
					// Without hc the precheck never runs, so the body would be
					// blank with no clue why.
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, "hc 未连接，无法读取模板").FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).Label("templates need hc")
					})
				default:
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, "没有可安装的模板").FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).Label("no templates")
					})
				}
			})
		} else {
			selected := selectedTemplateStatus(state)
			if width < 560 || height < 300 {
				ui.Column(c).Grow(1).MinHeight(0).Gap(12).Children(func() {
					ui.Scroll(c).Height(132).Shrink(0).FillWidth().Children(func() { a.templateChoices(c, state) })
					dialogRule(c)
					ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() { a.templateDetails(c, selected, state) })
				})
			} else {
				ui.Row(c).Grow(1).MinHeight(0).Gap(20).Children(func() {
					ui.Scroll(c).Width(210).Shrink(0).FillHeight().Padding(0, 14, 0, 0).
						BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() { a.templateChoices(c, state) })
					ui.Scroll(c).Grow(1).MinWidth(0).FillHeight().Children(func() { a.templateDetails(c, selected, state) })
				})
			}
		}
		dialogRule(c)
		summary := summarizePrecheck(state.precheck, state.homeErr)
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			if state.loading || state.installing {
				a.spinner(c, "template-operation:"+key, t.TextMuted)
			} else if tip := templateIssueTip(summary); tip != "" {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.TextMuted).Tooltip(tip).Label("template issues")
			}
			ui.Spacer(c)
			iconButton(c, iconRefresh, "refresh templates", "重新预检", state.loading || state.installing,
				func() {
					state.installErr = ""
					a.precheckTemplates(key)
				})
			iconButton(c, iconDownload, "install templates", installTip(summary, state.loading, state.installing),
				!installEnabled(summary, state.loading, state.installing), func() { a.installTemplates(key) })
		})
	})
}

func selectedTemplateStatus(state *templateCheckState) TemplateStatus {
	for _, status := range state.precheck.Statuses {
		if status.Kind == state.selected {
			return status
		}
	}
	// Open on the first failure, then the first missing template, then installed.
	selected := state.precheck.Statuses[0]
	for _, status := range state.precheck.Statuses {
		if kindState(status, state.homeErr) > kindState(selected, state.homeErr) {
			selected = status
		}
	}
	state.selected = selected.Kind
	return selected
}

// templateKindDescription is the one line that says what a template is
// for, so its file name is not the whole story.
func templateKindDescription(kind TemplateKind) string {
	switch kind {
	case TemplateClaude:
		return "Claude Code 的启动模板"
	case TemplateCodex:
		return "Codex 的启动模板"
	case TemplatePi:
		return "pi 的启动模板"
	}
	return ""
}

func (a *App) templateChoices(c *ui.Context, state *templateCheckState) {
	ui.Column(c).FillWidth().Gap(3).Label("template choices").Children(func() {
		for _, status := range state.precheck.Statuses {
			glyph, color, tip := templateStatusAppearance(c.Theme(), status, state.homeErr)
			b := ui.ButtonBase(c.Key(string(status.Kind))).FillWidth().Justify(ui.Start).Gap(8).Padding(10, 8).
				Radius(6).Label("select template " + string(status.Kind)).Tooltip(tip).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color)
				ui.Column(c).Gap(1).MinWidth(0).Grow(1).Children(func() {
					ui.Text(c, "jijm-"+string(status.Kind)).FontSize(textSize(textInterface, 0)).SingleLine()
					ui.Text(c, templateKindDescription(status.Kind)).FontSize(textSize(textInterface, 0)).
						TextColor(c.Theme().TextMuted).SingleLine()
				})
			})
			if state.selected == status.Kind || b.Hovered() {
				b.Background(c.Theme().SurfaceHover)
			}
			if b.Clicked() {
				state.selected = status.Kind
			}
		}
	})
}

func (a *App) templateDetails(c *ui.Context, status TemplateStatus, state *templateCheckState) {
	t := c.Theme()
	glyph, color, tip := templateStatusAppearance(t, status, state.homeErr)
	summary := summarizePrecheck(state.precheck, state.homeErr)
	ui.Column(c).FillWidth().Gap(16).Label("template details").Children(func() {
		ui.Column(c).Gap(2).FillWidth().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color).Tooltip(tip).Label("template status")
				ui.Text(c, "jijm-"+string(status.Kind)).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
			})
			ui.Text(c, templateKindDescription(status.Kind)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if state.installErr != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
				ui.Text(c, state.installErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
			})
		}
		if status.Path != "" {
			ui.Text(c, status.Path).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).
				FillWidth().Tooltip(status.Path).Selectable()
		}
		errText := state.homeErr
		if errText == "" && status.Err != nil {
			errText = status.Err.Error()
		}
		switch {
		case errText != "":
			ui.Text(c, errText).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
		case status.Missing:
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "未安装").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				actionButton(c, actionPrimary, "安装缺失模板", "install missing templates",
					installTip(summary, state.loading, state.installing),
					!installEnabled(summary, state.loading, state.installing),
					func() { a.installTemplates(a.templateModalOn) })
			})
		case status.Content == "":
			ui.Text(c, "模板文件为空").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		default:
			ui.Text(c, status.Content).FontSize(textSize(textCode, 0)).Font("monospace").FillWidth().Selectable()
		}
	})
}

func (a *App) templateMachineLabel(key string) string {
	if key == localTemplateKey {
		return "local"
	}
	return key
}

func templateStatusAppearance(t *ui.Theme, status TemplateStatus, homeErr string) (*ui.SVG, ui.Color, string) {
	ic, color, tip := iconCheck, t.TextMuted, status.Path
	switch kindState(status, homeErr) {
	case templateMissing:
		ic, color = iconAlert, t.Warning
		tip = "缺失：" + status.Path
	case templateFailed:
		ic, color = iconAlert, t.Danger
		switch {
		case homeErr != "":
			tip = homeErr
		case status.Err != nil:
			tip = status.Err.Error()
		}
	}
	return ic, color, tip
}

func iconButtonTinted(c *ui.Context, ic *ui.SVG, label, tip string, color ui.Color, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}
