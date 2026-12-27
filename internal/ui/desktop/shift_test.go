package desktop

import (
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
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
	clock := core.NewManualClock(time.Time{})
	c := controls{focused: true, after: clock.AfterFunc, key: func(sym uint32, down bool) {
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

func TestNativeModifierRelease(t *testing.T) {
	// Window deactivation can deliver the same physical key-ups in any
	// order. The shortcut has to end before either modifier does.
	for _, order := range []string{"sca", "cas", "asc", "csa", "sac", "acs"} {
		t.Run(order, func(t *testing.T) {
			clock := core.NewManualClock(time.Time{})
			var ups []uint32
			c := controls{focused: true, after: clock.AfterFunc, key: func(sym uint32, down bool) {
				if !down {
					ups = append(ups, sym)
				}
			}}
			keys := map[rune]core.KeyEvent{
				'c': {Key: "ctrl", Code: "ControlRight", Modifiers: core.Modifiers{Control: true}},
				's': {Key: "shift", Code: "ShiftLeft", Modifiers: core.Modifiers{Control: true, Shift: true}},
				'a': {Key: "a", Code: "KeyA", Modifiers: core.Modifiers{Control: true, Shift: true}},
			}
			for _, k := range "csa" {
				c.onKey(keys[k], true)
			}
			for _, k := range order {
				e := keys[k]
				e.Modifiers = core.Modifiers{}
				c.onKey(e, false)
			}
			if len(ups) != 3 || ups[0] != 'A' || !slices.Contains(ups, ctrlLeft+1) || !slices.Contains(ups, shiftLeft) {
				t.Fatalf("out-of-order shortcut releases: %x", ups)
			}
			c.release()
			clock.Advance(time.Second)
			if len(ups) != 3 {
				t.Fatal("duplicate release after cleanup")
			}
		})
	}
}

func TestModifierReleaseDuringDrag(t *testing.T) {
	for _, mode := range []string{"native", "drop", "timeout", "cleanup"} {
		t.Run(mode, func(t *testing.T) {
			clock := core.NewManualClock(time.Time{})
			var events []string
			c := controls{focused: true, after: clock.AfterFunc, buttons: 1,
				geometry: func() display.Geometry { return display.Geometry{} },
				pointer:  func(x, y int, mask byte) { events = append(events, "drop") },
				key: func(sym uint32, down bool) {
					if !down {
						events = append(events, "ctrl")
					}
				},
			}
			ctrl := core.KeyEvent{Key: "ctrl", Code: "ControlLeft", Modifiers: core.Modifiers{Control: true}}
			c.onKey(ctrl, true)
			ctrl.Modifiers = core.Modifiers{}
			c.onKey(ctrl, false)
			up := core.MouseButtonEvent{Button: core.MouseButtonLeft}
			want := []string{"drop", "ctrl"}
			switch mode {
			case "timeout":
				clock.Advance(10 * time.Millisecond)
				if !slices.Equal(events, []string{"ctrl"}) {
					t.Fatal("modifier remained down during a long drag")
				}
				fallthrough
			case "drop":
				up.Clicks = 1
				want = []string{"ctrl", "drop"}
			case "cleanup":
				c.release()
			}
			c.mouse(up, false)
			clock.Advance(time.Second)
			if !slices.Equal(events, want) {
				t.Fatalf("got %v, want %v", events, want)
			}
		})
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

func TestPhysicalModifierReleaseOnDesktop(t *testing.T) {
	a, p := mockDesktop(t)
	desktopFrame(p)
	waitForPeerFrame(a)
	a.Focus("id:canvas")
	key := func(sym uint32, down byte) {
		t.Helper()
		// Native focus can move the pointer over the canvas.
		header := p.ReadN(2)
		for header[0] == 5 && header[1] == 0 {
			p.ReadN(4)
			header = p.ReadN(2)
		}
		if header[0] != 4 || header[1] != down {
			t.Fatalf("expected key %#x down=%d, got header %x", sym, down, header)
		}
		p.Want(binary.BigEndian.AppendUint32([]byte{0, 0}, sym))
	}
	// The user releases Shift but continues to hold the arrow. No new
	// event should be needed for the server to receive Shift-up.
	a.KeyCodeDown("ShiftLeft")
	a.KeyCodeDown("ArrowLeft")
	key(shiftLeft, 1)
	key(0xff51, 1)
	a.KeyCodeUp("ShiftLeft")
	a.Advance(20 * time.Millisecond)
	key(shiftLeft, 0)
	a.KeyCodeUp("ArrowLeft")
	key(0xff51, 0)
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
