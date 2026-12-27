//go:build !windows

package desktop

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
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
		{"Semicolon", "\u06d6", "Ж", false, 0x01000000 | 'ж'},
		{"BracketLeft", "\u06e8", "Х", true, 0x01000000 | 'Х'},
		{"BracketRight", "\u06df", "Ъ", false, 0x01000000 | 'ъ'},
		{"Backquote", "\u06a3", "Ё", false, 0x01000000 | 'ё'},
		{"Quote", "", "Э", true, 0x01000000 | 'Э'},
		{"Minus", "/", "ß", true, '?'},
		{"Semicolon", ";", "ك", true, ':'},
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

func TestLinuxLayoutChangeKeepsDesktop(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated GTK key labels")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	// The simulated key event carries a raw X11 keysym. Change only the
	// window's GTK label to check that each press reads the current layout.
	a.SetEnvironment(core.Environment{OS: core.OSLinux, KeyCodeNames: map[string]string{"Semicolon": "\u06d6"}})
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:canvas", 3*time.Second)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.Focus("id:canvas")
	canvas := a.Find("id:canvas")
	pixels := canvas.Children[0].Image.Source.Pixels

	// GTK publishes its initial layout after mount. Simulate subsequent
	// switches without another frame or refocusing the canvas.
	for _, label := range []rune{'ж', 'ك', 'ж'} {
		a.SetWindowEnvironment("", func(env *core.Environment) {
			env.KeyCodeNames = map[string]string{"Digit2": "2", "Semicolon": string(label)}
		})
		next := a.Find("id:canvas")
		if next.ID != canvas.ID || len(next.Children) != 1 || next.Children[0].Image.Source.Pixels != pixels {
			t.Fatal("a keyboard layout update replaced the displayed desktop")
		}
		a.KeyCode("Semicolon")
		for _, down := range []byte{1, 0} {
			p.Want(binary.BigEndian.AppendUint32([]byte{4, down, 0, 0}, runeKeysym(label)))
		}
	}
}
