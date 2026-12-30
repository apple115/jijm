package wslbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"jijm/internal/model"
)

// Manager lazily opens and caches one multiplexed Client per WSL distro,
// exposes host environments (WSL distros + native Windows), and routes
// environment-aware directory listing and blob staging.
type Manager struct {
	mu           sync.Mutex
	clients      map[string]*Client
	probes       map[string]ProbeResult
	defaultEnv   string
	listDistros  func(context.Context) []DistroInfo
	dial         func(context.Context, string) (*Client, error)
	mcpHandler   func(ctx context.Context, meta MCPOpenMeta, rw io.ReadWriteCloser)
	closed       bool
}

type ManagerConfig struct {
	DefaultEnv  string
	ListDistros func(context.Context) []DistroInfo
	Dial        func(context.Context, string) (*Client, error)
	MCPHandler  func(ctx context.Context, meta MCPOpenMeta, rw io.ReadWriteCloser)
}

func NewManager(cfg ManagerConfig) *Manager {
	if cfg.ListDistros == nil {
		cfg.ListDistros = ListDistros
	}
	if cfg.Dial == nil {
		cfg.Dial = DialDistro
	}
	return &Manager{
		clients:     make(map[string]*Client),
		probes:      make(map[string]ProbeResult),
		defaultEnv:  strings.TrimSpace(cfg.DefaultEnv),
		listDistros: cfg.ListDistros,
		dial:        cfg.Dial,
		mcpHandler:  cfg.MCPHandler,
	}
}

func (m *Manager) DefaultEnv(ctx context.Context) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	configured := m.defaultEnv
	m.mu.Unlock()
	return ResolveDefaultEnv(configured, m.listDistros(ctx))
}

func (m *Manager) SetDefaultEnv(env string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.defaultEnv = strings.TrimSpace(env)
	m.mu.Unlock()
}

// EffectiveEnv resolves projectEnv against the host's default environment.
func (m *Manager) EffectiveEnv(ctx context.Context, projectEnv string) string {
	if env := strings.TrimSpace(projectEnv); env != "" {
		return env
	}
	return m.DefaultEnv(ctx)
}

// ClientFor returns a live multiplexed Client for distro, lazily dialing or
// reconnecting if the previous pipe closed.
func (m *Manager) ClientFor(ctx context.Context, distro string) (*Client, error) {
	if m == nil {
		return nil, errors.New("wslbridge: nil manager")
	}
	distro = strings.TrimSpace(distro)
	if distro == "" {
		return nil, errors.New("wslbridge: empty WSL distro")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrMuxClosed
	}
	if existing := m.clients[distro]; existing != nil {
		select {
		case <-existing.Done():
			delete(m.clients, distro)
		default:
			m.mu.Unlock()
			return existing, nil
		}
	}
	dial := m.dial
	mcpHandler := m.mcpHandler
	m.mu.Unlock()

	cli, err := dial(ctx, distro)
	if err != nil {
		return nil, err
	}
	if mcpHandler != nil {
		cli.SetMCPHandler(mcpHandler)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = cli.Close()
		return nil, ErrMuxClosed
	}
	if raced := m.clients[distro]; raced != nil {
		select {
		case <-raced.Done():
			m.clients[distro] = cli
		default:
			m.mu.Unlock()
			_ = cli.Close()
			return raced, nil
		}
	} else {
		m.clients[distro] = cli
	}
	m.mu.Unlock()
	return cli, nil
}

