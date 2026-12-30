//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"jijm/internal/screencast"
	"jijm/internal/wslbridge"
)

func reportPlatformDoctor(out io.Writer, settings runtimeSettings) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// 1. Elevation / UIPI status.
	if wslbridge.IsElevated() {
		fmt.Fprintln(out, "windows elevation: elevated (SendInput can control admin windows; child processes de-elevated)")
	} else {
		fmt.Fprintln(out, "windows elevation: standard user (admin windows may block remote SendInput; install via `jijm-host service install` from elevated PowerShell)")
	}

	// 2. WSL distros and embedded Linux executor check.
	distros := wslbridge.ListDistros(ctx)
	defEnv := wslbridge.ResolveDefaultEnv(settings.DefaultEnv, distros)
	if len(distros) == 0 {
		fmt.Fprintf(out, "wsl: no distributions detected (default_env: %s)\n", defEnv)
	} else {
		names := make([]string, 0, len(distros))
		for _, d := range distros {
			if d.Default {
				names = append(names, d.Name+" (default)")
			} else {
				names = append(names, d.Name)
			}
		}
		fmt.Fprintf(out, "wsl distros: %s | default_env: %s\n", strings.Join(names, ", "), defEnv)

		if raw, hash, err := wslbridge.EmbeddedWSLExecPayload(); err != nil {
			fmt.Fprintf(out, "wsl executor: warn (%v)\n", err)
		} else {
			fmt.Fprintf(out, "wsl executor: embedded (%s, %d bytes ELF)\n", hash, len(raw))
			// Probe the default WSL distro through the embedded executor.
			targetDistro := distros[0].Name
			if strings.HasPrefix(defEnv, "wsl:") {
				targetDistro = strings.TrimPrefix(defEnv, "wsl:")
			}
			probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
			client, err := wslbridge.DialDistro(probeCtx, targetDistro)
			if err != nil {
				fmt.Fprintf(out, "wsl probe (%s): warn (%v)\n", targetDistro, err)
			} else {
				if pr, perr := client.Probe(probeCtx); perr != nil {
					fmt.Fprintf(out, "wsl probe (%s): warn (%v)\n", targetDistro, perr)
				} else {
					fmt.Fprintf(out, "wsl probe (%s): ok home=%s hc=%q claude=%q codex=%q pi=%q agy=%q git=%q inotify=%t\n",
						targetDistro, pr.Home, pr.HCPath, pr.ClaudePath, pr.CodexPath, pr.PiPath, pr.AgyPath, pr.GitPath, pr.InotifyOK)
				}
				_ = client.Close()
			}
			probeCancel()
		}
	}

	// 3. Windows GPU screencast sidecar (jijm-wincast.exe).
	if bin, err := screencast.ResolveWincastBinary(); err != nil {
		fmt.Fprintf(out, "wincast: missing (%v)\n", err)
	} else {
		fmt.Fprintf(out, "wincast: ok %s\n", bin)
		hw264, hwHEVC, hasVDD, encName, perr := screencast.ProbeHardware(ctx)
		if perr != nil {
			fmt.Fprintf(out, "wincast probe: warn (%v)\n", perr)
		} else {
			fmt.Fprintf(out, "wincast gpu: hevc=%t h264=%t encoder=%q vdd=%t\n", hwHEVC, hw264, encName, hasVDD)
		}
	}

	// 4. Task Scheduler & Firewall status.
	if err := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", windowsTaskName).Run(); err != nil {
		fmt.Fprintf(out, "task scheduler: not installed (run `jijm-host service install`)\n")
	} else {
		fmt.Fprintf(out, "task scheduler: installed (%s)\n", windowsTaskName)
	}
	if err := exec.CommandContext(ctx, "netsh", "advfirewall", "firewall", "show", "rule", "name="+windowsFirewallRuleName).Run(); err != nil {
		fmt.Fprintln(out, "firewall udp 47800: not configured (optional if using relay-only)")
	} else {
		fmt.Fprintln(out, "firewall udp 47800: ok")
	}
	return false
}
