package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"jijm/internal/board"
	"jijm/internal/core"
	"jijm/internal/diag"
	"jijm/internal/hostcore"
	"jijm/internal/localstore"
	"jijm/internal/screencast"
	"jijm/internal/sshlogs"
)

const usageText = `jijm-host runs the jijm host without its window.

Usage:
  jijm-host [run] [--settings PATH] [--mobile PATH]
  jijm-host pair [--name NAME] [--relay-only] [--settings PATH] [--mobile PATH]
  jijm-host relay [--url URL] [--enable|--disable] [--only] [--settings PATH] [--mobile PATH]
  jijm-host status [--settings PATH] [--mobile PATH] [--json]
  jijm-host doctor [--settings PATH] [--mobile PATH]
  jijm-host workflow submit [--settings PATH] PLAN.json
  jijm-host workflow status [--settings PATH] ID
  jijm-host board <list|read|write-doc|write-board|comment|render> [flags]
  jijm-host board-mcp
  jijm-host update [--check]
  jijm-host version

Commands:
  run      run headless until SIGINT/SIGTERM (the default)
  pair     enable mobile access, pair one device, print its jijm:// URI and
           a scannable QR (stderr); --relay-only turns on relay-only mode
           first (no direct addresses in the link, no direct listener)
  relay    show or configure the Cloudflare relay: --url URL sets the
           relay address, --enable generates room/host key if needed,
           --disable turns it off, --only toggles relay-only mode
           (--only=false turns it back off); no flags just shows the state.
           Relay-only changes apply on the next run/restart
  status   print enabled, port, listening and the paired devices; --json
           adds the last host-metrics.json snapshot
  doctor   report settings/docs, the docs lock, hc/claude/git/gh/python3,
           the SQLite chat index and the relay switch
  permissions status
           print Screen Recording and input control permission state
  permissions request [screen-recording|control]
           ask macOS for the permission, or open System Settings when it
           was already refused (default: screen-recording)
  permissions guide screen-recording|control
           open System Settings with the app to drag into the permission
           list, following its window
  bark     configure Bark phone push: --key KEY [--server URL]
           [--completion on|off] [--test]; no flags shows the saved
           configuration, --clear removes it
  update   replace the installed binary with the published release and
           restart the service (--check only reports)
  version  print the build version

Flags:
  --settings PATH   settings.json (default: $JIJM_SETTINGS, then the
                    platform config dir)
  --mobile PATH     mobile.json (default: $JIJM_MOBILE, then next to
                    settings.json)
  --name NAME       device name for pair (default: iPhone)
  --relay-only      pair in relay-only mode (pair command)
  --only            relay-only mode for the host (relay command)
  --qr              print a scannable QR on stderr (default)
  --no-qr           suppress the QR; stdout still carries the URI
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == sshlogs.MCPCommand {
		if err := sshlogs.RunCommand(context.Background(), os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == board.MCPCommand {
		os.Exit(boardMCPCommand(context.Background(), os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	command := "run"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, rest = args[0], args[1:]
	}
	switch command {
	case "run":
		return runHost(ctx, rest, stdout, stderr)
	case "workflow":
		return workflowCommand(ctx, rest, stdout, stderr)
	case "board":
		return boardCommand(ctx, rest, os.Stdin, stdout, stderr)
	case "board-mcp":
		return boardMCPCommand(ctx, rest, os.Stdin, stdout, stderr)
	case "pair":
		return pairCommand(rest, stdout, stderr)
	case "relay":
		return relayCommand(rest, stdout, stderr)
	case "status":
		return statusCommand(rest, stdout, stderr)
	case "doctor":
		return doctorCommand(rest, stdout, stderr)
	case "permissions":
		return permissionsCommand(rest, stdout, stderr)
	case "bark":
		return barkCommand(ctx, rest, stdout, stderr)
	case "update":
		return updateCommand(rest, stdout, stderr)
	case "virtual-display-helper":
		return screencast.VirtualDisplayHelper(rest, os.Stdin, os.Stdout, os.Stderr)
	case "version":
		return versionCommand(rest, stdout, stderr)
	case "help":
		fmt.Fprint(stdout, usageText)
		return 0
	default:
		fmt.Fprintf(stderr, "jijm-host: unknown command %q\n\n%s", command, usageText)
		return 2
	}
}

type commonFlags struct {
	settings string
	mobile   string
}

func (c *commonFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.settings, "settings", "", "settings.json path")
	fs.StringVar(&c.mobile, "mobile", "", "mobile.json path")
}

func (c *commonFlags) apply() error {
	if c.settings != "" {
		if err := os.Setenv("JIJM_SETTINGS", c.settings); err != nil {
			return err
		}
	}
	if c.mobile != "" {
		if err := os.Setenv("JIJM_MOBILE", c.mobile); err != nil {
			return err
		}
	}
	return nil
}

func newFlagSet(name string, stderr io.Writer, common *commonFlags) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	common.register(fs)
	return fs
}

func parseCommon(fs *flag.FlagSet, args []string, common *commonFlags, stderr io.Writer) (code int, ok bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jijm-host: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2, false
	}
	if err := common.apply(); err != nil {
		fmt.Fprintf(stderr, "jijm-host: %v\n", err)
		return 1, false
	}
	return 0, true
}

func runHost(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("run", stderr, &common)
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(256 << 20)
	}

	runtime, state, err := startHostRuntime(ctx, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host: %v\n", err)
		return 1
	}
	defer runtime.stop()
	switch {
	case state.Listening && state.RelayOnly:
		runtime.logInfo(fmt.Sprintf("serving through the relay only (no direct UDP listener), %d paired device(s)", len(state.Devices)), map[string]any{
			"port": state.Port, "devices": len(state.Devices), "relay_only": true,
		})
	case state.Listening:
		runtime.logInfo(fmt.Sprintf("listening on UDP %s, %d paired device(s)", state.Addr, len(state.Devices)), map[string]any{
			"addr": state.Addr, "port": state.Port, "devices": len(state.Devices),
		})
	case state.Enabled && state.LastError != "":

		runtime.logError("mobile listener failed: "+state.LastError, map[string]any{
			"port": state.Port, "devices": len(state.Devices),
		})
		if os.Getenv("JIJM_MANAGED_DESKTOP") != "1" || runtime.local == nil {
			return 1
		}
	case state.LastError != "":
		runtime.logInfo(fmt.Sprintf("not listening: %s, %d paired device(s)", state.LastError, len(state.Devices)), map[string]any{
			"port": state.Port, "devices": len(state.Devices),
		})
	default:
		runtime.logInfo(fmt.Sprintf("not listening (mobile access disabled), %d paired device(s)", len(state.Devices)), map[string]any{
			"port": state.Port, "devices": len(state.Devices),
		})
	}

	select {
	case <-ctx.Done():
		return 0
	case <-runtime.restartCh:
		return hostRestartForPermission
	}
}

func pairCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	name := "iPhone"
	qr, noQR := true, false
	relayOnly := false
	fs := newFlagSet("pair", stderr, &common)
	fs.StringVar(&name, "name", "iPhone", "device name")
	fs.BoolVar(&qr, "qr", true, "print a scannable QR on stderr")
	fs.BoolVar(&noQR, "no-qr", false, "suppress the scannable QR")
	fs.BoolVar(&relayOnly, "relay-only", false, "enable relay-only mode (requires a complete relay) and pair through it only")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	uri, err := pairMobileDevice(name, relayOnly)
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host: pair: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, uri)
	if qr && !noQR {
		code, err := terminalQR(uri)
		if err != nil {
			fmt.Fprintf(stderr, "jijm-host: qr: %v\n", err)
		} else {
			fmt.Fprintln(stderr, "jijm-host: scan this code with the phone camera (stdout has the URI):")
			fmt.Fprint(stderr, code)
		}
	}
	return 0
}

func pairMobileDevice(name string, relayOnly bool) (string, error) {
	docs, err := localstore.OpenService(core.LocalDocsDir())
	if err != nil {
		return "", hostcore.PairingDocumentError(err)
	}
	defer docs.Close()

	h := hostcore.NewHost(hostcore.Deps{
		Path: core.MobilePath,
		Identity: func() (string, string, string) {
			return docs.WorkspaceID(), docs.DeviceID(), core.LocalDocsHostKind()
		},
	})
	if relayOnly {
		// Persisted before pairing so this link — and every later one —
		// carries no direct addresses; CreatePairingDevice reloads nothing
		// (Loaded is set), it reads the mode from this same config.
		h.LoadConfig()
		if err := h.SetRelayOnly(true); err != nil {
			return "", err
		}
	}
	_, uri, err := h.CreatePairingDevice(name)
	return uri, err
}

// relayCommand is the headless way to configure the relay on a box with no
// GUI (e.g. a Linux host in a TCP-egress-only network). It only persists
// mobile.json — run it while the host is stopped; a running host picks the
// changes up on its next restart (relay-only binds/skips its listener at
// Start either way).
func relayCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	var relayURL string
	enable, disable, only := false, false, false
	fs := newFlagSet("relay", stderr, &common)
	fs.StringVar(&relayURL, "url", "", "Cloudflare relay URL (https://…workers.dev)")
	fs.BoolVar(&enable, "enable", false, "enable the relay (generates room/host key if missing)")
	fs.BoolVar(&disable, "disable", false, "disable the relay")
	fs.BoolVar(&only, "only", false, "relay-only mode: no direct UDP listener, pairing carries no direct addresses")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}
	if enable && disable {
		fmt.Fprintln(stderr, "jijm-host: relay: --enable and --disable cannot be combined")
		return 2
	}
	onlySet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "only" {
			onlySet = true
		}
	})

	h := hostcore.NewHost(hostcore.Deps{Path: core.MobilePath})
	h.LoadConfig()
	apply := func(err error) bool {
		if err != nil {
			fmt.Fprintf(stderr, "jijm-host: relay: %v\n", err)
		}
		return err == nil
	}
	if relayURL != "" && !apply(h.SetRelayURL(relayURL)) {
		return 1
	}
	if enable && !apply(h.SetRelayEnabled(true)) {
		return 1
	}
	if disable && !apply(h.SetRelayEnabled(false)) {
		return 1
	}
	if onlySet && !apply(h.SetRelayOnly(only)) {
		return 1
	}
	relay := h.Config.Relay
	fmt.Fprintf(stdout, "relay: enabled=%t only=%t url=%s\n", relay.Enabled, relay.Only, relay.URL)
	if relay.Only {
		fmt.Fprintln(stdout, "relay-only: pairing carries no direct addresses and the host binds no direct listener (applies on restart)")
	}
	return 0
}

func statusCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	asJSON := false
	fs := newFlagSet("status", stderr, &common)
	fs.BoolVar(&asJSON, "json", false, "print status as JSON with the last metrics snapshot")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	h := hostcore.NewHost(hostcore.Deps{Path: core.MobilePath})
	state := h.State()
	if asJSON {
		report := statusReport{
			Enabled:   state.Enabled,
			Port:      state.Port,
			Listening: state.Listening,
			Addr:      state.Addr,
			LastError: state.LastError,
			RelayOnly: h.Config.Relay.Only,
			Devices:   make([]statusDevice, 0, len(state.Devices)),
			Metrics:   diag.EmptySnapshot(),
		}
		for _, device := range state.Devices {
			out := statusDevice{Name: device.Name}
			if !device.LastSeen.IsZero() {
				out.LastSeen = device.LastSeen.UTC().Format(time.RFC3339)
			}
			report.Devices = append(report.Devices, out)
		}
		if path := diag.MetricsPath(core.SettingsPath()); path != "" {
			if snapshot, err := diag.ReadMetrics(path); err == nil {
				report.Metrics = snapshot
			}
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "jijm-host: status: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "enabled: %t\n", state.Enabled)
	fmt.Fprintf(stdout, "port: %d\n", state.Port)
	fmt.Fprintf(stdout, "listening: %t\n", state.Listening)
	if h.Config.Relay.Only {
		fmt.Fprintln(stdout, "relay-only: true")
	}
	if state.Addr != "" {
		fmt.Fprintf(stdout, "addr: %s\n", state.Addr)
	}
	if state.LastError != "" {
		fmt.Fprintf(stdout, "last error: %s\n", state.LastError)
	}
	fmt.Fprintf(stdout, "devices: %d\n", len(state.Devices))
	for _, device := range state.Devices {
		lastSeen := "never"
		if !device.LastSeen.IsZero() {
			lastSeen = device.LastSeen.Format(time.RFC3339)
		}
		fmt.Fprintf(stdout, "  - %s (last seen: %s)\n", device.Name, lastSeen)
	}
	return 0
}

type statusDevice struct {
	Name     string `json:"name"`
	LastSeen string `json:"last_seen,omitempty"`
}

type statusReport struct {
	Enabled   bool           `json:"enabled"`
	Port      int            `json:"port"`
	Listening bool           `json:"listening"`
	Addr      string         `json:"addr,omitempty"`
	LastError string         `json:"last_error,omitempty"`
	RelayOnly bool           `json:"relay_only,omitempty"`
	Devices   []statusDevice `json:"devices"`
	Metrics   diag.Snapshot  `json:"metrics"`
}
