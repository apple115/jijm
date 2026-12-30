package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/gitwatch"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/hostcore"
	"jijm/internal/model"
	"jijm/internal/sshlogs"
	"jijm/internal/wslbridge"
)

type wslRuntimeState struct {
	mgr       *wslbridge.Manager
	hcMu      sync.Mutex
	distroHCs map[string]*hc.Client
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
	claude.SetLocalModelsProvider(r.wslClaudeLocalModels)
	chatengine.SetExternalLauncher(r.launchChatEngineExternal, wslbridge.ConfigureNativeCommand)
	hostcore.SetEngineApplicableHook(func(engines []string) bool {
		if r.wsl == nil || r.wsl.mgr == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return len(wslbridge.ListDistros(ctx)) > 0 && len(engines) > 0
	})
}

func (r *hostRuntime) stopWindowsWSL() {
	if r.wsl == nil {
		return
	}
	claude.SetExternalLauncher(nil, nil)
	claude.SetLocalModelsProvider(nil)
	chatengine.SetExternalLauncher(nil, nil)
	hostcore.SetEngineApplicableHook(nil)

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

func (r *hostRuntime) wslClientForEnv(ctx context.Context, env, cwd string) (*wslbridge.Client, string, bool, error) {
	if r.wsl == nil || r.wsl.mgr == nil {
		return nil, "", false, nil
	}
	eff := r.resolveEffectiveEnv(ctx, env, cwd)
	kind, distro := model.ParseEnvID(eff)
	if kind != "wsl" || distro == "" {
		return nil, "", false, nil
	}
	cli, err := r.wsl.mgr.ClientFor(ctx, distro)
	return cli, distro, true, err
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

// execForEnv selects the command runner for a project's environment:
//   - "wsl:<distro>" -> that distro's multiplexed hc client (running natively inside WSL)
//   - "windows"      -> native de-elevated Windows process executor (no WSL hc)
func (r *hostRuntime) execForEnv(env string) host.ExecCaller {
	if r.wsl == nil || r.wsl.mgr == nil {
		return r.client
	}
	eff := r.resolveEffectiveEnv(r.ctx, env, "")
	kind, distro := model.ParseEnvID(eff)
	if kind == "wsl" && distro != "" {
		return r.wslHCClient(distro)
	}
	if kind == "windows" {
		return windowsNativeExecCaller{}
	}
	return r.client
}

// windowsNativeExecCaller implements host.ExecCaller directly on native Windows
// using CreateProcessWithTokenW de-elevation so native Windows projects run git
// and tools without depending on WSL hc.
type windowsNativeExecCaller struct{}

func (windowsNativeExecCaller) Exec(ctx context.Context, spec model.ExecSpec) (model.ExecResult, error) {
	argv := spec.Argv
	if len(argv) == 0 {
		if strings.TrimSpace(spec.Line) == "" {
			return model.ExecResult{}, errors.New("empty command")
		}
		argv = []string{"cmd.exe", "/c", spec.Line}
	}
	if spec.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}
	var envSlice []string
	if len(spec.Env) > 0 {
		for k, v := range spec.Env {
			envSlice = append(envSlice, k+"="+v)
		}
	}
	stdout, stderr, code, err := wslbridge.RunDeelevatedOutput(ctx, argv[0], argv[1:], spec.Cwd, envSlice, spec.Input)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return model.ExecResult{Stdout: stdout, Stderr: stderr, TimedOut: true}, nil
		}
		return model.ExecResult{Stdout: stdout, Stderr: stderr}, err
	}
	c32 := int32(code)
	return model.ExecResult{Stdout: stdout, Stderr: stderr, Code: &c32}, nil
}

