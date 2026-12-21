// jijm-host runs the jijm host without the desktop window.
//
//	jijm-host            run until SIGINT/SIGTERM
//	jijm-host run        the same, explicitly
//	jijm-host pair       enable mobile access, print one pairing URI and a QR
//	jijm-host status     print the listener and paired devices
//	jijm-host doctor     report dependencies, docs lock and chat index
//	jijm-host permissions request [screen-recording|control]
//	                     ask macOS for a permission, or open Settings
//	jijm-host permissions guide screen-recording|control
//	                     show the drag-into-Settings panel
//	jijm-host update     replace the installed binary with the published release
//	jijm-host version    print the build version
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
	"strings"
	"syscall"
	"time"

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
  jijm-host pair [--name NAME] [--settings PATH] [--mobile PATH]
  jijm-host status [--settings PATH] [--mobile PATH] [--json]
  jijm-host doctor [--settings PATH] [--mobile PATH]
  jijm-host workflow submit [--settings PATH] PLAN.json
  jijm-host workflow status [--settings PATH] ID
  jijm-host update [--check]
  jijm-host version

Commands:
  run      run headless until SIGINT/SIGTERM (the default)
  pair     enable mobile access, pair one device, print its jijm:// URI and
           a scannable QR (stderr)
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one command. It returns the process exit code so tests can
// drive every command without signals.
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
	case "pair":
		return pairCommand(rest, stdout, stderr)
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

// commonFlags are the two paths every command accepts. An empty flag leaves
// the environment override and the platform default in place.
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

// parseCommon parses the shared flags and rejects stray arguments. A help
// request is reported as handled with code 0.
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

// runHost starts the app core without a window, reports the listener once,
// and waits for the signal context.
func runHost(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("run", stderr, &common)
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	runtime, state, err := startHostRuntime(ctx, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "jijm-host: %v\n", err)
		return 1
	}
	defer runtime.stop()
	switch {
	case state.Listening:
		runtime.logInfo(fmt.Sprintf("listening on UDP %s, %d paired device(s)", state.Addr, len(state.Devices)), map[string]any{
			"addr": state.Addr, "port": state.Port, "devices": len(state.Devices),
		})
	case state.Enabled && state.LastError != "":
		// The saved switch was on but the listener never bound. This host is
		// not serving phones, so the process fails instead of idling.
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

// pairCommand enables mobile access when needed, pairs a device and prints
// its URI. The URI carries the device PSK, so it is the only thing written
// to stdout; the scannable QR goes to stderr.
func pairCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	name := "iPhone"
	qr, noQR := true, false
	fs := newFlagSet("pair", stderr, &common)
	fs.StringVar(&name, "name", "iPhone", "device name")
	fs.BoolVar(&qr, "qr", true, "print a scannable QR on stderr")
	fs.BoolVar(&noQR, "no-qr", false, "suppress the scannable QR")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}

	uri, err := pairMobileDevice(name)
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

func pairMobileDevice(name string) (string, error) {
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
	_, uri, err := h.CreatePairingDevice(name)
	return uri, err
}

// statusCommand reads the saved mobile configuration and reports it without
// binding the port or starting hc.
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
	Devices   []statusDevice `json:"devices"`
	Metrics   diag.Snapshot  `json:"metrics"`
}
