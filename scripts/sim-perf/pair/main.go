// Command sim-pair talks to the running desktop host over its local Unix
// socket (the same channel the desktop GUI uses) to create or remove a
// pairing device for simulator testing. It never edits mobile.json
// directly and never restarts the host.
//
//	go run ./scripts/sim-perf/pair create <device-name>
//	go run ./scripts/sim-perf/pair remove <device-id>
//
// create prints the pairing URI on stdout (last line) and the new device
// id on stderr. The socket path comes from JIJM_LOCAL_SOCKET or the
// desktop app-support directory's host.local.json.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"jijm/internal/remote"
)

func socketPath() (string, error) {
	if p := os.Getenv("JIJM_LOCAL_SOCKET"); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(home, "Library", "Application Support", "jijm", "host.local.json"))
	if err != nil {
		return "", err
	}
	var ep struct {
		Socket string `json:"socket"`
	}
	if err := json.Unmarshal(raw, &ep); err != nil {
		return "", err
	}
	return ep.Socket, nil
}

func call(req remote.LocalMobileRequest) (remote.LocalMobileResult, error) {
	sock, err := socketPath()
	if err != nil {
		return remote.LocalMobileResult{}, err
	}
	transport := remote.NewLocalTransport(sock)
	defer transport.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := transport.OpenClient(ctx, remote.ClientConfig{DeviceID: "sim-perf", DeviceName: "sim-perf"})
	if err != nil {
		return remote.LocalMobileResult{}, err
	}
	defer client.Close()
	var out remote.LocalMobileResult
	if err := client.Call(ctx, remote.LocalMobileMethod, req, &out); err != nil {
		return remote.LocalMobileResult{}, err
	}
	return out, nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: sim-pair create <name> | remove <device-id>")
		os.Exit(2)
	}
	var req remote.LocalMobileRequest
	switch os.Args[1] {
	case "create":
		req = remote.LocalMobileRequest{Action: "pair", Name: os.Args[2]}
	case "remove":
		req = remote.LocalMobileRequest{Action: "remove", DeviceID: os.Args[2]}
	default:
		fmt.Fprintln(os.Stderr, "usage: sim-pair create <name> | remove <device-id>")
		os.Exit(2)
	}
	out, err := call(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sim-pair:", err)
		os.Exit(1)
	}
	if out.Error != "" {
		fmt.Fprintln(os.Stderr, "sim-pair: host error:", out.Error)
		os.Exit(1)
	}
	if os.Args[1] == "create" {
		fmt.Fprintln(os.Stderr, "device_id:", out.DeviceID)
		fmt.Println(out.URI)
	} else {
		fmt.Fprintln(os.Stderr, "removed:", os.Args[2])
	}
}