// envFilesHooks routes LocalHost Files.List/Read/Save/Search through the
// embedded Linux WSL executor for WSL projects while letting native Windows
// projects use native OS file APIs.
func (r *hostRuntime) envFilesHooks() host.EnvFilesHooks {
	return host.EnvFilesHooks{
		List: func(ctx context.Context, env, root, dir string) (host.FilesListResult, bool, error) {
			cli, _, ok, err := r.wslClientForEnv(ctx, env, root)
			if !ok {
				return host.FilesListResult{}, false, nil
			}
			if err != nil {
				return host.FilesListResult{}, true, err
			}
			res, err := cli.FilesList(ctx, root, dir)
			return res, true, err
		},
		Read: func(ctx context.Context, env, root, p string) (host.FilesReadResult, bool, error) {
			cli, _, ok, err := r.wslClientForEnv(ctx, env, root)
			if !ok {
				return host.FilesReadResult{}, false, nil
			}
			if err != nil {
				return host.FilesReadResult{}, true, err
			}
			res, err := cli.FilesRead(ctx, root, p)
			return res, true, err
		},
		Save: func(ctx context.Context, env, root, p, text, rev string) (host.FilesSaveResult, bool, error) {
			cli, _, ok, err := r.wslClientForEnv(ctx, env, root)
			if !ok {
				return host.FilesSaveResult{}, false, nil
			}
			if err != nil {
				return host.FilesSaveResult{}, true, err
			}
			res, err := cli.FilesSave(ctx, root, p, text, rev)
			return res, true, err
		},
		Search: func(ctx context.Context, env, root, query string, limit int) (host.FilesSearchResult, bool, error) {
			cli, _, ok, err := r.wslClientForEnv(ctx, env, root)
			if !ok {
				return host.FilesSearchResult{}, false, nil
			}
			if err != nil {
				return host.FilesSearchResult{}, true, err
			}
			res, err := cli.FilesSearch(ctx, root, query, limit)
			return res, true, err
		},
	}
}

// resolveGitRootsForEnv resolves git repository roots inside WSL (via distro hc)
// or natively on Windows (via gitwatch.Resolve).
func (r *hostRuntime) resolveGitRootsForEnv(ctx context.Context, env, cwd string) (model.GitRoots, error) {
	_, distro, isWSL, _ := r.wslClientForEnv(ctx, env, cwd)
	if !isWSL {
		return gitwatch.Resolve(ctx, cwd)
	}
	caller := r.wslHCClient(distro)
	res, err := caller.Exec(ctx, hc.ExecSpec{
		Cwd:     cwd,
		Argv:    []string{"git", "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir"},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		return model.GitRoots{}, err
	}
	if res.Code == nil || *res.Code != 0 {
		return model.GitRoots{}, errors.New(strings.TrimSpace(res.Stderr))
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) < 3 {
		return model.GitRoots{}, errors.New("unexpected git rev-parse output")
	}
	top := strings.TrimSpace(lines[0])
	gitDir := strings.TrimSpace(lines[1])
	commonDir := strings.TrimSpace(lines[2])
	if !strings.HasPrefix(commonDir, "/") {
		commonDir = path.Clean(path.Join(top, commonDir))
	}
	return model.GitRoots{Tree: top, Dir: gitDir, Common: commonDir}, nil
}

// watchGitManyForEnv subscribes to native Linux inotify inside WSL for WSL
// projects, and uses Windows gitwatch for native Windows projects.
func (r *hostRuntime) watchGitManyForEnv(ctx context.Context, env string, rootsList []model.GitRoots, publish func(model.GitChange)) (func(), error) {
	if len(rootsList) == 0 {
		return func() {}, nil
	}
	cli, _, isWSL, err := r.wslClientForEnv(ctx, env, rootsList[0].Tree)
	if !isWSL {
		return gitwatch.WatchMany(ctx, rootsList, publish)
	}
	if err != nil {
		return nil, err
	}
	watchRoots := make([]string, 0, len(rootsList)*2)
	seen := make(map[string]bool)
	addRoot := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			watchRoots = append(watchRoots, p)
		}
	}
	for _, rt := range rootsList {
		addRoot(rt.Tree)
		addRoot(rt.Dir)
		addRoot(rt.Common)
	}
	primaryTree := rootsList[0].Tree
	return cli.WatchPaths(watchRoots, func(paths []string, overflow bool, werr error) {
		if publish == nil {
			return
		}
		change := model.GitChange{Tree: primaryTree, Rescan: overflow, Err: werr, At: time.Now()}
		for _, p := range paths {
			if strings.Contains(p, "/.git/") || strings.HasSuffix(p, "/.git") {
				change.Refs = true
			}
			if change.Path == "" {
				change.Path = p
			}
			for _, rt := range rootsList {
				if strings.HasPrefix(p, rt.Tree+"/") || p == rt.Tree {
					change.Tree = rt.Tree
					break
				}
			}
		}
		publish(change)
	})
}

