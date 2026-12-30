//go:build windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"jijm/internal/core"
)

const windowsFirewallRuleName = "jijm-host QUIC (UDP 47800)"

func serviceCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: jijm-host service <install|uninstall|start|stop|status> [flags]")
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "install":
		return serviceInstall(rest, stdout, stderr)
	case "uninstall":
		return serviceUninstall(rest, stdout, stderr)
	case "start":
		return serviceRunSchtasks([]string{"/Run", "/TN", windowsTaskName}, stdout, stderr)
	case "stop":
		return serviceRunSchtasks([]string{"/End", "/TN", windowsTaskName}, stdout, stderr)
	case "status":
		return serviceRunSchtasks([]string{"/Query", "/TN", windowsTaskName, "/FO", "LIST", "/V"}, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "jijm-host service: unknown subcommand %q (expected install|uninstall|start|stop|status)\n", sub)
		return 2
	}
}

func serviceInstall(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("service install", stderr, &common)
	binFlag := fs.String("bin", "", "path to jijm-host.exe (default: current executable)")
	noTray := fs.Bool("no-tray", false, "run without the Windows system tray icon")
	relayOnly := fs.Bool("relay-only", false, "skip opening Windows Defender Firewall UDP 47800")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	exePath := strings.TrimSpace(*binFlag)
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "jijm-host service install: locate executable: %v\n", err)
			return 1
		}
	}
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	}

	runArgs := []string{"run"}
	if *noTray {
		runArgs = append(runArgs, "--no-tray")
	} else {
		runArgs = append(runArgs, "--tray")
	}
	if common.settings != "" {
		runArgs = append(runArgs, "--settings", fmt.Sprintf(`"%s"`, common.settings))
	}
	if common.mobile != "" {
		runArgs = append(runArgs, "--mobile", fmt.Sprintf(`"%s"`, common.mobile))
	}

	userID := ""
	if u, err := user.Current(); err == nil {
		userID = u.Username
	}
	xmlText := buildWindowsTaskXML(userID, exePath, strings.Join(runArgs, " "))
	tmpFile, err := os.CreateTemp("", "jijm-host-task-*.xml")
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host service install: create temp XML: %v\n", err)
		return 1
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if err := writeUTF16LE(tmpFile, xmlText); err != nil {
		_ = tmpFile.Close()
		fmt.Fprintf(stderr, "jijm-host service install: write XML: %v\n", err)
		return 1
	}
	if err := tmpFile.Close(); err != nil {
		fmt.Fprintf(stderr, "jijm-host service install: close XML: %v\n", err)
		return 1
	}

	out, err := exec.Command("schtasks", "/Create", "/TN", windowsTaskName, "/XML", tmpPath, "/F").CombinedOutput()
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host service install: schtasks failed (run from an elevated PowerShell): %v\n%s\n", err, strings.TrimSpace(string(out)))
		return 1
	}
	fmt.Fprintf(stdout, "installed Task Scheduler task %q (%s)\n", windowsTaskName, exePath)

	if !*relayOnly && !isMobileRelayOnly() {
		_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+windowsFirewallRuleName).Run()
		fwOut, fwErr := exec.Command(
			"netsh", "advfirewall", "firewall", "add", "rule",
			"name="+windowsFirewallRuleName,
			"dir=in", "action=allow", "protocol=UDP", "localport=47800",
			"program="+exePath,
			"profile=private,domain",
		).CombinedOutput()
		if fwErr != nil {
			fmt.Fprintf(stderr, "warning: could not add Windows Defender Firewall UDP 47800 rule: %v (%s)\n", fwErr, strings.TrimSpace(string(fwOut)))
		} else {
			fmt.Fprintln(stdout, "added Windows Defender Firewall rule for inbound UDP 47800 (private/domain)")
		}
	}
	return 0
}

func serviceUninstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("service uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = exec.Command("schtasks", "/End", "/TN", windowsTaskName).Run()
	out, err := exec.Command("schtasks", "/Delete", "/TN", windowsTaskName, "/F").CombinedOutput()
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host service uninstall: %v\n%s\n", err, strings.TrimSpace(string(out)))
		return 1
	}
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+windowsFirewallRuleName).Run()
	fmt.Fprintf(stdout, "removed Task Scheduler task %q and firewall rule\n", windowsTaskName)
	return 0
}

func serviceRunSchtasks(args []string, stdout, stderr io.Writer) int {
	out, err := exec.Command("schtasks", args...).CombinedOutput()
	if len(out) > 0 {
		fmt.Fprintln(stdout, strings.TrimSpace(string(out)))
	}
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host service: %v\n", err)
		return 1
	}
	return 0
}

func writeUTF16LE(w io.Writer, s string) error {
	// UTF-16LE BOM followed by encoded code units.
	if _, err := w.Write([]byte{0xFF, 0xFE}); err != nil {
		return err
	}
	units := utf16.Encode([]rune(s))
	buf := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	_, err := w.Write(buf)
	return err
}

func isMobileRelayOnly() bool {
	raw, err := os.ReadFile(core.MobilePath())
	if err != nil {
		return false
	}
	var cfg struct {
		Relay struct {
			Only bool `json:"only"`
		} `json:"relay"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return false
	}
	return cfg.Relay.Only
}
