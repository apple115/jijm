package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/hc"
	"jijm/internal/localstore"
)

func doctorCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("doctor", stderr, &common)
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	failed := false
	settingsPath := core.SettingsPath()
	var settings runtimeSettings
	if settingsPath == "" {
		fmt.Fprintln(stdout, "settings: missing (defaults apply)")
	} else if raw, err := os.ReadFile(settingsPath); err != nil {
		fmt.Fprintf(stdout, "settings: %s (warning: %v; defaults apply)\n", settingsPath, err)
	} else {
		fmt.Fprintf(stdout, "settings: %s\n", settingsPath)
		if err := json.Unmarshal(raw, &settings); err != nil {
			fmt.Fprintf(stdout, "settings: parse warning (%v)\n", err)
		}
	}

	docs := core.LocalDocsDir()
	if docs == "" {
		fmt.Fprintln(stdout, "docs: missing (no documents directory)")
		failed = true
	} else if info, err := os.Stat(docs); err != nil || !info.IsDir() {
		reason := err
		if reason == nil {
			reason = errors.New("not a directory")
		}
		fmt.Fprintf(stdout, "docs: %s (not usable: %v)\n", docs, reason)
		failed = true
	} else {
		fmt.Fprintf(stdout, "docs: %s (lock: %s)\n", docs, docsLockState(docs))
		if free := diskFree(docs); free != "" {
			fmt.Fprintf(stdout, "disk: %s free\n", free)
		}
		checkIndex(stdout, docs)
	}

	if path, err := hc.Find(settings.HCPath); err != nil {
		if runtime.GOOS == "windows" {
			fmt.Fprintf(stdout, "hc (windows): optional (%v; WSL hc is checked below)\n", err)
		} else {
			fmt.Fprintf(stdout, "hc: missing (%v)\n", err)
			failed = true
		}
	} else {
		printTool(stdout, "hc", path)
	}
	if path, err := claude.FindClaude(settings.ClaudePath); err != nil {
		if runtime.GOOS == "windows" {
			fmt.Fprintf(stdout, "claude (windows): optional (%v; WSL engines are checked below)\n", err)
		} else {
			fmt.Fprintf(stdout, "claude: missing (%v)\n", err)
			failed = true
		}
	} else {
		printTool(stdout, "claude", path)
	}
	for _, name := range []string{"git", "gh", "python3"} {
		if path, err := exec.LookPath(name); err != nil {
			fmt.Fprintf(stdout, "%s: warn (not found)\n", name)
		} else {
			printTool(stdout, name, path)
		}
	}
	reportRelay(stdout)
	reportEngineEnv(stdout)
	if reportPlatformDoctor(stdout, settings) {
		failed = true
	}
	if failed {
		return 1
	}
	return 0
}

func toolVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

func printTool(out io.Writer, name, path string) {
	if version := toolVersion(path); version != "" {
		fmt.Fprintf(out, "%s: ok %s (%s)\n", name, path, version)
		return
	}
	fmt.Fprintf(out, "%s: ok %s\n", name, path)
}

func docsLockState(dir string) string {
	path := filepath.Join(dir, "lock")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "none"
		}
		return "unknown"
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return "unknown"
	}
	defer f.Close()
	if err := fileutil.TryLockExclusive(f); err != nil {
		if errors.Is(err, fileutil.ErrFileLocked) {
			return "locked (host running)"
		}
		return "unknown"
	}
	_ = fileutil.UnlockFile(f)
	return "free"
}

func checkIndex(out io.Writer, docs string) {
	path := filepath.Join(docs, "chat-index.db")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(out, "chat index: not created yet")
		} else {
			fmt.Fprintf(out, "chat index: %v\n", err)
		}
		return
	}
	if err := localstore.CheckChatIndex(docs); err != nil {
		fmt.Fprintf(out, "chat index: corrupt (%v)\n", err)
		return
	}
	fmt.Fprintln(out, "chat index: ok")
}

// reportEngineEnv lists configured engine credential names (never values).
// Absence is fine: engines then fall back to their own stored login.
func reportEngineEnv(out io.Writer) {
	path := core.EngineEnvPath()
	entries, err := core.LoadEngineEnvStore(path)
	if err != nil {
		fmt.Fprintf(out, "engine env: unreadable (%v)\n", err)
		return
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "engine env: not configured (optional; engines use their own login)")
		return
	}
	fmt.Fprintf(out, "engine env: %s (values hidden)\n", strings.Join(core.SortedEngineEnvKeys(entries), ", "))
}

func reportRelay(out io.Writer) {
	path := core.MobilePath()
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(out, "relay: disabled (no mobile.json)")
		return
	}
	var cfg struct {
		Relay struct {
			Enabled bool   `json:"enabled"`
			Only    bool   `json:"only"`
			URL     string `json:"url"`
		} `json:"relay"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		fmt.Fprintf(out, "relay: unreadable (%v)\n", err)
		return
	}
	if !cfg.Relay.Enabled {
		if cfg.Relay.Only {
			fmt.Fprintln(out, "relay: disabled (relay-only is set but the relay is not enabled; the host will refuse to start)")
			return
		}
		fmt.Fprintln(out, "relay: disabled")
		return
	}
	if cfg.Relay.Only {
		fmt.Fprintf(out, "relay: enabled %s (relay-only: no direct UDP listener, pairing carries no direct addresses)\n", strings.TrimSpace(cfg.Relay.URL))
		return
	}
	fmt.Fprintf(out, "relay: enabled %s\n", strings.TrimSpace(cfg.Relay.URL))
}
