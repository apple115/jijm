//go:build windows

package wslbridge

import (
	"context"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

// ListDistros discovers installed WSL distributions, reading the Lxss registry
// first (fast, no process spawn) and falling back to `wsl.exe --list --quiet`.
func ListDistros(ctx context.Context) []DistroInfo {
	if distros := listDistrosRegistry(); len(distros) > 0 {
		return distros
	}
	cmd := exec.CommandContext(ctx, "wsl.exe", "--list", "--quiet")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return ParseWSLListOutput(out)
}

func listDistrosRegistry() []DistroInfo {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, registry.READ)
	if err != nil {
		return nil
	}
	defer k.Close()

	defaultGUID, _, _ := k.GetStringValue("DefaultDistribution")
	defaultGUID = strings.TrimSpace(defaultGUID)

	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var out []DistroInfo
	for _, guid := range names {
		sub, err := registry.OpenKey(k, guid, registry.READ)
		if err != nil {
			continue
		}
		name, _, nerr := sub.GetStringValue("DistributionName")
		_ = sub.Close()
		name = strings.TrimSpace(name)
		if nerr != nil || name == "" {
			continue
		}
		isDefault := defaultGUID != "" && strings.EqualFold(strings.TrimSpace(guid), defaultGUID)
		out = append(out, DistroInfo{Name: name, Default: isDefault})
	}
	// Put the default distro first for predictable UI ordering.
	for i := range out {
		if out[i].Default && i > 0 {
			out[0], out[i] = out[i], out[0]
			break
		}
	}
	return out
}
