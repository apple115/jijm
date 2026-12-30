package main

import (
	"context"
	"io"
	"runtime"
	"strings"
	"sync"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/hc"
	"jijm/internal/hostcore"
	"jijm/internal/model"
	"jijm/internal/sshlogs"
	"jijm/internal/wslbridge"
)

type wslRuntimeState struct {
	mgr         *wslbridge.Manager
	hcMu        sync.Mutex
	distroHCs   map[string]*hc.Client
}

func (r *hostRuntime) initWindowsWSL() {
	if runtime.GOOS != "windows" {
		return
	}
	mgr := wslbridge.NewManager(wslbridge.ManagerConfig{
		DefaultEnv: r.settings.DefaultEnv,
		MCPHandler: r.handleReverseMCP,
	})
	r.wsl = &wslRuntimeState{
		mgr:       mgr,
		distroHCs: make(map[string]*hc.Client),
	}

	claude.SetExternalLauncher(r.launchClaudeExternal, wslbridge.ConfigureNativeCommand)
	chatengine.SetExternalLauncher(r.launchChatEngineExternal, wslbridge.ConfigureNativeCommand)
}

func (r *hostRuntime) stopWindowsWSL() {
	if r.wsl == nil {
		return
	}
	claude.SetExternalLauncher(nil, nil)
	chatengine.SetExternalLauncher(nil, nil)

	r.wsl.hcMu.Lock()
	hcs := make([]*hc.Client, 0, len(r.wsl.distroHCs))
	for k, c := range r.wsl.distroHCs {
		hcs = append(hcs, c)
		delete(r.wsl.distroHCs, k)
	}
	r.wsl.hcMu.Unlock()
	for _, c := range hcs {
		c.Close()
	}
	_ = r.wsl.mgr.Close()
}

func (r *hostRuntime) handleReverseMCP(ctx context.Context, meta wslbridge.MCPOpenMeta, rw io.ReadWriteCloser) {
	switch meta.MCPKind {
	case "ssh-logs":
		_ = sshlogs.RunCommand(ctx, meta.Args, rw, rw)
	default:
		_ = boardMCPCommand(ctx, meta.Args, rw, rw, io.Discard)
	}
}

// resolveEffectiveEnv resolves a project's env (or empty for host-global calls
// like SuggestChatTitle, schedule.parse, and global BotHome) against the
// host's configured/auto-detected default environment.
func (r *hostRuntime) resolveEffectiveEnv(ctx context.Context, projectEnv, cwd string) string {
	if env := strings.TrimSpace(projectEnv); env != "" {
		return env
	}
	if model.IsWindowsAbs(cwd) {
		return "windows"
	}
	if r.wsl != nil && r.wsl.mgr != nil {
		return r.wsl.mgr.DefaultEnv(ctx)
	}
	return ""
}

func (r *hostRuntime) primaryHCTransport() hc.Transport {
	if r.wsl == nil || r.wsl.mgr == nil {
		return nil
	}
	def := r.wsl.mgr.DefaultEnv(r.ctx)
	kind, distro := model.ParseEnvID(def)
	if kind != "wsl" || distro == "" {
		return nil
	}
	return wslbridge.HCTransport{
		Client: func(ctx context.Context) (*wslbridge.Client, error) {
			return r.wsl.mgr.ClientFor(ctx, distro)
		},
		HCPath: strings.TrimSpace(r.settings.WSLHcPath),
	}
}

func (r *hostRuntime) wslHCClient(distro string) *hc.Client {
	if r.wsl == nil || r.wsl.mgr == nil {
		return r.client
	}
	distro = strings.TrimSpace(distro)
	if distro == "" {
		return r.client
	}
	if kind, defDistro := model.ParseEnvID(r.wsl.mgr.DefaultEnv(r.ctx)); kind == "wsl" && defDistro == distro {
		return r.client
	}
	r.wsl.hcMu.Lock()
	defer r.wsl.hcMu.Unlock()
	if existing := r.wsl.distroHCs[distro]; existing != nil {
		return existing
	}
	cli := hc.New(hc.Options{
		Transport: wslbridge.HCTransport{
			Client: func(ctx context.Context) (*wslbridge.Client, error) {
				return r.wsl.mgr.ClientFor(ctx, distro)
			},
			HCPath: strings.TrimSpace(r.settings.WSLHcPath),
		},
	})
	cli.Start(r.ctx)
	r.wsl.distroHCs[distro] = cli
	return cli
}

