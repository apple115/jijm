//go:build darwin

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strings"
)

const screenUnlockKeychainService = "dev.jijm.host.screen-unlock"

func screenUnlockKeychainAccount() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	return "default"
}

func loadSavedUnlockPassword() (string, error) {
	account := screenUnlockKeychainAccount()
	cmd := exec.Command("/usr/bin/security", "find-generic-password",
		"-a", account, "-s", screenUnlockKeychainService, "-w")
	cmd.Stderr = io.Discard
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return "", nil
		}
		return "", errors.New("keychain lookup failed")
	}
	password := strings.TrimSuffix(stdout.String(), "\n")
	password = strings.TrimSuffix(password, "\r")
	return password, nil
}

func saveUnlockPassword(password string) error {
	if password == "" || strings.ContainsAny(password, "\r\n") {
		return errors.New("unsupported Mac unlock password")
	}
	account := screenUnlockKeychainAccount()
	cmd := exec.Command("/usr/bin/security", "add-generic-password",
		"-U", "-A", "-a", account, "-s", screenUnlockKeychainService, "-w")
	// With -w last, security reads the password twice from stdin instead of
	// exposing it in the process arguments.
	cmd.Stdin = strings.NewReader(password + "\n" + password + "\n")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return errors.New("keychain update failed")
	}
	return nil
}

func deleteUnlockPassword() error {
	account := screenUnlockKeychainAccount()
	cmd := exec.Command("/usr/bin/security", "delete-generic-password",
		"-a", account, "-s", screenUnlockKeychainService)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return nil
		}
		return errors.New("keychain delete failed")
	}
	return nil
}
