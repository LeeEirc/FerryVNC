//go:build !windows

package desktop

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestLayoutLabels(t *testing.T) {
	for _, tc := range []struct {
		code, key, label string
		shift            bool
		want             uint32
	}{
		{"Digit2", "2", "2", true, '@'},
		{"Digit2", "2", "É", true, '2'},
		{"Digit2", "é", "é", true, '2'},
		{"Digit2", "é", "é", false, 'é'},
		{"Digit6", "§", "§", true, '6'},
		{"Digit8", "_", "_", true, '8'},
		{"Digit0", "à", "à", true, '0'},
		{"IntlBackslash", "<", "<", true, '>'},
		{"KeyY", "z", "Z", true, 'Z'},
		{"KeyZ", "\u06d1", "Я", false, 0x01000000 | 'я'},
		{"KeyZ", "\u06d1", "Я", true, 0x01000000 | 'Я'},
		{"Numpad2", "2", "É", true, '2'},
		{"KeyE", "é", "", true, 'É'},
	} {
		e := core.KeyEvent{Code: tc.code, Key: tc.key, Modifiers: core.Modifiers{Shift: tc.shift}}
		got := layoutKeysym(e, func(e core.KeyEvent) rune { return labeledRune(e, tc.label) })
		if got != tc.want {
			t.Errorf("%s %q (label %q, shift %t): %#x, want %#x", tc.code, tc.key, tc.label, tc.shift, got, tc.want)
		}
	}
}
