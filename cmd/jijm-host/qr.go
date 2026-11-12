package main

import (
	"strings"

	"github.com/skip2/go-qrcode"
)

// ANSI styles that force both module colors. A plain QR drawn with the
// terminal's default foreground/background is inverted on dark themes, so the
// renderer sets black and white itself.
const (
	ansiBlack        = "\x1b[40m"    // black background
	ansiWhite        = "\x1b[47m"    // white background
	ansiBlackOnWhite = "\x1b[30;47m" // black foreground on white background
	ansiReset        = "\x1b[0m"
)

// terminalQR renders payload as a QR code for a terminal. Each character packs
// two module rows with half blocks, so modules stay square and a long pairing
// URI fits in roughly 160 columns. go-qrcode's bitmap includes the required
// 4-module quiet zone.
func terminalQR(payload string) (string, error) {
	code, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return "", err
	}
	return renderQR(code.Bitmap()), nil
}

// renderQR draws modules with explicit black and white ANSI colors. The last
// odd row is completed with white; QR symbols always have an odd number of
// rows and the final row is part of the quiet zone.
func renderQR(modules [][]bool) string {
	if len(modules) == 0 || len(modules[0]) == 0 {
		return ""
	}
	width := len(modules[0])
	var b strings.Builder
	for y := 0; y < len(modules); y += 2 {
		top := modules[y]
		for x := 0; x < width; x++ {
			topBlack := top[x]
			bottomBlack := false
			if y+1 < len(modules) {
				bottomBlack = modules[y+1][x]
			}
			switch {
			case !topBlack && !bottomBlack:
				b.WriteString(ansiWhite)
				b.WriteByte(' ')
			case topBlack && bottomBlack:
				b.WriteString(ansiBlack)
				b.WriteByte(' ')
			case topBlack && !bottomBlack:
				b.WriteString(ansiBlackOnWhite)
				b.WriteString("▀")
			default:
				b.WriteString(ansiBlackOnWhite)
				b.WriteString("▄")
			}
		}
		b.WriteString(ansiReset)
		b.WriteByte('\n')
	}
	return b.String()
}
