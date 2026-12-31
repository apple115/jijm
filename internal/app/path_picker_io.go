package app

import (
	"context"
	"fmt"
	"jijm/internal/host"
	"jijm/internal/i18n"
	"jijm/internal/model"
	"jijm/internal/remote"
	"os"
	"path/filepath"
	"strings"
)

func pickerStartPath(ctx context.Context, exec execCaller, on, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		if !model.ValidDirListPath(value) {
			return "", fmt.Errorf(i18n.T("Not absolute: %q", "非绝对路径：%q"), value)
		}
		if model.IsWindowsAbs(value) {
			return model.CleanEnvPath("windows", value), nil
		}
		return filepath.Clean(value), nil
	}
	if on == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return cleanHome(home)
	}
	return remoteHome(ctx, exec, on)
}

func listPathDir(ctx context.Context, exec execCaller, on, path string) ([]pathEntry, error) {
	h := host.NewLocalHost(on, nil, nil, host.Caps{}).
		WithFiles(hcFilesRunner{exec: exec, timeout: readTimeout})
	res, err := h.Files().DirList(ctx, path)
	if err != nil {
		return nil, err
	}
	entries := make([]pathEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir})
	}
	return entries, nil
}

func listHostPathDir(ctx context.Context, caller projectHostCaller, env, path string) (string, []pathEntry, error) {
	params := map[string]any{"path": path}
	if env = strings.TrimSpace(env); env != "" {
		params["env"] = env
	}
	var res remote.DirListResult
	if err := caller.Call(ctx, "dir.list", params, &res); err != nil {
		return "", nil, err
	}

	entries := make([]pathEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		if entry.Name == "" {
			continue
		}
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir})
	}
	return res.Path, entries, nil
}

func fetchHostEnvironments(ctx context.Context, caller projectHostCaller) ([]model.HostEnvironment, error) {
	var res struct {
		Environments []model.HostEnvironment `json:"environments"`
	}
	if err := caller.Call(ctx, "host.environments", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Environments, nil
}

func (a *App) openPathPicker(field, on string) {
	p := &a.pathPicker
	p.open = true
	p.field = field
	p.mode = pathPickerModeFor(field)
	p.on = on
	p.hostID = ""
	p.seq++
	p.path = ""
	p.start = ""
	p.entries = nil
	p.err = ""
	p.fieldErr = ""
	p.picked = ""
	p.loading = true
	p.selected = -1
	p.scrollTop = true
	a.pathPickerRowsReset()

	value := strings.TrimSpace(a.pathPickerValue(field))
	if p.mode == pathPickerModeFile {
		a.openLocalFilePicker(value)
		return
	}
	if p.mode == pathPickerModeLocalDir {
		a.openLocalDirPicker(value)
		return
	}
	a.seedRecents(on)
	if value != "" && !filepath.IsAbs(value) {
		p.loading = false
		p.err = fmt.Sprintf(i18n.T("Not absolute: %q", "非绝对路径：%q"), value)
		return
	}
	if value != "" {
		p.path = filepath.Clean(value)
	}

	client := a.hc
	if client == nil {
		p.loading = false
		p.err = i18n.T("hc offline", "hc 离线")
		return
	}

	seq := p.seq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()

		start, entries, err := pickerOpenPath(ctx, client, on, value)
		a.submit(func() {
			p := &a.pathPicker
			if !p.open || p.seq != seq {
				return
			}
			p.loading = false
			if err != nil {

				p.path = ""
				p.entries = nil
				p.err = err.Error()
				return
			}
			p.path, p.start = start, start
			p.err = ""
			p.entries = entries
		})
	}()
}

func (a *App) openHostPathPicker(field, hostID, env string) {
	p := &a.pathPicker
	p.open = true
	p.field = field
	p.mode = pathPickerModeDir
	p.on = ""
	p.hostID = strings.TrimSpace(hostID)
	p.env = strings.TrimSpace(env)
	p.seq++
	p.path = ""
	p.start = ""
	p.entries = nil
	p.err = ""
	p.fieldErr = ""
	p.picked = ""
	p.loading = true
	p.selected = -1
	p.scrollTop = true
	a.pathPickerRowsReset()

	a.ensureProjectHostLink(p.hostID)
	a.seedHostRecents(p.hostID)
	value := strings.TrimSpace(a.pathPickerValue(field))
	if value != "" && !model.ValidDirListPath(value) {
		p.loading = false
		p.err = fmt.Sprintf(i18n.T("Not absolute: %q", "非绝对路径：%q"), value)
		return
	}
	if value != "" {
		p.path = model.CleanEnvPath(p.env, value)
	}
	a.loadHostPathPicker(value)
}

func localPickerHome() string {
	if home, err := os.UserHomeDir(); err == nil {
		if clean, cerr := cleanHome(home); cerr == nil {
			return clean
		}
	}
	return string(filepath.Separator)
}

func (a *App) pathPickerSummary() string {
	p := &a.pathPicker
	if p.hostID != "" {
		label, _, _ := projectHostSummary(p.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return label
	}
	return a.machineSummary(p.on)
}
