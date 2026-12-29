package localstore

import (
	"sort"
	"strings"
	"sync/atomic"

	"jijm/internal/doc"
)

type WorkspaceProjection struct {
	HostNames           map[string]string
	ProjectHostBindings map[string]string
	TerminalPresets     []doc.TerminalPreset
	Assets              []doc.Asset
}

type WorkspaceView struct {
	snap atomic.Pointer[WorkspaceProjection]
}

func NewWorkspaceView() *WorkspaceView {
	v := &WorkspaceView{}
	v.snap.Store(&WorkspaceProjection{
		HostNames:           map[string]string{},
		ProjectHostBindings: map[string]string{},
	})
	return v
}

func (v *WorkspaceView) Update(ws *doc.Workspace) {
	if v == nil {
		return
	}
	if ws == nil {
		v.snap.Store(&WorkspaceProjection{
			HostNames:           map[string]string{},
			ProjectHostBindings: map[string]string{},
		})
		return
	}
	hosts := make(map[string]string, len(ws.Hosts))
	for id, row := range ws.Hosts {
		if row == nil {
			continue
		}
		if name := strings.TrimSpace(row.Name); name != "" {
			hosts[id] = name
		}
	}
	bindings := make(map[string]string, len(ws.Projects))
	for id, row := range ws.Projects {
		if row == nil || row.Deleted {
			continue
		}
		if hid := strings.TrimSpace(row.HostID); hid != "" {
			bindings[id] = hid
		}
	}
	presets := make([]doc.TerminalPreset, 0, len(ws.TerminalPresets))
	for id, row := range ws.TerminalPresets {
		if row == nil || row.Deleted {
			continue
		}
		var hcMap map[string]string
		if len(row.HostCommands) > 0 {
			hcMap = make(map[string]string, len(row.HostCommands))
			for k, val := range row.HostCommands {
				hcMap[k] = val
			}
		}
		presets = append(presets, doc.TerminalPreset{
			ID:           id,
			Name:         row.Name,
			Command:      row.Command,
			HostCommands: hcMap,
			CreatedAt:    row.CreatedAt,
		})
	}
	sort.SliceStable(presets, func(i, j int) bool {
		if presets[i].CreatedAt != presets[j].CreatedAt {
			return presets[i].CreatedAt < presets[j].CreatedAt
		}
		return presets[i].Name < presets[j].Name
	})
	assets := make([]doc.Asset, 0, len(ws.Assets))
	for id, row := range ws.Assets {
		if row == nil || row.Deleted {
			continue
		}
		assets = append(assets, doc.Asset{
			ID:        id,
			Kind:      row.Kind,
			Title:     row.Title,
			URL:       row.URL,
			Host:      row.Host,
			Port:      row.Port,
			Username:  row.Username,
			Domain:    row.Domain,
			ProjectID: row.ProjectID,
			ChatID:    row.ChatID,
			CreatedAt: row.CreatedAt,
		})
	}
	sort.SliceStable(assets, func(i, j int) bool {
		if assets[i].CreatedAt != assets[j].CreatedAt {
			return assets[i].CreatedAt < assets[j].CreatedAt
		}
		return assets[i].ID < assets[j].ID
	})
	v.snap.Store(&WorkspaceProjection{
		HostNames:           hosts,
		ProjectHostBindings: bindings,
		TerminalPresets:     presets,
		Assets:              assets,
	})
}

func (v *WorkspaceView) HostName(hostID string) string {
	if v == nil {
		return ""
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return ""
	}
	p := v.snap.Load()
	if p == nil {
		return ""
	}
	return p.HostNames[hostID]
}

func (v *WorkspaceView) ProjectHostBinding(projectID string) string {
	if v == nil {
		return ""
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return ""
	}
	p := v.snap.Load()
	if p == nil {
		return ""
	}
	return p.ProjectHostBindings[projectID]
}

func (v *WorkspaceView) TerminalPresets() []doc.TerminalPreset {
	if v == nil {
		return nil
	}
	p := v.snap.Load()
	if p == nil || len(p.TerminalPresets) == 0 {
		return nil
	}
	out := make([]doc.TerminalPreset, len(p.TerminalPresets))
	for i, item := range p.TerminalPresets {
		cp := item
		if len(item.HostCommands) > 0 {
			cp.HostCommands = make(map[string]string, len(item.HostCommands))
			for k, val := range item.HostCommands {
				cp.HostCommands[k] = val
			}
		}
		out[i] = cp
	}
	return out
}

func (v *WorkspaceView) Assets() []doc.Asset {
	if v == nil {
		return nil
	}
	p := v.snap.Load()
	if p == nil || len(p.Assets) == 0 {
		return nil
	}
	out := make([]doc.Asset, len(p.Assets))
	copy(out, p.Assets)
	return out
}
