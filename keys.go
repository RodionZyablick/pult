package main

import (
	"fmt"
	"strings"
)

var vks = map[string]uint16{
	"backspace": 0x08, "tab": 0x09, "enter": 0x0D, "shift": 0x10, "ctrl": 0x11, "alt": 0x12,
	"pause": 0x13, "capslock": 0x14, "esc": 0x1B, "space": 0x20, "pageup": 0x21, "pagedown": 0x22,
	"end": 0x23, "home": 0x24, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"printscreen": 0x2C, "insert": 0x2D, "delete": 0x2E, "win": 0x5B, "menu": 0x5D,
	";": 0xBA, "=": 0xBB, ",": 0xBC, "-": 0xBD, ".": 0xBE, "/": 0xBF, "`": 0xC0,
	"[": 0xDB, "\\": 0xDC, "]": 0xDD, "'": 0xDE,
}

func init() {
	for c := 'a'; c <= 'z'; c++ {
		vks[string(c)] = uint16(c - 'a' + 'A')
	}
	for c := '0'; c <= '9'; c++ {
		vks[string(c)] = uint16(c)
	}
	for i := 1; i <= 12; i++ {
		vks[fmt.Sprintf("f%d", i)] = uint16(0x6F + i)
	}
}

// parseCombo разбирает "ctrl+shift+t" в коды клавиш.
func parseCombo(s string) ([]uint16, error) {
	var out []uint16
	for _, p := range strings.Split(strings.ToLower(s), "+") {
		vk, ok := vks[strings.TrimSpace(p)]
		if !ok {
			return nil, fmt.Errorf("неизвестная клавиша %q", p)
		}
		out = append(out, vk)
	}
	return out, nil
}

func pressCombo(in Input, keys []uint16) {
	for _, k := range keys {
		in.Key(k, true)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		in.Key(keys[i], false)
	}
}
