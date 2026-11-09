package main

import (
	"bytes"
	"errors"
	"image/jpeg"
	"strings"
	"testing"

	"jijm/internal/remote"
)

// newJPEGFixtureComputer forces the fallback so the test runs without
// VideoToolbox and covers the same path a Mac without an encoder takes.
func newJPEGFixtureComputer(t *testing.T) *fixtureComputer {
	t.Helper()
	t.Setenv("JIJM_FIXTURE_JPEG", "1")
	c := newFixtureComputer()
	t.Cleanup(c.close)
	return c
}

func TestFixtureComputerStreamsDirtyPictures(t *testing.T) {
	c := newJPEGFixtureComputer(t)

	windows, err := c.ComputerWindows()
	if err != nil {
		t.Fatal(err)
	}
	if len(windows.Windows) != 2 || windows.Mirrored != nil {
		t.Fatalf("windows = %+v", windows)
	}
	if !windows.Permissions.ScreenCapture || !windows.Permissions.Accessibility {
		t.Fatalf("permissions = %+v", windows.Permissions)
	}
	if _, err := c.ComputerWatch(99, "auto"); !errors.Is(err, remote.ErrUnknownWindow) {
		t.Fatalf("unknown window error = %v", err)
	}

	state, err := c.ComputerWatch(fixtureComputerWindowA, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Mirrored || state.Window == nil || state.Window.ID != fixtureComputerWindowA {
		t.Fatalf("state = %+v", state)
	}
	if !strings.Contains(state.Status, "正在镜像") || !strings.Contains(state.Status, "画面降级：JPEG") {
		t.Fatalf("status = %q", state.Status)
	}

	first, ok := c.ComputerFrame()
	if !ok {
		t.Fatal("watch produced no first frame")
	}
	if first.Seq != 1 || first.MediaType != remote.ComputerMediaJPEG || first.Keyframe {
		t.Fatalf("first frame = %+v", first)
	}
	if first.Width != fixtureComputerWidth || first.Height != fixtureComputerHeight {
		t.Fatalf("first frame = %dx%d", first.Width, first.Height)
	}
	if _, err := jpeg.Decode(bytes.NewReader(first.Data)); err != nil {
		t.Fatalf("first frame is not JPEG: %v", err)
	}
	// A still picture is not re-encoded until something changes.
	if _, ok := c.ComputerFrame(); ok {
		t.Fatal("an unchanged picture was encoded twice")
	}

	if err := c.ComputerClick(0.5, 0.25, "left", 1); err != nil {
		t.Fatal(err)
	}
	state = c.ComputerState()
	if !strings.Contains(state.Status, "已点击 0.500, 0.250") {
		t.Fatalf("click status = %q", state.Status)
	}
	second, ok := c.ComputerFrame()
	if !ok || second.Seq != 2 {
		t.Fatalf("click frame = %+v ok=%v", second, ok)
	}
	if bytes.Equal(second.Data, first.Data) {
		t.Fatal("the click did not change the picture")
	}
	if err := c.ComputerKeys([]string{"enter"}); err != nil {
		t.Fatal(err)
	}
	if status := c.ComputerState().Status; !strings.Contains(status, "按键 enter") {
		t.Fatalf("keys status = %q", status)
	}
	if _, ok := c.ComputerFrame(); !ok {
		t.Fatal("keys did not produce a frame")
	}
	if err := c.ComputerType("你好", true); err != nil {
		t.Fatal(err)
	}
	if status := c.ComputerState().Status; !strings.Contains(status, "输入 2 字") {
		t.Fatalf("type status = %q", status)
	}

	c.ComputerUnwatch()
	if _, ok := c.ComputerFrame(); ok {
		t.Fatal("unwatch still produced frames")
	}
	if state := c.ComputerState(); state.Mirrored || state.Status != "没有镜像窗口" {
		t.Fatalf("state after unwatch = %+v", state)
	}
	if err := c.ComputerClick(0.5, 0.5, "left", 1); !errors.Is(err, remote.ErrNoWindow) {
		t.Fatalf("click after unwatch = %v", err)
	}
}

func TestFixtureComputerProfilesScaleThePicture(t *testing.T) {
	c := newJPEGFixtureComputer(t)

	if _, err := c.ComputerWatch(fixtureComputerWindowA, "saver"); err != nil {
		t.Fatal(err)
	}
	frame, ok := c.ComputerFrame()
	if !ok {
		t.Fatal("no saver frame")
	}
	if frame.Width != 720 || frame.Height != 480 {
		t.Fatalf("saver frame = %dx%d, want 720x480", frame.Width, frame.Height)
	}

	// A new watch is a new dirty picture even when nothing else changed.
	if _, err := c.ComputerWatch(fixtureComputerWindowA, "sharp"); err != nil {
		t.Fatal(err)
	}
	frame, ok = c.ComputerFrame()
	if !ok {
		t.Fatal("no sharp frame")
	}
	if frame.Width != fixtureComputerWidth || frame.Height != fixtureComputerHeight {
		t.Fatalf("sharp frame = %dx%d, want no upscale", frame.Width, frame.Height)
	}
	if frame.Seq != 2 {
		t.Fatalf("seq = %d, want 2", frame.Seq)
	}
}
