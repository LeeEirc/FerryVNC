package desktop

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestShiftKeysyms(t *testing.T) {
	shift := core.Modifiers{Shift: true}
	for _, pair := range []string{
		"aA", "zZ", "éÉ", "1!", "2@", "3#", "4$", "5%", "6^", "7&", "8*", "9(", "0)",
		"`~", "-_", "=+", "[{", "]}", "\\|", ";:", "'\"", ",<", ".>", "/?",
	} {
		chars := []rune(pair)
		e := core.KeyEvent{Key: string(chars[0])}
		if got := keysym(e); got != uint32(chars[0]) {
			t.Errorf("unshifted %q = %q", e.Key, rune(got))
		}
		e.Modifiers = shift
		if got := keysym(e); got != uint32(chars[1]) {
			t.Errorf("Shift+%q = %q, want %q", e.Key, rune(got), chars[1])
		}
	}
	for _, tc := range []struct {
		key, code string
		want      uint32
	}{
		{"z", "KeyY", 'Z'}, {"я", "KeyZ", 0x01000000 | 'Я'},
		{"1", "Numpad1", '1'}, {".", "NumpadDecimal", '.'},
		{"shift", "ShiftRight", 0xffe2}, {"", "ShiftLeft", 0xffe1}, {"", "Tab", 0xff09},
		{"left", "ArrowLeft", 0xff51}, {"f1", "F1", 0xffbe},
	} {
		if got := keysym(core.KeyEvent{Key: tc.key, Code: tc.code, Modifiers: shift}); got != tc.want {
			t.Errorf("Shift+%s = %#x, want %#x", tc.code, got, tc.want)
		}
	}
}

func TestShiftRepeatAndBlur(t *testing.T) {
	var events []int
	c := controls{focused: true, key: func(sym uint32, down bool) {
		v := int(sym)
		if !down {
			v = -v
		}
		events = append(events, v)
	}}
	shift := core.KeyEvent{Key: "shift", Code: "ShiftRight", Modifiers: core.Modifiers{Shift: true}}
	a := core.KeyEvent{Key: "a", Code: "KeyA", Modifiers: shift.Modifiers}
	c.onKey(shift, true)
	c.onKey(a, true)
	a.Repeat = true
	c.onKey(a, true)
	shift.Modifiers.Shift = false
	c.onKey(shift, false)
	a.Modifiers.Shift = false
	c.onKey(a, true)
	c.release()
	c.focused = true
	if c.onKey(a, false) {
		t.Fatal("late release after focus change")
	}
	if want := []int{0xffe2, 'A', 'A', -0xffe2, -'A', 'a', -'a'}; !slices.Equal(events, want) {
		t.Fatalf("press and release events %v, want %v", events, want)
	}
}

func TestLayoutPressAndShortcut(t *testing.T) {
	var events []int
	key := core.KeyEvent{Key: "2", Code: "Digit2", Modifiers: core.Modifiers{Shift: true}}
	c := controls{focused: true, layout: func(e core.KeyEvent) rune {
		if e != key || e.Modifiers.Control || !e.Modifiers.Shift {
			t.Fatalf("unexpected layout lookup for %+v", e)
		}
		return '"'
	}, key: func(sym uint32, down bool) {
		if down {
			events = append(events, int(sym))
		} else {
			events = append(events, -int(sym))
		}
	}}
	c.onKey(key, true)
	// A layout switch and a modifier release must not change the key-up.
	key.Key, key.Modifiers = "é", core.Modifiers{}
	c.onKey(key, false)
	if want := []int{shiftLeft, '"', -shiftLeft, -'"'}; !slices.Equal(events, want) {
		t.Fatalf("layout changed during press: %v", events)
	}
	events = nil
	ctrl := core.KeyEvent{Key: "ctrl", Code: "ControlRight", Modifiers: core.Modifiers{Control: true}}
	letter := core.KeyEvent{Key: "c", Code: "KeyC", Modifiers: ctrl.Modifiers}
	c.onKey(ctrl, true)
	c.onKey(letter, true)
	c.release()
	c.release()
	c.focused = true
	if c.onKey(letter, false) || c.onKey(ctrl, false) {
		t.Fatal("a late release was delivered after refocus")
	}
	if want := []int{ctrlLeft + 1, 'c', -'c', -(ctrlLeft + 1)}; !slices.Equal(events, want) {
		t.Fatalf("shortcut or focus release: %v", events)
	}
}

func TestShiftDesktopInput(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("assert exact event order in the simulated window")
	}
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	key := func(sym uint32, down byte) {
		t.Helper()
		p.Want(binary.BigEndian.AppendUint32([]byte{4, down, 0, 0}, sym))
	}
	// The canvas never saw the original Shift press or its matching release.
	a.KeyDown("shift")
	mods := core.Modifiers{Shift: true}
	a.MouseDownWith("id:canvas", core.MouseButtonLeft, mods)
	a.MouseUpWith("id:canvas", core.MouseButtonLeft, mods)
	key(0xffe1, 1)
	if b := p.ReadN(12); b[0] != 5 || b[1] != 1 || b[6] != 5 || b[7] != 0 {
		t.Fatalf("shift-click: %x", b)
	}
	key(0xffe1, 0)
	a.Key("1")
	a.KeyUp("shift")
	key(0xffe1, 1)
	key('!', 1)
	key('!', 0)
	key(0xffe1, 0)
	// Explicit Shift press, then Shift released first, without a physical code.
	a.KeyDown("shift")
	a.KeyDown("a")
	a.KeyUp("shift")
	a.KeyUp("a")
	key(0xffe1, 1)
	key('A', 1)
	key(0xffe1, 0)
	key('A', 0)
	a.Key("a")
	key('a', 1)
	key('a', 0)
	desktopFrame(p)
}
