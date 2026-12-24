package app

import (
	"context"
	"fmt"
	"jijm/internal/host"
	"jijm/internal/i18n"
	"jijm/internal/remote"
	"os"
	"path/filepath"
	"strings"
)

// pickerStartPath keeps a non-empty field value and uses the machine's
// home only when the field is empty. A relative value is an error; it is
// never joined with a guess.
func pickerStartPath(ctx context.Context, exec execCaller, on, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		if !filepath.IsAbs(value) {
			return "", fmt.Errorf(i18n.T("Path %q is not absolute", "路径 %q 不是绝对路径"), value)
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

// listPathDir lists one absolute directory on the target machine through
// host.Files().DirList (backed by hcFilesRunner), never through this
// process's filesystem.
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

// listHostPathDir lists one absolute directory on a paired host through
// dir.list, never through this process's filesystem.
func listHostPathDir(ctx context.Context, caller projectHostCaller, path string) (string, []pathEntry, error) {
	var res remote.DirListResult
	if err := caller.Call(ctx, "dir.list", map[string]any{"path": path}, &res); err != nil {
		return "", nil, err
	}
	// The host already answers dirs first, then by name; re-sorting by name
	// here would lose that order.
	entries := make([]pathEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		if entry.Name == "" {
			continue
		}
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir})
	}
	return res.Path, entries, nil
}

// openPathPicker starts at the field's absolute value, or at the target
// machine's home when the field is empty. The first listing decides
// whether the starting directory is readable.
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
		p.err = fmt.Sprintf(i18n.T("Path %q is not absolute", "路径 %q 不是绝对路径"), value)
		return
	}
	if value != "" {
		p.path = filepath.Clean(value)
	}

	client := a.hc
	if client == nil {
		p.loading = false
		p.err = i18n.T("hc not connected", "hc 未连接")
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
				// Leaving path empty makes retry repeat the whole open,
				// including the home fallback.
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

// openHostPathPicker opens the picker on a paired host. The field's
// absolute value is listed first; when the field is empty dir.list answers
// the host user's home, so this process's home is never substituted.
func (a *App) openHostPathPicker(field, hostID string) {
	p := &a.pathPicker
	p.open = true
	p.field = field
	p.mode = pathPickerModeDir
	p.on = ""
	p.hostID = strings.TrimSpace(hostID)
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
	if value != "" && !filepath.IsAbs(value) {
		p.loading = false
		p.err = fmt.Sprintf(i18n.T("Path %q is not absolute", "路径 %q 不是绝对路径"), value)
		return
	}
	if value != "" {
		p.path = filepath.Clean(value)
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

// pathPickerSummary names the picker's target the way the project
// surfaces do: a paired host with its state, or the machine as the forms
// show it. A host is never called local.
func (a *App) pathPickerSummary() string {
	p := &a.pathPicker
	if p.hostID != "" {
		label, _, _ := projectHostSummary(p.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		return label
	}
	return a.machineSummary(p.on)
}
