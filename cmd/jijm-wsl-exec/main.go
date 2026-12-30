package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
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
	"jijm/internal/wslbridge"
)

type stdioRWC struct {
	r io.ReadCloser
	w io.WriteCloser
}

func (s stdioRWC) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s stdioRWC) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s stdioRWC) Close() error {
	return errors.Join(s.w.Close(), s.r.Close())
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp-proxy" {
		os.Exit(runMCPProxy(os.Args[2:]))
	}

	mcpSockPath, mcpLn, err := startLocalMCPBridgeSocket()
	if err != nil {
		fmt.Fprintf(os.Stderr, "jijm-wsl-exec: mcp socket: %v\n", err)
	}
	if mcpLn != nil {
		defer func() {
			_ = mcpLn.Close()
			_ = os.Remove(mcpSockPath)
		}()
	}

	var srv *wslbridge.Server
	srv = wslbridge.NewServer(stdioRWC{r: os.Stdin, w: os.Stdout}, wslbridge.ServerHandlers{
		Probe: func(_ context.Context) (wslbridge.ProbeResult, error) {
			return runProbe(), nil
		},
		DirList: func(ctx context.Context, dir string) (model.DirListResult, error) {
			h := host.NewLocalHost("wsl", nil, nil, host.Caps{})
			return h.Files().DirList(ctx, dir)
		},
		FilesList: func(ctx context.Context, root, dir string) (model.FilesListResult, error) {
			h := localRootHost(root)
			return h.Files().List(ctx, model.ProjectRef{Cwd: root}, dir)
		},
		FilesRead: func(ctx context.Context, root, rel string) (model.FilesReadResult, error) {
			h := localRootHost(root)
			return h.Files().Read(ctx, model.ProjectRef{Cwd: root}, rel)
		},
		FilesSave: func(ctx context.Context, root, rel, text, rev string) (model.FilesSaveResult, error) {
			h := localRootHost(root)
			return h.Files().Save(ctx, model.ProjectRef{Cwd: root}, rel, text, rev)
		},
		FilesSearch: func(ctx context.Context, root, query string, limit int) (model.FilesSearchResult, error) {
			h := localRootHost(root)
			return h.SearchFiles(ctx, model.ProjectRef{Cwd: root}, query, limit)
		},
		LoadChatFile: func(_ context.Context, root, refPath string) (model.ChatFileResult, error) {
			return hostcore.LoadChatFile(core.ChatFileOrigin{
				Target: core.FilesTarget{Root: root},
			}, refPath)
		},
		ClaudeLocalModels: func(_ context.Context) (wslbridge.ClaudeModelsResult, error) {
			home, _ := os.UserHomeDir()
			if home == "" {
				return wslbridge.ClaudeModelsResult{}, nil
			}
			raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return wslbridge.ClaudeModelsResult{}, nil
				}
				return wslbridge.ClaudeModelsResult{}, err
			}
			return wslbridge.ClaudeModelsResult{Raw: raw}, nil
		},
		StageBlob: func(_ context.Context, req wslbridge.BlobStageReq) (wslbridge.BlobStageResult, error) {
			return stageBlob(req)
		},
		RunHC: func(ctx context.Context, st *wslbridge.Stream, meta wslbridge.HCOpenMeta) {
			runHCTunnel(ctx, st, meta)
		},
		RunEngine: func(ctx context.Context, st *wslbridge.Stream, meta wslbridge.EngineOpenMeta) {
			runEngineProcess(ctx, st, meta, mcpSockPath)
		},
		RunWatch: func(ctx context.Context, st *wslbridge.Stream, meta wslbridge.WatchOpenMeta) {
			runWatchStream(ctx, st, meta)
		},
	})

	if mcpLn != nil {
		go serveLocalMCPProxy(mcpLn, srv)
	}

	<-srv.Done()
}

func localRootHost(root string) *host.LocalHost {
	return host.NewLocalHost("wsl", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{})
}

func runProbe() wslbridge.ProbeResult {
	home, _ := os.UserHomeDir()
	res := wslbridge.ProbeResult{
		Home:      home,
		User:      os.Getenv("USER"),
		InotifyOK: runtime.GOOS == "linux",
	}
	if p, err := hc.Find(""); err == nil {
		res.HCPath = p
	}
	if p, err := claude.FindClaude(""); err == nil {
		res.ClaudePath = p
	}
	if p, err := chatengine.Find(chatengine.Codex); err == nil {
		res.CodexPath = p
	}
	if p, err := chatengine.Find(chatengine.Pi); err == nil {
		res.PiPath = p
	}
	if p, err := chatengine.Find(chatengine.Agy); err == nil {
		res.AgyPath = p
	}
	if p, err := exec.LookPath("git"); err == nil {
		res.GitPath = p
	}
	return res
}

