//go:build !darwin

package main

import "errors"

func loadSavedUnlockPassword() (string, error) { return "", nil }

func saveUnlockPassword(string) error {
	return errors.New("Mac unlock password storage is unavailable")
}

func deleteUnlockPassword() error { return nil }
