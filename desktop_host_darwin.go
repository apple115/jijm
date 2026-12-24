//go:build darwin && !ios

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

func startBundledHost(ctx context.Context, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return ensureBundledHost(ctx, binary, probeLocalHostVersion, bundledHostVersion, launchctl)
}

func ensureBundledHost(
	ctx context.Context,
	binary string,
	probe func(context.Context) (version string, alive bool),
	versionOf func(context.Context, string) string,
	launch func(context.Context, ...string) error,
) error {
	runningVersion, alive := probe(ctx)
	if alive {
		if hostNeedsRestart(runningVersion, versionOf(ctx, binary)) {
			return restartManagedDesktopHost(ctx, binary, launch)
		}
		// A managed host that still runs from an older bundle layout (or from
		// an app backup moved after an update) has a different TCC identity.
		// Restart it from the current bundle even when the version matches.
		spec, err := resolveDesktopHostSpec(binary)
		if err == nil && launch(ctx, "print", spec.service) == nil {
			if existing, ok := plistProgramPath(spec.plist); ok && existing != spec.binary {
				return restartManagedDesktopHost(ctx, binary, launch)
			}
		}
		return nil
	}
	return startDesktopHost(ctx, binary, launch)
}

func hostNeedsRestart(running, bundled string) bool {
	running = strings.TrimSpace(running)
	bundled = strings.TrimSpace(bundled)
	if bundled == "" || bundled == "dev" {
		return false
	}
	return running != bundled
}

func probeLocalHostVersion(ctx context.Context) (string, bool) {
	ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath())
	if err != nil {
		return "", false
	}
	probe, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	transport := remote.NewLocalTransport(ep.Socket)
	defer func() { _ = transport.Close() }()
	client, err := transport.OpenClient(probe, remote.ClientConfig{
		DeviceID: "desktop-launcher", ConnectTimeout: 300 * time.Millisecond, HandshakeTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		return "", false
	}
	defer func() { _ = client.Close() }()
	if err := client.Call(probe, "ping", nil, nil); err != nil {
		return "", false
	}
	if hello, ok := client.Hello(); ok {
		return strings.TrimSpace(hello.ServerVersion), true
	}
	return "", true
}

func bundledHostVersion(ctx context.Context, binary string) string {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return ""
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, binary, "version").Output()
	if err != nil {
		return ""
	}
	return parseHostVersionOutput(string(out))
}

func parseHostVersionOutput(raw string) string {
	line := strings.TrimSpace(raw)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	return strings.TrimSpace(strings.TrimPrefix(line, "jijm-host "))
}

type desktopHostSpec struct {
	settings string
	binary   string
	label    string
	domain   string
	service  string
	dir      string
	plist    string
	logPath  string
}

func resolveDesktopHostSpec(binary string) (desktopHostSpec, error) {
	settings, err := filepath.Abs(core.SettingsPath())
	if err != nil {
		return desktopHostSpec{}, err
	}
	if binary == "" || core.SettingsPath() == "" {
		return desktopHostSpec{}, fmt.Errorf("找不到本机 host 或设置目录")
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return desktopHostSpec{}, err
	}
	key := sha256.Sum256([]byte(settings))
	label := fmt.Sprintf("dev.jijm.host.%x", key[:8])
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	dir := filepath.Join(filepath.Dir(settings), "host-runtime")
	return desktopHostSpec{
		settings: settings,
		binary:   binary,
		label:    label,
		domain:   domain,
		service:  domain + "/" + label,
		dir:      dir,
		plist:    filepath.Join(dir, label+".plist"),
		logPath:  filepath.Join(dir, "host.log"),
	}, nil
}

// restartManagedDesktopHost restarts a launchd-managed bundled host when the
// app was updated while an older jijm-host stayed alive in the background. A
// manually started host with no launchd job is left alone.
func restartManagedDesktopHost(ctx context.Context, binary string, launch func(context.Context, ...string) error) error {
	spec, err := resolveDesktopHostSpec(binary)
	if err != nil {
		return err
	}
	if launch(ctx, "print", spec.service) != nil {
		return nil
	}
	if existing, ok := plistProgramPath(spec.plist); ok && existing != spec.binary {
		if err := writeDesktopHostPlist(spec); err != nil {
			return err
		}
		_ = launch(ctx, "bootout", spec.service)
		if err := launch(ctx, "bootstrap", spec.domain, spec.plist); err != nil && launch(ctx, "print", spec.service) != nil {
			return err
		}
		return nil
	}
	return launch(ctx, "kickstart", "-k", spec.service)
}

func startDesktopHost(ctx context.Context, binary string, launch func(context.Context, ...string) error) error {
	spec, err := resolveDesktopHostSpec(binary)
	if err != nil {
		return err
	}
	if launch(ctx, "print", spec.service) == nil {
		if existing, ok := plistProgramPath(spec.plist); ok && existing != spec.binary {
			if err := writeDesktopHostPlist(spec); err != nil {
				return err
			}
			_ = launch(ctx, "bootout", spec.service)
			if err := launch(ctx, "bootstrap", spec.domain, spec.plist); err != nil && launch(ctx, "print", spec.service) != nil {
				return err
			}
			return nil
		}
		// The launchd job is already registered, but startBundledHost only
		// reaches here when the socket probe failed (e.g. host stopped cleanly
		// during an app update). Kickstart it so launchd starts the process.
		return launch(ctx, "kickstart", spec.service)
	}

	if err := writeDesktopHostPlist(spec); err != nil {
		return err
	}
	if err := launch(ctx, "bootstrap", spec.domain, spec.plist); err != nil && launch(ctx, "print", spec.service) != nil {
		return err
	}
	return nil
}

func writeDesktopHostPlist(spec desktopHostSpec) error {
	if err := os.MkdirAll(spec.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(spec.dir, 0o700); err != nil {
		return err
	}
	var plist bytes.Buffer
	plist.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key>`)
	writePlistString(&plist, spec.label)
	plist.WriteString(`<key>ProgramArguments</key><array>`)
	writePlistString(&plist, spec.binary)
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
	writePlistString(&plist, spec.logPath)
	plist.WriteString(`<key>EnvironmentVariables</key><dict><key>JIJM_MANAGED_DESKTOP</key><string>1</string><key>JIJM_SETTINGS</key>`)
	writePlistString(&plist, spec.settings)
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
	return fileutil.WriteFileAtomic(spec.plist, plist.Bytes(), fileutil.AtomicWriteOptions{Perm: 0o600})
}

func plistProgramPath(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	wantArray := false
	inArray := false
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return "", false
			}
			return "", false
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case !wantArray && !inArray && se.Name.Local == "key":
			var key string
			if err := dec.DecodeElement(&key, &se); err != nil {
				return "", false
			}
			if key == "ProgramArguments" {
				wantArray = true
			}
		case wantArray && se.Name.Local == "array":
			wantArray = false
			inArray = true
		case inArray && se.Name.Local == "string":
			var prog string
			if err := dec.DecodeElement(&prog, &se); err != nil {
				return "", false
			}
			prog = strings.TrimSpace(prog)
			return prog, prog != ""
		}
	}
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
