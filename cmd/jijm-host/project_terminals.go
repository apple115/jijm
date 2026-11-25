package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/fsutil"
	"jijm/internal/hc"
	"jijm/internal/host"
)

type terminalName struct {
	Label string `json:"label,omitempty"`
	Name  string `json:"name,omitempty"`
}

type projectTerminalRows struct {
	runtime *hostRuntime
	pending map[string]host.ProjectTerminalRow
	closing map[string]bool
}

func (r *hostRuntime) projectTerminals() *host.HCProjectTerminals {
	rows := &projectTerminalRows{runtime: r, pending: make(map[string]host.ProjectTerminalRow), closing: make(map[string]bool)}
	r.projectRows = rows
	return host.NewHCProjectTerminals(host.HCProjectTerminalsConfig{
		HC: func() host.ProjectTerminalsHC { return r.client }, Rows: rows, State: rows, Submit: r.post,
		Stopping: func() bool { return r.ctx.Err() != nil },
		Project: func(id string) (host.ProjectTerminalProject, bool) {
			p, ok := r.hostProject(id)
			return host.ProjectTerminalProject{ID: id, On: p.On, Cwd: p.Cwd}, ok
		},
		SavedName: func(address, label string) string {
			if saved := r.settings.TerminalNames[address]; saved.Label == label && saved.Name != "" {
				return saved.Name
			}
			return label
		},
		LoginArgv: func(on string) []string {
			if on != "" {
				return []string{"sh", "-lc", `exec "${SHELL:-/bin/sh}" -l`}
			}
			if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
				return []string{shell}
			}
			return []string{"/bin/sh"}
		},
	})
}

func (p *projectTerminalRows) List() []host.ProjectTerminalRow {
	rows := make([]host.ProjectTerminalRow, 0, len(p.pending))
	for address, row := range p.pending {
		if !p.closing[address] {
			rows = append(rows, row)
		}
	}
	return rows
}

func (p *projectTerminalRows) ByAddress(address string) (host.ProjectTerminalRow, bool) {
	row, ok := p.pending[address]
	return row, ok && !p.closing[address]
}

func (p *projectTerminalRows) Add(row host.ProjectTerminalRow) {
	if _, ok := p.runtime.state.Terminals[row.Address]; ok {
		return
	}
	p.pending[row.Address] = row
	p.runtime.Terminals.ApplySnapshot(p.terminalState())
}

func (p *projectTerminalRows) Rename(address, name string) {
	label := ""
	if row, ok := p.pending[address]; ok {
		label = row.Name
		if previous := p.runtime.settings.TerminalNames[address]; previous.Name == label {
			label = previous.Label
		}
		row.Name = name
		p.pending[address] = row
	} else if term, ok := p.runtime.state.Terminals[address]; ok {
		label = strings.TrimSpace(term.Labels["jijm.terminal.name"])
		if label == "" {
			label = address
		}
	}
	names := p.runtime.settings.TerminalNames
	if names == nil {
		names = make(map[string]terminalName)
		p.runtime.settings.TerminalNames = names
	}
	names[address] = terminalName{Label: label, Name: name}
	if err := saveTerminalNames(names); err != nil {
		p.runtime.notice("保存终端名称失败："+err.Error(), true)
	}
}

func (p *projectTerminalRows) Close(address string) bool {
	if p.closing[address] {
		return true
	}
	p.closing[address] = true
	r := p.runtime
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
		_, _ = r.client.Kill(ctx, address)
		cancel()
		for attempt := 0; attempt < 2; attempt++ {
			ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
			_, err := r.client.Rm(ctx, address)
			cancel()
			if err == nil {
				r.post(func() { p.Forget(address) })
				return
			}
			if attempt == 1 {
				r.post(func() { delete(p.closing, address) })
				r.notice("移除终端失败："+err.Error(), true)
				return
			}
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-r.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return true
}

func (p *projectTerminalRows) Forget(address string) {
	delete(p.pending, address)
	if _, exists := p.runtime.state.Terminals[address]; !exists {
		delete(p.closing, address)
	}
	p.runtime.Terminals.ApplySnapshot(p.terminalState())
}

func (p *projectTerminalRows) Terminal(address string) (hc.Terminal, bool) {
	term, ok := p.runtime.state.Terminals[address]
	if !ok || p.closing[address] {
		return hc.Terminal{}, false
	}
	if _, owned := p.runtime.hostProject(term.Labels["jijm.project"]); !owned {
		return hc.Terminal{}, false
	}
	return term, true
}

func (p *projectTerminalRows) Terminals() []hc.Terminal {
	terms := make([]hc.Terminal, 0, len(p.runtime.state.Terminals))
	for address := range p.runtime.state.Terminals {
		if term, ok := p.Terminal(address); ok {
			terms = append(terms, term)
		}
	}
	return terms
}

func (p *projectTerminalRows) installState() {
	for address := range p.pending {
		if _, ok := p.runtime.state.Terminals[address]; ok {
			delete(p.pending, address)
		}
	}
	for address := range p.closing {
		if _, ok := p.runtime.state.Terminals[address]; !ok {
			delete(p.closing, address)
		}
	}
	p.runtime.Terminals.ApplySnapshot(p.terminalState())
}

func (p *projectTerminalRows) terminalState() hc.State {
	state := p.runtime.state
	if len(p.pending) == 0 {
		return state
	}
	state.Terminals = maps.Clone(state.Terminals)
	if state.Terminals == nil {
		state.Terminals = make(map[string]hc.Terminal, len(p.pending))
	}
	for address, row := range p.pending {
		name := row.HCName
		state.Terminals[address] = hc.Terminal{
			Address: address, Name: &name, State: "live", Cwd: row.Cwd,
			Labels: map[string]string{"jijm.terminal": "1", "jijm.terminal.name": row.Name, "jijm.project": row.ProjectID},
		}
	}
	return state
}

func saveTerminalNames(names map[string]terminalName) error {
	path := core.SettingsPath()
	if path == "" {
		return nil
	}
	settings := make(map[string]json.RawMessage)
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if settings == nil {
		settings = make(map[string]json.RawMessage)
	}
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	settings["terminal_names"] = data
	return fsutil.WriteJSONAtomicWithOptions(path, settings, fsutil.AtomicWriteOptions{DirPerm: 0o700})
}
