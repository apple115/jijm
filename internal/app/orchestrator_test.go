package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/claude"
)

func waitOptions(t *testing.T, started <-chan claude.Options) claude.Options {
	t.Helper()
	select {
	case opts := <-started:
		return opts
	case <-time.After(2 * time.Second):
		t.Fatal("the sidecar was never started")
		return claude.Options{}
	}
}

// The same gate at helper level: only a path that lives on this machine may
// be the sidecar cwd. A project whose HostID is this device is local, one
// bound to another paired host is not, and a legacy hc machine row is not.
func TestChatSidecarCwdOnlyUsesAPathOnThisDevice(t *testing.T) {
	const localID = "bbbbbbbbbbbbbbbb"
	for _, tc := range []struct {
		name    string
		project *Project
		want    string
	}{
		{"no project", nil, "/local/work"},
		{"local project", &Project{Path: "/local/app"}, "/local/app"},
		{"local machine name", &Project{Machine: "local", Path: "/local/app"}, "/local/app"},
		{"this device host id", &Project{HostID: localID, Path: "/local/app"}, "/local/app"},
		{"paired host", &Project{HostID: remoteHostTestID, Path: "/home/user/Work"}, "/local/work"},
		{"legacy hc machine", &Project{Machine: "box", Path: "/srv/app"}, "/local/work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatSidecarCwd("/local/work", tc.project, localID); got != tc.want {
				t.Fatalf("cwd %q, want %q", got, tc.want)
			}
		})
	}
}

// gatedOrch reports every Interrupt and blocks one until release.
type gatedOrch struct {
	started chan struct{}
	release chan struct{}
}

func (g *gatedOrch) Turn(context.Context, string, ...claude.Image) error { return nil }
func (g *gatedOrch) Interrupt(ctx context.Context) error {
	g.started <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return nil
}
func (g *gatedOrch) Close() error                  { return nil }
func (g *gatedOrch) Events() <-chan claude.Message { return nil }

// countingOrch reports interrupts and turns without blocking.
type countingOrch struct {
	interrupts chan struct{}
	turns      chan string
}

func (c *countingOrch) Turn(_ context.Context, text string, _ ...claude.Image) error {
	c.turns <- text
	return nil
}
func (c *countingOrch) Interrupt(context.Context) error {
	c.interrupts <- struct{}{}
	return nil
}
func (c *countingOrch) Close() error                  { return nil }
func (c *countingOrch) Events() <-chan claude.Message { return nil }

func waitTurn(t *testing.T, turns <-chan string, want string) {
	t.Helper()
	select {
	case got := <-turns:
		if got != want {
			t.Fatalf("turn %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("turn %q was never sent", want)
	}
}

// queuedFrame is one input-queue depth report from the sidecar.
func queuedFrame(n int) claude.Message {
	depth := n
	return claude.Message{Type: "queued", Queued: &depth}
}
