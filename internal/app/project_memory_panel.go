package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	projectMemoryPanelTimeout = 3*projectMemoryTimeout + time.Second

	projectMemoryPanelMaxFileBytes = 64 * 1024

	projectMemoryMissingExit = 3
	projectMemoryDeniedExit  = 4
	projectMemoryNameExit    = 5
	projectMemoryFileExit    = 6
)

type projectMemoryTarget struct {
	key  string
	on   string
	path string
}

type projectMemoryEntry struct {
	name string
	size int64
}

type projectMemoryData struct {
	dir       string
	entries   []projectMemoryEntry
	empty     bool
	file      string
	text      string
	size      int64
	truncated bool
	err       string
}

type projectMemoryRequest struct {
	seq    int
	target projectMemoryTarget
	full   bool
	dir    string
	file   string
}

type projectMemoryPanelState struct {
	target   projectMemoryTarget
	loaded   bool
	loading  bool
	busy     bool
	pending  *projectMemoryRequest
	seq      int
	req      projectMemoryRequest
	data     projectMemoryData
	selected string

	showList bool

	rpc projectMemoryRPC
}

func (a *App) projectMemoryTarget() (projectMemoryTarget, bool) {
	p, ok := a.selectedProject()
	if !ok {
		return projectMemoryTarget{}, false
	}
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return projectMemoryTarget{}, false
	}
	return projectMemoryTarget{
		key:  "project:" + p.ID,
		on:   strings.TrimSpace(p.Machine),
		path: filepath.Clean(path),
	}, true
}

func projectMemoryHost(target projectMemoryTarget) string {
	if target.on == "" {
		return "local"
	}
	return target.on
}

func (a *App) projectMemoryClient() projectMemoryRPC {
	if a.projectMemory.rpc != nil {
		return a.projectMemory.rpc
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) syncProjectMemoryPanel() {
	a.ensureProjectMemoryLoaded()
}

func (a *App) ensureProjectMemoryLoaded() {
	if !a.git.open {
		return
	}
	target, ok := a.projectMemoryTarget()
	if !ok {
		a.resetProjectMemory()
		return
	}
	m := &a.projectMemory
	if m.target == target && (m.loaded || m.loading) {
		return
	}
	a.loadProjectMemory(target)
}

func (a *App) loadProjectMemory(target projectMemoryTarget) {
	m := &a.projectMemory
	if m.target != target {
		m.data = projectMemoryData{}
		m.selected = ""
		m.showList = false
	}
	m.target = target
	a.beginProjectMemoryRequest(projectMemoryRequest{target: target, full: true})
}

func (a *App) refreshProjectMemory() {
	target, ok := a.projectMemoryTarget()
	if !ok {
		a.resetProjectMemory()
		return
	}
	a.loadProjectMemory(target)
}

func (a *App) beginProjectMemoryRequest(req projectMemoryRequest) {
	m := &a.projectMemory
	m.seq++
	req.seq = m.seq
	m.req = req
	m.loading = true
	if m.busy {
		next := req
		m.pending = &next
		return
	}
	a.startProjectMemoryLoad()
}

func (a *App) startProjectMemoryLoad() {
	m := &a.projectMemory
	if !a.git.open || m.busy {
		return
	}
	req := m.req
	client := a.projectMemoryClient()
	if client == nil {
		m.pending = nil
		m.loading = false
		a.applyProjectMemoryFailure(req, "hc 未连接")
		return
	}
	m.busy = true
	m.pending = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), projectMemoryPanelTimeout)
		defer cancel()
		data := fetchProjectMemory(ctx, client, req)
		a.submit(func() {
			m.busy = false
			a.applyProjectMemoryResult(req.seq, data)
			if next := m.pending; next != nil {
				m.pending = nil
				m.req = *next
				a.startProjectMemoryLoad()
			}
		})
	}()
}

func (a *App) applyProjectMemoryFailure(req projectMemoryRequest, reason string) {
	m := &a.projectMemory
	if req.full {
		m.data = projectMemoryData{err: reason}
		m.loaded = true
		return
	}
	m.data.dir, m.data.file = req.dir, req.file
	m.data.text, m.data.size, m.data.truncated = "", 0, false
	m.data.err = reason
}

