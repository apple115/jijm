package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/skip2/go-qrcode"
)

// decodeTerminalQR parses the ANSI half-block rendering back into modules so
// a test can prove the printed code encodes the intended payload.
func decodeTerminalQR(t *testing.T, text string) [][]bool {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	grid := make([][]bool, 0, len(lines)*2)
	for _, line := range lines {
		var top, bottom []bool
		var fgBlack, bgBlack, bgWhite bool
		for i := 0; i < len(line); {
			if line[i] == '\x1b' {
				end := strings.IndexByte(line[i:], 'm')
				if end < 0 {
					t.Fatalf("unterminated ANSI sequence in %q", line)
				}
				fgBlack, bgBlack, bgWhite = false, false, false
				for _, param := range strings.Split(line[i+2:i+end], ";") {
					switch param {
					case "0":
					case "30":
						fgBlack = true
					case "40":
						bgBlack = true
					case "47":
						bgWhite = true
					default:
						t.Fatalf("unexpected ANSI parameter %q in %q", param, line)
					}
				}
				i += end + 1
				continue
			}
			r, size := utf8.DecodeRuneInString(line[i:])
			i += size
			switch r {
			case ' ':
				if !bgBlack && !bgWhite {
					t.Fatalf("blank module without a black or white background in %q", line)
				}
				top = append(top, bgBlack)
				bottom = append(bottom, bgBlack)
			case '▀':
				if !fgBlack || !bgWhite {
					t.Fatalf("upper half block without black foreground on white in %q", line)
				}
				top = append(top, true)
				bottom = append(bottom, false)
			case '▄':
				if !fgBlack || !bgWhite {
					t.Fatalf("lower half block without black foreground on white in %q", line)
				}
				top = append(top, false)
				bottom = append(bottom, true)
			default:
				t.Fatalf("unexpected glyph %q in QR output", r)
			}
		}
		grid = append(grid, top, bottom)
	}
	return grid
}

func TestTerminalQREncodesPayloadExactly(t *testing.T) {
	payload := "jijm://pair?v=1&device_id=0f6c2c4e-6f6a-4a5e-9d0b-1c2d3e4f5a6b" +
		"&name=aVBob25l&port=47800&fp=" + strings.Repeat("ab", 32) +
		"&psk=" + strings.Repeat("A", 43) + "&host=192.168.1.20"

	rendered, err := terminalQR(payload)
	if err != nil {
		t.Fatalf("terminalQR: %v", err)
	}

	// Both module colors are forced so the code scans on light and dark
	// terminal themes instead of inheriting the theme's foreground.
	for _, want := range []string{"\x1b[40m", "\x1b[47m", "\x1b[30;47m"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("QR output does not force color %q", want)
		}
	}

	got := decodeTerminalQR(t, rendered)
	want, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		t.Fatalf("encode expected payload: %v", err)
	}
	modules := want.Bitmap()
	if len(modules)%2 != 0 {
		// The renderer packs two module rows per character; pad the odd last
		// row with the quiet zone's white.
		modules = append(modules, make([]bool, len(modules[0])))
	}
	if len(got) != len(modules) {
		t.Fatalf("decoded %d module rows, want %d", len(got), len(modules))
	}
	for y := range modules {
		if len(got[y]) != len(modules[y]) {
			t.Fatalf("row %d has %d modules, want %d", y, len(got[y]), len(modules[y]))
		}
		for x := range modules[y] {
			if got[y][x] != modules[y][x] {
				t.Fatalf("module (%d,%d) = %t, want %t", x, y, got[y][x], modules[y][x])
			}
		}
	}

	// The library bitmap carries the 4-module quiet zone; assert it survives
	// the rendering so a phone camera can lock onto the code.
	const quiet = 4
	width, height := len(got[0]), len(got)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			edge := x < quiet || x >= width-quiet || y < quiet || y >= height-quiet
			if edge && got[y][x] {
				t.Fatalf("quiet zone module (%d,%d) is black", x, y)
			}
		}
	}

	// One character per module keeps a long pairing URI inside a terminal.
	if width > 160 {
		t.Fatalf("QR is %d columns wide, want at most 160", width)
	}
}
