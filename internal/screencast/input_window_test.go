package screencast

import "testing"

func TestShowWindowInputValidation(t *testing.T) {
	if err := (Input{Action: "show_window", WindowID: 42}).validate(); err != nil {
		t.Fatalf("valid show_window rejected: %v", err)
	}
	if err := (Input{Action: "show_window"}).validate(); err == nil {
		t.Fatal("show_window without a window ID was accepted")
	}
}

func TestOpenAppInputValidation(t *testing.T) {
	if err := (Input{Action: "open_app", BundleID: "com.tencent.xinWeChat"}).validate(); err != nil {
		t.Fatalf("valid open_app rejected: %v", err)
	}
	if err := (Input{Action: "open_app"}).validate(); err == nil {
		t.Fatal("open_app without bundle ID was accepted")
	}
}
