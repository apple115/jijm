package app

import "testing"

func TestPreferredScreenCastCodec(t *testing.T) {
	tests := []struct {
		name       string
		hostKind   string
		advertised []string
		want       string
	}{
		{name: "mac default", hostKind: "mac", advertised: nil, want: "h264"},
		{name: "mac advertising hevc", hostKind: "mac", advertised: []string{"h264", "hevc"}, want: "hevc"},
		{name: "windows defaults to hevc", hostKind: "windows", advertised: nil, want: "hevc"},
		{name: "windows with advertised hevc", hostKind: "windows", advertised: []string{"hevc", "h264"}, want: "hevc"},
		{name: "linux default", hostKind: "linux", advertised: nil, want: "h264"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := preferredScreenCastCodec(tc.hostKind, tc.advertised); got != tc.want {
				t.Fatalf("preferredScreenCastCodec(%q, %v) = %q, want %q", tc.hostKind, tc.advertised, got, tc.want)
			}
		})
	}
}
