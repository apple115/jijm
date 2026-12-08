package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"jijm/internal/core"
	"jijm/internal/fsutil"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

func startBundledHost(ctx context.Context, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath()); err == nil {
		probe, stop := context.WithTimeout(ctx, 300*time.Millisecond)
		transport := remote.NewLocalTransport(ep.Socket)
		client, err := transport.OpenClient(probe, remote.ClientConfig{
			DeviceID: "desktop-launcher", ConnectTimeout: 300 * time.Millisecond, HandshakeTimeout: 300 * time.Millisecond,
		})
		stop()
		_ = transport.Close()
		if err == nil {
			_ = client.Close()
			return nil
		}
	}
	return startDesktopHost(ctx, binary, launchctl)
}

func startDesktopHost(ctx context.Context, binary string, launch func(context.Context, ...string) error) error {
	settings, err := filepath.Abs(core.SettingsPath())
	if err != nil {
		return err
	}
	if binary == "" || core.SettingsPath() == "" {
		return fmt.Errorf("找不到本机 host 或设置目录")
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(settings))
	label := fmt.Sprintf("dev.jijm.host.%x", key[:8])
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	service := domain + "/" + label
	if launch(ctx, "print", service) == nil {
		// The launchd job is already registered, but startBundledHost only
		// reaches here when the socket probe failed (e.g. host stopped cleanly
		// during an app update). Kickstart it so launchd starts the process.
		return launch(ctx, "kickstart", service)
	}

	dir := filepath.Join(filepath.Dir(settings), "host-runtime")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, label+".plist")
	logPath := filepath.Join(dir, "host.log")
	var plist bytes.Buffer
	plist.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key>`)
	writePlistString(&plist, label)
	plist.WriteString(`<key>ProgramArguments</key><array>`)
	writePlistString(&plist, binary)
	writePlistString(&plist, "run")
	plist.WriteString(`</array><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict><key>ThrottleInterval</key><integer>3</integer><key>ProcessType</key>`)
	writePlistString(&plist, "Standard")
	plist.WriteString(`<key>WorkingDirectory</key>`)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	writePlistString(&plist, home)
	plist.WriteString(`<key>StandardErrorPath</key>`)
	writePlistString(&plist, logPath)
	plist.WriteString(`<key>EnvironmentVariables</key><dict><key>JIJM_MANAGED_DESKTOP</key><string>1</string><key>JIJM_SETTINGS</key>`)
	writePlistString(&plist, settings)
	for _, key := range []string{
		"JIJM_DOCS", "JIJM_MOBILE", "JIJM_HOSTS", "JIJM_LOCAL_SOCKET", "JIJM_LOCAL_ENDPOINT",
		"JIJM_HC", "JIJM_CLAUDE", "JIJM_CODEX", "JIJM_PI", "JIJM_AGY", "CLAUDE_CONFIG_DIR", "PATH",
		"LANG", "LC_ALL", "LC_CTYPE", "TERM", "COLORTERM", "CLICOLOR",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "no_proxy", "GODEBUG",
	} {
		if value := os.Getenv(key); value != "" {
			fmt.Fprintf(&plist, "<key>%s</key>", key)
			writePlistString(&plist, value)
		}
	}
	if shell := hc.DefaultShell(); shell != "" {
		plist.WriteString(`<key>SHELL</key>`)
		writePlistString(&plist, shell)
	}
	plist.WriteString(`</dict></dict></plist>`)
	if err := fsutil.WriteFileAtomic(path, plist.Bytes(), fsutil.AtomicWriteOptions{Perm: 0o600}); err != nil {
		return err
	}
	if err := launch(ctx, "bootstrap", domain, path); err != nil && launch(ctx, "print", service) != nil {
		return err
	}
	return nil
}

func writePlistString(buf *bytes.Buffer, value string) {
	buf.WriteString("<string>")
	_ = xml.EscapeText(buf, []byte(value))
	buf.WriteString("</string>")
}

func launchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, out)
	}
	return nil
}
