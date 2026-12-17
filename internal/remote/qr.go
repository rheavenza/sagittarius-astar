package remote

import (
	"strings"

	"rsc.io/qr"
)

// QR renders text as a QR code with half blocks (two modules per line),
// black on white with a 2-module quiet zone, using explicit ANSI colors so
// it scans on dark and light terminals alike. width is its width in
// columns.
func QR(text string) (lines []string, width int, err error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil, 0, err
	}
	const quiet = 2
	n := code.Size + 2*quiet
	dark := func(x, y int) bool {
		x, y = x-quiet, y-quiet
		return x >= 0 && y >= 0 && x < code.Size && y < code.Size && code.Black(x, y)
	}
	const (
		black = "\x1b[38;5;16m"
		white = "\x1b[38;5;231m"
		bgB   = "\x1b[48;5;16m"
		bgW   = "\x1b[48;5;231m"
		reset = "\x1b[0m"
	)
	for y := 0; y < n; y += 2 {
		var b strings.Builder
		for x := 0; x < n; x++ {
			top, bottom := dark(x, y), y+1 < n && dark(x, y+1)
			fg, bg := white, bgW
			if top {
				fg = black
			}
			if bottom {
				bg = bgB
			}
			b.WriteString(fg + bg + "▀")
		}
		b.WriteString(reset)
		lines = append(lines, b.String())
	}
	return lines, n, nil
}