// Environments returns all available execution environments on this Windows
// host (installed WSL distros + native Windows) with the default marked.
func (m *Manager) Environments(ctx context.Context) ([]model.HostEnvironment, error) {
	distros := m.listDistros(ctx)
	def := m.DefaultEnv(ctx)
	envs := make([]model.HostEnvironment, 0, len(distros)+1)
	for _, d := range distros {
		id := "wsl:" + d.Name
		env := model.HostEnvironment{
			ID:      id,
			Label:   "WSL · " + d.Name,
			Kind:    "wsl",
			Default: id == def,
		}
		m.mu.Lock()
		probe, hasProbe := m.probes[d.Name]
		m.mu.Unlock()
		if hasProbe {
			env.Home = probe.Home
			env.HCReady = probe.HCPath != ""
		}
		envs = append(envs, env)
	}
	home, _ := os.UserHomeDir()
	envs = append(envs, model.HostEnvironment{
		ID:      "windows",
		Label:   "Windows",
		Kind:    "windows",
		Default: def == "windows",
		Home:    home,
	})
	return envs, nil
}

// ProbeDistro probes distro via the embedded executor and caches the result.
func (m *Manager) ProbeDistro(ctx context.Context, distro string) (ProbeResult, error) {
	cli, err := m.ClientFor(ctx, distro)
	if err != nil {
		return ProbeResult{}, err
	}
	res, err := cli.Probe(ctx)
	if err != nil {
		return ProbeResult{}, err
	}
	m.mu.Lock()
	m.probes[distro] = res
	m.mu.Unlock()
	return res, nil
}

// DirListEnv lists a directory in the requested environment (or default env
// when env == "").
func (m *Manager) DirListEnv(ctx context.Context, env, dir string) (model.DirListResult, error) {
	effective := m.EffectiveEnv(ctx, env)
	if kind, distro := model.ParseEnvID(effective); kind == "wsl" && distro != "" {
		cli, err := m.ClientFor(ctx, distro)
		if err != nil {
			return model.DirListResult{}, err
		}
		return cli.DirList(ctx, dir)
	}
	return listNativeWindowsDir(dir)
}

func listNativeWindowsDir(dir string) (model.DirListResult, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			drives := listWindowsDrives()
			entries := make([]model.DirEntry, 0, len(drives))
			for _, d := range drives {
				entries = append(entries, model.DirEntry{Name: d, Dir: true})
			}
			return model.DirListResult{Path: "", Entries: entries}, nil
		}
		dir = home
	}
	if dir == `\` || dir == "/" {
		drives := listWindowsDrives()
		entries := make([]model.DirEntry, 0, len(drives))
		for _, d := range drives {
			entries = append(entries, model.DirEntry{Name: d, Dir: true})
		}
		return model.DirListResult{Path: `\`, Entries: entries}, nil
	}
	raw, err := os.ReadDir(dir)
	if err != nil {
		return model.DirListResult{}, err
	}
	entries := make([]model.DirEntry, 0, len(raw))
	for _, entry := range raw {
		item := model.DirEntry{Name: entry.Name(), Dir: entry.IsDir()}
		if !item.Dir {
			if info, serr := entry.Info(); serr == nil {
				item.Size = info.Size()
			}
		}
		entries = append(entries, item)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	if len(entries) > model.MaxFilesListEntries {
		entries = entries[:model.MaxFilesListEntries]
	}
	return model.DirListResult{Path: dir, Entries: entries}, nil
}

// StageHostFile copies a Windows-side blob/attachment file over the multiplexed
// channel into WSL ~/.cache/jijm/blobs/<sha256><ext> (avoiding slow /mnt/c).
func (m *Manager) StageHostFile(ctx context.Context, distro, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("wslbridge: read host file: %w", err)
	}
	sum := sha256.Sum256(data)
	cli, err := m.ClientFor(ctx, distro)
	if err != nil {
		return "", err
	}
	return cli.StageBlob(ctx, hex.EncodeToString(sum[:]), filepath.Ext(localPath), data)
}

func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	m.closed = true
	clients := make([]*Client, 0, len(m.clients))
	for k, c := range m.clients {
		clients = append(clients, c)
		delete(m.clients, k)
	}
	m.mu.Unlock()
	for _, c := range clients {
		_ = c.Close()
	}
	return nil
}
