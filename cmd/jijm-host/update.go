package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/wslbridge"
)

var version = "dev"

const (
	defaultHostReleaseBase = "https://github.com/apple115/jijm-releases/releases/download/host-latest"
	defaultHostBin         = "/usr/local/bin/jijm-host"
	defaultHostService     = "jijm-host"
	hostManifestName       = "jijm-host-manifest.json"
	updateActiveAttempts   = 10
	updateActiveInterval   = time.Second
)

type hostAsset struct {
	Name         string `json:"name"`
	SHA256       string `json:"sha256"`
	BinarySHA256 string `json:"binary_sha256,omitempty"`
	Size         int64  `json:"size"`
	URL          string `json:"url"`
}

type hostManifest struct {
	App           string               `json:"app"`
	Version       string               `json:"version"`
	Architectures map[string]hostAsset `json:"architectures"`
}

type updateEnv struct {
	httpClient *http.Client
	run        func(name string, args ...string) (string, error)
	sleep      func(time.Duration)
	now        func() time.Time
	getuid     func() int
	isElevated func() bool
	out        io.Writer
	err        io.Writer
	base       string
	bin        string
	service    string
	osName     string
	arch       string
}

func newUpdateEnv(stdout, stderr io.Writer) *updateEnv {
	return &updateEnv{
		httpClient: &http.Client{Timeout: 2 * time.Minute},
		run:        runCommand,
		sleep:      time.Sleep,
		now:        time.Now,
		getuid:     os.Getuid,
		isElevated: wslbridge.IsElevated,
		out:        stdout,
		err:        stderr,
		base:       strings.TrimRight(envOrDefault("JIJM_HOST_RELEASE_BASE", defaultHostReleaseBase), "/"),
		bin:        os.Getenv("JIJM_HOST_BIN"),
		service:    envOrDefault("JIJM_HOST_SERVICE", defaultHostService),
		osName:     runtime.GOOS,
		arch:       runtime.GOARCH,
	}
}

func versionCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("version", stderr, &common)
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}
	fmt.Fprintf(stdout, "jijm-host %s\n", version)
	return 0
}

func updateCommand(args []string, stdout, stderr io.Writer) int {
	var common commonFlags
	fs := newFlagSet("update", stderr, &common)
	check := fs.Bool("check", false, "report whether an update is available without installing it")
	if code, ok := parseCommon(fs, args, &common, stderr); !ok {
		return code
	}
	return runUpdate(newUpdateEnv(stdout, stderr), *check)
}

func runUpdate(env *updateEnv, checkOnly bool) int {
	if !checkOnly {
		if env.isWindows() {
			if env.isElevated != nil && !env.isElevated() {
				fmt.Fprintf(env.err, "jijm-host update: Administrator privileges are required to replace the binary and restart the %s Task Scheduler task; run from an elevated PowerShell\n", env.service)
				return 1
			}
		} else if env.getuid() != 0 {
			fmt.Fprintf(env.err, "jijm-host update: root is required to replace the installed binary and control the %s service; run: sudo jijm-host update\n", env.service)
			return 1
		}
	}
	available, err := updateHost(env, checkOnly)
	if err != nil {
		fmt.Fprintf(env.err, "jijm-host update: %v\n", err)
		return 1
	}
	if checkOnly && available {
		return 1
	}
	return 0
}

func (e *updateEnv) isWindows() bool {
	return strings.EqualFold(strings.TrimSpace(e.osName), "windows")
}

func (e *updateEnv) manifestAsset(m hostManifest) (hostAsset, bool) {
	if e.isWindows() {
		if a, ok := m.Architectures["windows-"+e.arch]; ok {
			return a, true
		}
	}
	a, ok := m.Architectures[e.arch]
	return a, ok
}

func updateHost(env *updateEnv, checkOnly bool) (bool, error) {
	manifest, err := fetchHostManifest(env)
	if err != nil {
		return false, err
	}
	asset, ok := env.manifestAsset(manifest)
	if !ok {
		key := env.arch
		if env.isWindows() {
			key = "windows-" + env.arch
		}
		return false, fmt.Errorf("the manifest has no %s build", key)
	}
	bin := resolveBin(env)
	installed, err := fileDigest(bin)
	if err != nil {
		return false, fmt.Errorf("reading the installed binary: %w", err)
	}
	compareSum := asset.SHA256
	if asset.BinarySHA256 != "" {
		compareSum = asset.BinarySHA256
	}
	if strings.EqualFold(installed, compareSum) {
		fmt.Fprintf(env.out, "jijm-host is up to date (version %s, sha256 %s)\n", manifest.Version, installed)
		return false, nil
	}
	if checkOnly {
		fmt.Fprintf(env.out, "update available: installed sha256 %s, published %s (version %s)\n", installed, compareSum, manifest.Version)
		return true, nil
	}

	dir, err := os.MkdirTemp("", "jijm-host-update-")
	if err != nil {
		return false, fmt.Errorf("creating a download directory: %w", err)
	}
	defer os.RemoveAll(dir)
	url := asset.URL
	if url == "" {
		url = env.base + "/" + asset.Name
	}
	download := filepath.Join(dir, asset.Name)
	if err := downloadAsset(env, url, download); err != nil {
		return false, err
	}
	if err := verifyAsset(download, asset); err != nil {
		return false, err
	}
	if env.isWindows() && strings.HasSuffix(strings.ToLower(asset.Name), ".zip") {
		if err := installWindowsZipAsset(env, bin, download, manifest.Version, asset.SHA256); err != nil {
			return false, err
		}
		return false, nil
	}
	if err := installAsset(env, bin, download, manifest.Version, asset.SHA256); err != nil {
		return false, err
	}
	return false, nil
}

