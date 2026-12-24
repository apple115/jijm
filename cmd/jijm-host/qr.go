package main

import (
	"strings"

	"github.com/skip2/go-qrcode"
)

const (
	ansiBlack        = "\x1b[40m"
	ansiWhite        = "\x1b[47m"
	ansiBlackOnWhite = "\x1b[30;47m"
	ansiReset        = "\x1b[0m"
)

func terminalQR(payload string) (string, error) {
	code, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return "", err
	}
	return renderQR(code.Bitmap()), nil
}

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
