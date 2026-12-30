package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// extractWindowsUpdateZip extracts jijm-host.exe (required) and jijm-wincast.exe
// (optional) from a verified Windows release zip into destDir, rejecting path
// traversal entries.
func extractWindowsUpdateZip(zipPath, destDir string) (hostPath, wincastPath string, err error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", "", fmt.Errorf("opening update zip: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		if strings.Contains(f.Name, "..") {
			continue
		}
		var targetName string
		switch base {
		case "jijm-host.exe":
			targetName = "jijm-host.exe"
		case "jijm-wincast.exe":
			targetName = "jijm-wincast.exe"
		default:
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", "", fmt.Errorf("reading %s from zip: %w", f.Name, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, 256<<20))
		_ = rc.Close()
		if readErr != nil {
			return "", "", fmt.Errorf("extracting %s from zip: %w", f.Name, readErr)
		}
		outPath := filepath.Join(destDir, targetName)
		if err := os.WriteFile(outPath, data, 0o755); err != nil {
			return "", "", fmt.Errorf("writing %s: %w", outPath, err)
		}
		if targetName == "jijm-host.exe" {
			hostPath = outPath
		} else {
			wincastPath = outPath
		}
	}
	if hostPath == "" {
		return "", "", fmt.Errorf("update zip %s did not contain jijm-host.exe", filepath.Base(zipPath))
	}
	return hostPath, wincastPath, nil
}

// installWindowsZipAsset performs an atomic Windows binary swap:
//  1. Extracts jijm-host.exe (+ jijm-wincast.exe if present) from the verified zip.
//  2. Stops the Task Scheduler task (if running).
//  3. Renames the active .exe to .exe.old (legal on Windows even while running)
//     and places the new binary at the canonical path; rolls back on error.
//  4. Starts the Task Scheduler task.
func installWindowsZipAsset(env *updateEnv, bin, zipPath, release, sum string) error {
	stageDir, err := os.MkdirTemp(filepath.Dir(bin), ".jijm-update-stage-")
	if err != nil {
		return fmt.Errorf("creating staging dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	newHost, newWincast, err := extractWindowsUpdateZip(zipPath, stageDir)
	if err != nil {
		return err
	}

	taskName := env.service
	if strings.TrimSpace(taskName) == "" {
		taskName = windowsTaskName
	}
	if out, err := env.run("schtasks", "/End", "/TN", taskName); err != nil {
		msg := strings.ToLower(out)
		if !strings.Contains(msg, "not running") && !strings.Contains(msg, "cannot find") {
			fmt.Fprintf(env.err, "jijm-host update: warning: stopping task %s returned: %v (%s)\n", taskName, err, strings.TrimSpace(out))
		}
	}

	hostBackup := bin + ".old"
	_ = os.Remove(hostBackup)
	if err := swapWindowsBinary(bin, newHost, hostBackup); err != nil {
		return err
	}

	if newWincast != "" {
		wincastTarget := filepath.Join(filepath.Dir(bin), "jijm-wincast.exe")
		wincastBackup := wincastTarget + ".old"
		_ = os.Remove(wincastBackup)
		if err := swapWindowsBinary(wincastTarget, newWincast, wincastBackup); err != nil {
			// Roll back jijm-host.exe as well.
			_ = os.Remove(bin)
			_ = os.Rename(hostBackup, bin)
			return fmt.Errorf("updating jijm-wincast.exe: %w", err)
		}
	}

	if out, err := env.run("schtasks", "/Run", "/TN", taskName); err != nil {
		return fmt.Errorf("starting task %s after update: %w (%s)", taskName, err, strings.TrimSpace(out))
	}
	fmt.Fprintf(env.out, "jijm-host updated: %s (version %s, sha256 %s)\n", bin, release, sum)
	fmt.Fprintf(env.out, "previous binary kept at %s\n", hostBackup)
	return nil
}

func swapWindowsBinary(target, staged, backup string) error {
	hadExisting := false
	if _, err := os.Stat(target); err == nil {
		hadExisting = true
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("renaming %s to %s: %w", target, backup, err)
		}
	}
	if err := os.Rename(staged, target); err != nil {
		if hadExisting {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("installing %s: %w", target, err)
	}
	return nil
}