func installAsset(env *updateEnv, bin, download, release, sum string) error {
	info, err := os.Stat(bin)
	if err != nil {
		return fmt.Errorf("reading the installed binary: %w", err)
	}
	mode := info.Mode().Perm()
	backup := bin + ".pre-" + env.now().UTC().Format("20060102T150405Z")
	if _, err := os.Stat(backup); err == nil {
		backup = fmt.Sprintf("%s-%d", backup, os.Getpid())
	}
	if err := copyFile(bin, backup, mode); err != nil {
		return fmt.Errorf("backing up the installed binary: %w", err)
	}
	if out, err := env.run("systemctl", "stop", env.service); err != nil {
		return fmt.Errorf("stopping %s: %w: %s", env.service, err, strings.TrimSpace(out))
	}
	if err := copyFile(download, bin, mode); err != nil {
		return rollback(env, bin, backup, mode, fmt.Errorf("replacing the binary: %w", err))
	}
	if out, err := env.run("systemctl", "start", env.service); err != nil {
		return rollback(env, bin, backup, mode, fmt.Errorf("starting %s: %w: %s", env.service, err, strings.TrimSpace(out)))
	}
	if err := awaitActive(env); err != nil {
		return rollback(env, bin, backup, mode, err)
	}
	fmt.Fprintf(env.out, "jijm-host updated: %s (version %s, sha256 %s)\n", bin, release, sum)
	fmt.Fprintf(env.out, "previous binary kept at %s\n", backup)
	return nil
}

func awaitActive(env *updateEnv) error {
	state := ""
	for attempt := 0; attempt < updateActiveAttempts; attempt++ {
		if attempt > 0 {
			env.sleep(updateActiveInterval)
		}
		out, err := env.run("systemctl", "is-active", env.service)
		state = strings.TrimSpace(out)
		if err == nil && state == "active" {
			return nil
		}
	}
	return fmt.Errorf("%s did not become active (last state %q)", env.service, state)
}

func rollback(env *updateEnv, bin, backup string, mode os.FileMode, cause error) error {
	fmt.Fprintf(env.err, "jijm-host update: %v; rolling back to %s\n", cause, backup)
	if out, err := env.run("systemctl", "stop", env.service); err != nil {
		fmt.Fprintf(env.err, "jijm-host update: stopping %s: %v: %s\n", env.service, err, strings.TrimSpace(out))
	}
	if err := copyFile(backup, bin, mode); err != nil {
		fmt.Fprintf(env.err, "jijm-host update: restoring %s: %v\n", bin, err)
	}
	if out, err := env.run("systemctl", "start", env.service); err != nil {
		fmt.Fprintf(env.err, "jijm-host update: %s did not start after the rollback: %v: %s\n", env.service, err, strings.TrimSpace(out))
	} else {
		fmt.Fprintf(env.err, "jijm-host update: rolled back to %s; %s is running again\n", backup, env.service)
	}
	journal, _ := env.run("journalctl", "-u", env.service, "-n", "50", "--no-pager")
	if strings.TrimSpace(journal) != "" {
		fmt.Fprintln(env.err, journal)
	}
	return cause
}

func fetchHostManifest(env *updateEnv) (hostManifest, error) {
	var manifest hostManifest
	resp, err := env.httpClient.Get(env.base + "/" + hostManifestName)
	if err != nil {
		return manifest, fmt.Errorf("fetching the host manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return manifest, fmt.Errorf("fetching the host manifest: %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&manifest); err != nil {
		return manifest, fmt.Errorf("decoding the host manifest: %w", err)
	}
	if manifest.App != "jijm-host" {
		return manifest, fmt.Errorf("the published app is %q, not jijm-host", manifest.App)
	}
	return manifest, nil
}

func downloadAsset(env *updateEnv, url, path string) error {
	resp, err := env.httpClient.Get(url)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", url, resp.Status)
	}
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if _, err := io.Copy(file, resp.Body); err != nil {
		file.Close()
		os.Remove(path)
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	return nil
}

func verifyAsset(path string, asset hostAsset) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if asset.Size != 0 && info.Size() != asset.Size {
		return fmt.Errorf("size mismatch for %s: expected %d bytes, got %d", asset.Name, asset.Size, info.Size())
	}
	got, err := fileDigest(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, asset.SHA256) {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset.Name, asset.SHA256, got)
	}
	return nil
}

func fileDigest(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeFileAtomic(dst, data, mode)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	temp, err := os.CreateTemp(dir, "."+base+"-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		os.Remove(name)
		return err
	}
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		os.Remove(name)
		return err
	}
	if err := temp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func resolveBin(env *updateEnv) string {
	if env.bin != "" {
		return env.bin
	}
	if env.isWindows() {
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			return exe
		}
		if dir := core.HostInstallDir(); dir != "" {
			return filepath.Join(dir, "jijm-host.exe")
		}
		return "jijm-host.exe"
	}
	if out, err := env.run("systemctl", "show", "-p", "ExecStart", "--value", env.service); err == nil {
		if path := execStartPath(out); path != "" {
			return path
		}
	}
	return defaultHostBin
}

func execStartPath(out string) string {
	if path := fieldAfter(out, "path="); path != "" {
		return path
	}
	return fieldAfter(out, "argv[]=")
}

func fieldAfter(s, key string) string {
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	if j := strings.IndexAny(rest, " ;"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func runCommand(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}