// watchPathsForEnv routes workspace file watching to WSL inotify for POSIX
// paths and native gitwatch for Windows paths.
func (r *hostRuntime) watchPathsForEnv(roots []string, send func([]string, bool, error)) (func(), error) {
	if r.wsl == nil || r.wsl.mgr == nil || len(roots) == 0 {
		return gitwatch.WatchPaths(roots, send)
	}
	envID := r.resolveEnvForCwd(r.ctx, roots[0])
	cli, _, isWSL, err := r.wslClientForEnv(r.ctx, envID, roots[0])
	if !isWSL {
		return gitwatch.WatchPaths(roots, send)
	}
	if err != nil {
		return nil, err
	}
	return cli.WatchPaths(roots, send)
}

func (r *hostRuntime) loadChatFileForEnv(origin core.ChatFileOrigin, refPath string) (model.ChatFileResult, bool, error) {
	if r.wsl == nil || r.wsl.mgr == nil || strings.TrimSpace(origin.Target.On) != "" {
		return model.ChatFileResult{}, false, nil
	}
	root := origin.Target.Root
	envID := r.resolveEnvForCwd(r.ctx, root)
	cli, _, isWSL, err := r.wslClientForEnv(r.ctx, envID, root)
	if !isWSL {
		return model.ChatFileResult{}, false, nil
	}
	if err != nil {
		return model.ChatFileResult{}, true, err
	}
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	res, err := cli.LoadChatFile(ctx, root, refPath)
	return res, true, err
}

func (r *hostRuntime) stageAttachmentForEnv(ctx context.Context, cwd, blobID, name string, data []byte) (string, bool, error) {
	if r.wsl == nil || r.wsl.mgr == nil {
		return "", false, nil
	}
	envID := r.resolveEnvForCwd(ctx, cwd)
	cli, _, isWSL, err := r.wslClientForEnv(ctx, envID, cwd)
	if !isWSL {
		return "", false, nil
	}
	if err != nil {
		return "", true, err
	}
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	if len(blobID) == 64 {
		hashHex = blobID
	}
	ext := filepath.Ext(name)
	staged, err := cli.StageBlob(ctx, hashHex, ext, data)
	return staged, true, err
}

func (r *hostRuntime) wslClaudeLocalModels() ([]claude.ModelInfo, bool) {
	if r.wsl == nil || r.wsl.mgr == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, _, isWSL, err := r.wslClientForEnv(ctx, "", "")
	if !isWSL || err != nil {
		return nil, false
	}
	res, err := cli.ClaudeLocalModels(ctx)
	if err != nil || len(res.Raw) == 0 {
		return nil, false
	}
	var out []claude.ModelInfo
	if err := json.Unmarshal(res.Raw, &out); err != nil || len(out) == 0 {
		return nil, false
	}
	return out, true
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
func (w remoteWriteCloser) Close() error                { return w.proc.CloseWrite() }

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
	stderrDst := opts.Stderr
	if stderrDst == nil {
		stderrDst = io.Discard
	}
	go func() { _, _ = io.Copy(stderrDst, proc.Stderr()) }()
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
	stderrDst := opts.Stderr
	if stderrDst == nil {
		stderrDst = io.Discard
	}
	go func() { _, _ = io.Copy(stderrDst, proc.Stderr()) }()
	return &chatengine.ExternalProcess{
		Stdin:  remoteWriteCloser{proc: proc},
		Stdout: io.NopCloser(proc.Stdout()),
		Wait:   func() error { return proc.Wait(ctx) },
		Close:  proc.Close,
	}, true, nil
}