func (a *App) applyProjectMemoryResult(seq int, data projectMemoryData) {
	m := &a.projectMemory
	if seq != m.seq {
		return
	}
	m.loading = false
	if m.req.full {
		m.data = data
		m.loaded = true
		switch {
		case data.err != "":
		case data.empty || len(data.entries) == 0:
			m.data.empty = true
			m.selected = ""
			m.showList = true
		default:
			m.selected = data.file
			m.showList = false
		}
		return
	}

	m.data.dir = m.req.dir
	m.data.file = data.file
	m.data.text = data.text
	m.data.size = data.size
	m.data.truncated = data.truncated
	m.data.err = data.err
	m.loaded = true
}

func (a *App) resetProjectMemory() {
	m := &a.projectMemory
	if m.target.key == "" && !m.loading && !m.busy {
		return
	}
	seq, rpc := m.seq, m.rpc
	*m = projectMemoryPanelState{seq: seq, rpc: rpc}
}

func (a *App) openProjectMemoryFile(name string) {
	m := &a.projectMemory
	if !validProjectMemoryFileName(name) {
		m.data.err = "文件名无效：" + name
		return
	}
	if m.data.dir == "" {
		return
	}
	if m.selected == name && m.data.file == name && m.data.err == "" {
		m.showList = false
		return
	}
	m.selected = name
	m.showList = false
	m.data.file = name
	m.data.text = ""
	m.data.size = 0
	m.data.truncated = false
	m.data.err = ""
	a.beginProjectMemoryRequest(projectMemoryRequest{
		target: m.target,
		dir:    m.data.dir,
		file:   name,
	})
}

func (a *App) retryProjectMemory() {
	m := &a.projectMemory
	if m.data.dir != "" && m.data.file != "" {
		a.openProjectMemoryFile(m.data.file)
		return
	}
	a.refreshProjectMemory()
}

func validProjectMemoryFileName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00\n\r\t")
}

func parseProjectMemoryEntries(stdout string) []projectMemoryEntry {
	seen := make(map[string]bool)
	entries := make([]projectMemoryEntry, 0, 8)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		name, rawSize, ok := strings.Cut(line, "\t")
		if !ok || !validProjectMemoryFileName(name) || seen[name] {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(rawSize), 10, 64)
		if err != nil || size < 0 {
			continue
		}
		seen[name] = true
		entries = append(entries, projectMemoryEntry{name: name, size: size})
	}
	sort.Slice(entries, func(i, j int) bool {
		iIndex := entries[i].name == "MEMORY.md"
		jIndex := entries[j].name == "MEMORY.md"
		if iIndex != jIndex {
			return iIndex
		}
		return entries[i].name < entries[j].name
	})
	return entries
}

func projectMemoryDefaultFile(entries []projectMemoryEntry) string {
	for _, entry := range entries {
		if entry.name == "MEMORY.md" {
			return entry.name
		}
	}
	if len(entries) > 0 {
		return entries[0].name
	}
	return ""
}

func parseProjectMemoryDocument(stdout string) (int64, string) {
	header, rest, ok := strings.Cut(stdout, "\n")
	if !ok || !strings.HasPrefix(header, "JIJM_SIZE=") {
		return int64(len(stdout)), stdout
	}
	size, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(header, "JIJM_SIZE=")), 10, 64)
	if err != nil || size < 0 {
		return int64(len(rest)), rest
	}
	return size, rest
}

func projectMemoryTruncationTip() string {
	return fmt.Sprintf("只读预览：超过 %d KiB", projectMemoryPanelMaxFileBytes/1024)
}

type projectMemoryCard struct {
	title string
	body  string
}

func projectMemoryCards(text string) ([]projectMemoryCard, bool) {
	var cards []projectMemoryCard
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "- [") {
			return nil, false
		}
		close := strings.Index(line, "](")
		if close < 0 {
			return nil, false
		}
		title := line[3:close]
		rest := line[close:]
		end := strings.Index(rest, ")")
		if end < 0 {
			return nil, false
		}
		after := strings.TrimSpace(rest[end+1:])
		body := ""
		if after != "" {
			if !strings.HasPrefix(after, "—") && !strings.HasPrefix(after, "-") {
				return nil, false
			}
			body = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(after, "—"), "-"))
		}
		cards = append(cards, projectMemoryCard{title: title, body: body})
	}
	return cards, len(cards) > 0
}
