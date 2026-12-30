//go:build windows

package wslbridge

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

//go:embed assets/wsl-exec-linux-amd64.gz
var embeddedWSLExecGZ []byte

const createNoWindowFlag = 0x08000000

// EmbeddedWSLExecPayload decompresses and returns the embedded Linux WSL
// executor binary along with its 12-char SHA-256 content hash. When
// JIJM_WSL_AGENT_BIN is set, that local Linux ELF file is loaded instead.
func EmbeddedWSLExecPayload() (raw []byte, shortHash string, err error) {
	if override := strings.TrimSpace(os.Getenv("JIJM_WSL_AGENT_BIN")); override != "" {
		raw, err = os.ReadFile(override)
		if err != nil {
			return nil, "", fmt.Errorf("wslbridge: read JIJM_WSL_AGENT_BIN: %w", err)
		}
		if len(raw) == 0 {
			return nil, "", errors.New("wslbridge: JIJM_WSL_AGENT_BIN is empty")
		}
		sum := sha256.Sum256(raw)
		return raw, hex.EncodeToString(sum[:])[:12], nil
	}
	return decodeEmbeddedGZ(embeddedWSLExecGZ)
}

func decodeEmbeddedGZ(gz []byte) ([]byte, string, error) {
	if len(gz) == 0 {
		return nil, "", errors.New("wslbridge: embedded Linux WSL executor is empty (run scripts/build-wsl-exec.sh before building jijm-host.exe)")
	}
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, "", fmt.Errorf("wslbridge: invalid embedded wsl-exec gzip: %w", err)
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, "", fmt.Errorf("wslbridge: decompress embedded wsl-exec: %w", err)
	}
	if len(raw) == 0 {
		return nil, "", errors.New("wslbridge: decompressed embedded wsl-exec is empty")
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])[:12], nil
}

// wslExecCommand builds a wsl.exe invocation that runs the command directly
// with --exec, bypassing the distribution's default login shell (for example
// fish, which would try to interpret POSIX shell bootstrap scripts).
func wslExecCommand(ctx context.Context, distro string, args ...string) *exec.Cmd {
	wslArgs := append([]string{"-d", distro, "--exec"}, args...)
	cmd := exec.CommandContext(ctx, "wsl.exe", wslArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	return cmd
}

// EnsureDeployed deploys the embedded Linux executor into
// ~/.cache/jijm/wsl-exec-<hash> inside the given WSL distro if absent, and
// cleans up stale hash versions. Returns the POSIX path inside WSL.
func EnsureDeployed(ctx context.Context, distro string) (string, error) {
	raw, hash, err := EmbeddedWSLExecPayload()
	if err != nil {
		return "", err
	}
	binName := "wsl-exec-" + hash

	check := wslExecCommand(ctx, distro, "/bin/sh", "-c",
		`p="$HOME/.cache/jijm/$1"; [ -x "$p" ] && printf '%s' "$p"`, "_", binName)
	if out, err := check.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		return strings.TrimSpace(string(out)), nil
	}

	installScript := `
set -eu
dir="$HOME/.cache/jijm"
mkdir -p "$dir"
target="$dir/$1"
tmp="$target.tmp.$$"
cat > "$tmp"
chmod 0700 "$tmp"
mv -f "$tmp" "$target"
for old in "$dir"/wsl-exec-*; do
  case "$old" in
    "$target"|*.tmp.*) continue ;;
  esac
  rm -f "$old" 2>/dev/null || true
done
printf '%s' "$target"
`
	install := wslExecCommand(ctx, distro, "/bin/sh", "-c", installScript, "_", binName)
	install.Stdin = bytes.NewReader(raw)
	var stderr bytes.Buffer
	install.Stderr = &stderr
	out, err := install.Output()
	if err != nil {
		return "", fmt.Errorf("wslbridge: deploy wsl-exec to %s: %w (%s)", distro, err, strings.TrimSpace(stderr.String()))
	}
	remotePath := strings.TrimSpace(string(out))
	if remotePath == "" {
		return "", fmt.Errorf("wslbridge: deploy wsl-exec to %s returned empty path", distro)
	}
	return remotePath, nil
}