func (r *hostRuntime) listHostEnvironments(ctx context.Context) ([]model.HostEnvironment, error) {
	if r.wsl != nil && r.wsl.mgr != nil {
		return r.wsl.mgr.Environments(ctx)
	}
	return nil, nil
}

func (r *hostRuntime) dirListEnv(ctx context.Context, env, path string) (model.DirListResult, error) {
	if r.wsl != nil && r.wsl.mgr != nil {
		return r.wsl.mgr.DirListEnv(ctx, env, path)
	}
	return r.localHost.Files().DirList(ctx, path)
}

func (r *hostRuntime) resolveEnvForCwd(ctx context.Context, cwd string) string {
	if r.docs != nil && strings.TrimSpace(cwd) != "" {
		for _, p := range r.docs.ProjectList() {
			if p.HostID != "" && p.HostID != r.docs.DeviceID() {
				continue
			}
			if p.Env != "" && p.Path != "" && model.EnvPathWithin(p.Env, p.Path, cwd) {
				return p.Env
			}
		}
	}
	return r.resolveEffectiveEnv(ctx, "", cwd)
}

type remoteWriteCloser struct {
	proc *wslbridge.RemoteProcess
}

func (w remoteWriteCloser) Write(p []byte) (int, error) { return w.proc.Stdin().Write(p) }
func (w remoteWriteCloser) Close() error                { return w.proc.Close() }

func (r *hostRuntime) launchClaudeExternal(ctx context.Context, opts claude.Options, args []string, _ []string) (*claude.ExternalProcess, bool, error) {
	if r.wsl == nil || r.wsl.mgr == nil {
		return nil, false, nil
	}
	envID := r.resolveEnvForCwd(ctx, opts.Cwd)
	kind, distro := model.ParseEnvID(envID)
	if kind != "wsl" || distro == "" {
		return nil, false, nil
	}
	cli, err := r.wsl.mgr.ClientFor(ctx, distro)
	if err != nil {
		return nil, true, err
	}
	bin := strings.TrimSpace(opts.ClaudePath)
	if bin == "" {
		bin = "claude"
	}
	proc, err := cli.SpawnEngine(wslbridge.EngineOpenMeta{
		Bin:            bin,
		Args:           args,
		Cwd:            opts.Cwd,
		Env:            hostcore.EngineEnvForEngine("claude"),
		ChatID:         opts.ChatID,
		EnableBoardMCP: opts.BoardSocketPath != "",
	})
	if err != nil {
		return nil, true, err
	}
	if opts.Stderr != nil {
		go func() { _, _ = io.Copy(opts.Stderr, proc.Stderr()) }()
	}
	return &claude.ExternalProcess{
		Bin:    bin,
		PID:    0,
		Stdin:  remoteWriteCloser{proc: proc},
		Stdout: io.NopCloser(proc.Stdout()),
		Wait:   func() error { return proc.Wait(ctx) },
		Kill:   func() error { return proc.Signal("KILL") },
	}, true, nil
}

func (r *hostRuntime) launchChatEngineExternal(ctx context.Context, id chatengine.ID, path string, args []string, opts chatengine.OpenOptions) (*chatengine.ExternalProcess, bool, error) {
	if r.wsl == nil || r.wsl.mgr == nil {
		return nil, false, nil
	}
	envID := r.resolveEnvForCwd(ctx, opts.Cwd)
	kind, distro := model.ParseEnvID(envID)
	if kind != "wsl" || distro == "" {
		return nil, false, nil
	}
	cli, err := r.wsl.mgr.ClientFor(ctx, distro)
	if err != nil {
		return nil, true, err
	}
	bin := strings.TrimSpace(path)
	if bin == "" {
		bin = string(id)
	}
	proc, err := cli.SpawnEngine(wslbridge.EngineOpenMeta{
		Bin:            bin,
		Args:           args,
		Cwd:            opts.Cwd,
		Env:            hostcore.EngineEnvForEngine(string(id)),
		ChatID:         opts.ChatID,
		EnableBoardMCP: opts.BoardSocketPath != "",
	})
	if err != nil {
		return nil, true, err
	}
	if opts.Stderr != nil {
		go func() { _, _ = io.Copy(opts.Stderr, proc.Stderr()) }()
	}
	return &chatengine.ExternalProcess{
		Stdin:  remoteWriteCloser{proc: proc},
		Stdout: io.NopCloser(proc.Stdout()),
		Wait:   func() error { return proc.Wait(ctx) },
		Close:  proc.Close,
	}, true, nil
}
