package main

import (
	"strings"

	"rsc.io/qr"
)

func crlf(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

// qrText рисует QR-код символами: в одной строке два ряда точек.
func qrText(s string) string {
	c, err := qr.Encode(s, qr.L)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for y := -2; y < c.Size+2; y += 2 {
		for x := -2; x < c.Size+2; x++ {
			// На тёмном фоне консоли светлые точки рисуем, тёмные оставляем пустыми.
			b.WriteString([]string{"█", "▄", "▀", " "}[btoi(c.Black(x, y))+2*btoi(c.Black(x, y+1))])
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
