//go:build !darwin

package main

import "context"

func startBundledHost(context.Context, string) error { return nil }