func stageBlob(req wslbridge.BlobStageReq) (wslbridge.BlobStageResult, error) {
	hash := strings.TrimSpace(req.SHA256)
	if hash == "" || strings.ContainsAny(hash, `/\..`) {
		return wslbridge.BlobStageResult{}, errors.New("invalid blob sha256")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return wslbridge.BlobStageResult{}, errors.New("cannot resolve WSL home dir")
	}
	dir := filepath.Join(home, ".cache", "jijm", "blobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wslbridge.BlobStageResult{}, err
	}
	ext := strings.TrimSpace(req.Ext)
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	if strings.ContainsAny(ext, `/\`) {
		ext = ""
	}
	target := filepath.Join(dir, hash+ext)
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		return wslbridge.BlobStageResult{Path: target}, nil
	}
	tmp, err := os.CreateTemp(dir, ".blob-*")
	if err != nil {
		return wslbridge.BlobStageResult{}, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(req.Data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return wslbridge.BlobStageResult{}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return wslbridge.BlobStageResult{}, err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return wslbridge.BlobStageResult{}, err
	}
	return wslbridge.BlobStageResult{Path: target}, nil
}

func runHCTunnel(ctx context.Context, st *wslbridge.Stream, meta wslbridge.HCOpenMeta) {
	bin := strings.TrimSpace(meta.HCPath)
	if bin == "" {
		if found, err := hc.Find(""); err == nil {
			bin = found
		}
	}
	var cmd *exec.Cmd
	if bin != "" {
		cmd = exec.CommandContext(ctx, bin, "connect")
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-lc", "exec hc connect")
	}
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	if err := cmd.Start(); err != nil {
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	pipeProcess(ctx, cmd, stdin, stdout, stderr, st)
}

func runEngineProcess(ctx context.Context, st *wslbridge.Stream, meta wslbridge.EngineOpenMeta, mcpSockPath string) {
	bin := strings.TrimSpace(meta.Bin)
	if bin == "" {
		_ = st.CloseWithExit(1, "empty engine binary")
		return
	}
	args, cleanupMCP := rewriteWSLBoardMCPArgs(meta.Args, meta.EnableBoardMCP, mcpSockPath)
	if cleanupMCP != nil {
		defer cleanupMCP()
	}
	resolved, err := exec.LookPath(bin)
	var cmd *exec.Cmd
	if err == nil {
		cmd = exec.CommandContext(ctx, resolved, args...)
	} else {
		shArgs := append([]string{"-lc", `exec "$@"`, "_", bin}, args...)
		cmd = exec.CommandContext(ctx, "/bin/sh", shArgs...)
	}
	if meta.Cwd != "" {
		cmd.Dir = meta.Cwd
	}
	env := os.Environ()
	for k, v := range meta.Env {
		env = setEnvKV(env, k, v)
	}
	if meta.ChatID != "" {
		env = setEnvKV(env, "JIJM_CHAT_ID", meta.ChatID)
	}
	env = setEnvKV(env, "JIJM_CLIENT", "1")
	if meta.EnableBoardMCP && mcpSockPath != "" {
		env = setEnvKV(env, "JIJM_WSL_MCP_SOCKET", mcpSockPath)
	}
	cmd.Env = env
	setProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	if err := cmd.Start(); err != nil {
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	pipeProcess(ctx, cmd, stdin, stdout, stderr, st)
}

func rewriteWSLBoardMCPArgs(args []string, enableBoardMCP bool, mcpSockPath string) ([]string, func()) {
	if !enableBoardMCP || mcpSockPath == "" {
		return args, nil
	}
	selfExe, err := os.Executable()
	if err != nil || selfExe == "" {
		return args, nil
	}
	dir := os.TempDir()
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cacheDir := filepath.Join(home, ".cache", "jijm")
		if os.MkdirAll(cacheDir, 0o700) == nil {
			dir = cacheDir
		}
	}
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"jijm-board": map[string]any{
				"command": selfExe,
				"args":    []string{"mcp-proxy", "--kind", "board"},
				"env": map[string]string{
					"JIJM_WSL_MCP_SOCKET": mcpSockPath,
				},
			},
			"jijm-ssh-logs": map[string]any{
				"command": selfExe,
				"args":    []string{"mcp-proxy", "--kind", "ssh-logs"},
				"env": map[string]string{
					"JIJM_WSL_MCP_SOCKET": mcpSockPath,
				},
			},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return args, nil
	}
	f, err := os.CreateTemp(dir, "mcp-config-*.json")
	if err != nil {
		return args, nil
	}
	cfgPath := f.Name()
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(cfgPath)
		return args, nil
	}
	_ = f.Chmod(0o600)
	_ = f.Close()

	out := make([]string, 0, len(args)+2)
	replaced := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--mcp-config" && i+1 < len(args) {
			out = append(out, "--mcp-config", cfgPath)
			replaced = true
			i++
			continue
		}
		out = append(out, args[i])
	}
	if !replaced {
		out = append(out, "--mcp-config", cfgPath)
	}
	return out, func() { _ = os.Remove(cfgPath) }
}

func pipeProcess(ctx context.Context, cmd *exec.Cmd, stdin io.WriteCloser, stdout, stderr io.ReadCloser, st *wslbridge.Stream) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		buf := make([]byte, 32<<10)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				if _, werr := st.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		buf := make([]byte, 16<<10)
		for {
			n, err := stderr.Read(buf)
			if n > 0 {
				_ = st.WriteStderr(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer stdin.Close()
		_, _ = io.Copy(stdin, st)
	}()
	waitDone := make(chan struct{})
	go func() {
		for {
			select {
			case <-waitDone:
				return
			case sig := <-st.Signals():
				signalProcessGroup(cmd, sig)
			case <-ctx.Done():
				signalProcessGroup(cmd, "TERM")
				timer := time.NewTimer(2 * time.Second)
				select {
				case <-waitDone:
					timer.Stop()
				case <-timer.C:
					signalProcessGroup(cmd, "KILL")
				}
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	close(waitDone)
	wg.Wait()
	if waitErr == nil {
		_ = st.CloseWithExit(0, "")
		return
	}
	code := 1
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = exitErr.ExitCode()
	}
	_ = st.CloseWithExit(code, waitErr.Error())
}

func runWatchStream(ctx context.Context, st *wslbridge.Stream, meta wslbridge.WatchOpenMeta) {
	var writeMu sync.Mutex
	stop, err := gitwatch.WatchPaths(meta.Roots, func(paths []string, overflow bool, werr error) {
		ev := wslbridge.WatchEvent{Paths: paths, Overflow: overflow}
		if werr != nil {
			ev.Error = werr.Error()
		}
		line, err := json.Marshal(ev)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = st.Write(append(line, '\n'))
		writeMu.Unlock()
	})
	if err != nil {
		_ = st.CloseWithExit(1, err.Error())
		return
	}
	defer stop()
	<-ctx.Done()
	_ = st.CloseWithExit(0, "")
}

type localMCPReq struct {
	MCPKind string   `json:"mcp_kind"`
	Args    []string `json:"args,omitempty"`
}

func startLocalMCPBridgeSocket() (string, net.Listener, error) {
	dir := os.TempDir()
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cacheDir := filepath.Join(home, ".cache", "jijm")
		if err := os.MkdirAll(cacheDir, 0o700); err == nil {
			_ = os.Chmod(cacheDir, 0o700)
			dir = cacheDir
		}
	}
	path := filepath.Join(dir, fmt.Sprintf("jijm-wsl-mcp-%d.sock", os.Getpid()))
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return "", nil, err
	}
	_ = os.Chmod(path, 0o600)
	return path, ln, nil
}

func serveLocalMCPProxy(ln net.Listener, srv *wslbridge.Server) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			var header localMCPReq
			dec := json.NewDecoder(c)
			if err := dec.Decode(&header); err != nil {
				return
			}
			st, err := srv.OpenMCP(header.MCPKind, header.Args)
			if err != nil {
				return
			}
			defer st.Close()
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = io.Copy(c, st)
			}()
			_, _ = io.Copy(st, io.MultiReader(dec.Buffered(), c))
			_ = st.Close()
			wg.Wait()
		}(conn)
	}
}

func runMCPProxy(args []string) int {
	sock := strings.TrimSpace(os.Getenv("JIJM_WSL_MCP_SOCKET"))
	if sock == "" {
		fmt.Fprintln(os.Stderr, "jijm-wsl-exec mcp-proxy: JIJM_WSL_MCP_SOCKET is not set")
		return 1
	}
	kind := "board"
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--kind" && i+1 < len(args) {
			kind = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jijm-wsl-exec mcp-proxy: dial: %v\n", err)
		return 1
	}
	defer conn.Close()
	hdr, _ := json.Marshal(localMCPReq{MCPKind: kind, Args: rest})
	if _, err := conn.Write(append(hdr, '\n')); err != nil {
		return 1
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(os.Stdout, conn)
	}()
	_, _ = io.Copy(conn, os.Stdin)
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	wg.Wait()
	return 0
}

func setEnvKV(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
