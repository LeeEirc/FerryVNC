package desktop

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/nsgo-dev/nsgo/core"
)

const (
	shiftLeft = 0xffe1
	ctrlLeft  = 0xffe3
	altLeft   = 0xffe9
	metaLeft  = 0xffeb
)

var specialKeys = map[string]uint32{
	"backspace": 0xff08, "tab": 0xff09, "enter": 0xff0d, "return": 0xff0d, "escape": 0xff1b, "space": 0x20,
	"home": 0xff50, "left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54,
	"pageup": 0xff55, "pagedown": 0xff56, "end": 0xff57, "insert": 0xff63, "delete": 0xffff,
	"shift": shiftLeft, "ctrl": ctrlLeft, "alt": altLeft, "meta": metaLeft, "capslock": 0xffe5,
	"pause": 0xff13, "scrolllock": 0xff14, "printscreen": 0xff61, "contextmenu": 0xff67, "numlock": 0xff7f,
	"numpadenter": 0xff8d, "numpadmultiply": 0xffaa, "numpadadd": 0xffab,
	"numpadsubtract": 0xffad, "numpaddecimal": 0xffae, "numpaddivide": 0xffaf,
}

func keysym(e core.KeyEvent) uint32 {
	return layoutKeysym(e, nil)
}

func layoutKeysym(e core.KeyEvent, layout func(core.KeyEvent) rune) uint32 {
	k := strings.ToLower(e.Key)
	// GTK can report only the physical key for Shift+Tab and keypad keys.
	if k == "" {
		k = strings.ToLower(strings.TrimPrefix(e.Code, "Arrow"))
		switch e.Code {
		case "ShiftLeft", "ShiftRight":
			k = "shift"
		case "ControlLeft", "ControlRight":
			k = "ctrl"
		case "AltLeft", "AltRight":
			k = "alt"
		case "MetaLeft", "MetaRight":
			k = "meta"
		}
	}
	if sym, ok := specialKeys[k]; ok {
		if strings.HasSuffix(e.Code, "Right") && (k == "shift" || k == "ctrl" || k == "alt" || k == "meta") {
			sym++
		}
		return sym
	}
	if strings.HasPrefix(k, "f") {
		if n, err := strconv.Atoi(k[1:]); err == nil && n >= 1 && n <= 24 {
			return 0xffbd + uint32(n)
		}
	}
	// Only translate printable positions. Keep the logical key for shortcuts,
	// even if the current layout would type a different alphabet.
	m := e.Modifiers
	keypad := strings.HasPrefix(e.Code, "Numpad")
	if layout != nil && e.Code != "" && !keypad && !m.Control && !m.Alt && !m.Platform {
		if r := layout(e); r != 0 {
			return runeKeysym(r)
		}
	}
	if utf8.RuneCountInString(k) != 1 {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(k)
	if m.Shift && !keypad {
		// Fall back to the US pairs when the platform has no shifted text.
		const plain, shifted = "`1234567890-=[]\\;',./", "~!@#$%^&*()_+{}|:\"<>?"
		if i := strings.IndexRune(plain, r); i >= 0 {
			r = rune(shifted[i])
		} else {
			r = unicode.ToUpper(r)
		}
	}
	return runeKeysym(r)
}

func runeKeysym(r rune) uint32 {
	if r > 255 {
		return 0x01000000 | uint32(r)
	}
	return uint32(r)
}

type controls struct {
	ref      core.Ref
	key      func(uint32, bool)
	layout   func(core.KeyEvent) rune
	pointer  func(int, int, byte)
	geometry func() display.Geometry
	held     map[string]uint32 // physical key (or logical name) -> keysym sent on press
	after    func(time.Duration, func()) func() bool
	modUps   []uint32
	stopUps  func() bool
	implicit core.Modifiers
	buttons  byte
	residue  core.Point // sub-line touchpad movement
	x, y     int
	focused  bool
}

func modifierKey(sym uint32) bool {
	switch sym {
	case shiftLeft, shiftLeft + 1, ctrlLeft, ctrlLeft + 1, altLeft, altLeft + 1, metaLeft, metaLeft + 1:
		return true
	}
	return false
}

func (c *controls) gestureHeld() bool {
	if c.buttons != 0 {
		return true
	}
	for _, sym := range c.held {
		if !modifierKey(sym) {
			return true
		}
	}
	return false
}

func (c *controls) flushModifierUps() {
	if c.stopUps != nil {
		c.stopUps()
		c.stopUps = nil
	}
	for _, sym := range c.modUps {
		c.key(sym, false)
	}
	c.modUps = c.modUps[:0]
}

func (c *controls) release() {
	if c.buttons != 0 {
		c.buttons = 0
		c.pointer(c.x, c.y, 0)
	}
	// Finish shortcuts before lifting their modifiers on focus loss.
	for id, sym := range c.held {
		if modifierKey(sym) {
			continue
		}
		c.key(sym, false)
		delete(c.held, id)
	}
	c.flushModifierUps()
	for _, sym := range c.held {
		c.key(sym, false)
	}
	clear(c.held)
	c.syncModifiers(core.Modifiers{}, false)
	c.residue = core.Point{}
	c.focused = false
}

func (c *controls) blur() { c.release(); c.ref.Blur() }

// A modifier pressed before focus sends its release to the previous view.
// Borrow it for this gesture only, unless we saw a real press on either side.
func (c *controls) syncModifiers(m core.Modifiers, allowPress bool) {
	if len(c.modUps) != 0 && !c.gestureHeld() {
		c.flushModifierUps()
	}
	if !allowPress && len(c.held) == 0 && c.buttons == 0 {
		m = core.Modifiers{}
	}
	update := func(left uint32, active *bool, want bool) {
		if !allowPress && !*active {
			return
		}
		if want {
			for _, sym := range c.held {
				if sym == left || sym == left+1 {
					want = false
					break
				}
			}
		}
		if *active != want {
			*active = want
			c.key(left, want)
		}
	}
	update(shiftLeft, &c.implicit.Shift, m.Shift)
	update(ctrlLeft, &c.implicit.Control, m.Control)
	update(altLeft, &c.implicit.Alt, m.Alt)
	update(metaLeft, &c.implicit.Platform, m.Platform)
}

func (c *controls) onKey(e core.KeyEvent, down bool) bool {
	if !c.focused {
		return false
	}
	id := e.Code
	if id == "" {
		id = strings.ToLower(e.Key)
	}
	previous := c.held[id]
	if down || e.Modifiers != (core.Modifiers{}) {
		c.flushModifierUps()
	}
	if !down {
		// Shift may already be up. Release exactly the symbol we sent.
		if previous == 0 {
			return false
		}
		// Native focus loss synthesizes key-ups in arbitrary order with
		// empty modifiers. Give the other releases in this batch priority.
		// A real modifier release must also work if the user keeps holding
		// a letter or dragging, so bound the wait and flush before new input.
		if e.Code != "" && modifierKey(previous) && e.Modifiers == (core.Modifiers{}) && c.after != nil && c.gestureHeld() {
			delete(c.held, id)
			c.modUps = append(c.modUps, previous)
			if c.stopUps == nil {
				c.stopUps = c.after(8*time.Millisecond, c.flushModifierUps)
			}
			return true
		}
		// A borrowed modifier may have been released in the previous view.
		// Reconcile it while the gesture is still active, before key-up.
		c.syncModifiers(e.Modifiers, false)
		delete(c.held, id)
		c.key(previous, false)
		c.syncModifiers(e.Modifiers, false)
		return true
	}
	sym := layoutKeysym(e, c.layout)
	if sym == 0 {
		return false
	}
	if previous != 0 && previous != sym {
		// The modifier changed during auto-repeat.
		c.key(previous, false)
	}
	if c.held == nil {
		c.held = make(map[string]uint32)
	}
	c.held[id] = sym
	c.syncModifiers(e.Modifiers, true)
	c.key(sym, true)
	return true
}

// NSGo reports positions local to the scrolled canvas, including on Retina.
func (c *controls) locate(p core.Point) (int, int, bool) {
	return c.geometry().Locate(float32(p.X), float32(p.Y))
}

func (c *controls) mouse(e core.MouseButtonEvent, down bool) {
	x, y, inside := c.locate(e.Position)
	var mask byte
	switch e.Button {
	case core.MouseButtonLeft:
		mask = 1
	case core.MouseButtonMiddle:
		mask = 2
	case core.MouseButtonRight:
		mask = 4
	default:
		return
	}
	if down || e.Clicks != 0 {
		c.flushModifierUps()
	}
	if down {
		if !inside {
			return
		}
		c.ref.Focus()
		c.focused = true
		c.syncModifiers(e.Modifiers, true)
		c.buttons |= mask
	} else {
		if c.buttons&mask == 0 {
			return
		}
		if e.Clicks == 0 {
			x, y = c.x, c.y
		} else {
			// With no intervening move, this is the first indication that
			// Ctrl or Shift was released before the drop.
			c.syncModifiers(e.Modifiers, false)
		}
		c.buttons &^= mask
	}
	c.x, c.y = x, y
	c.pointer(x, y, c.buttons)
	if !down {
		c.syncModifiers(e.Modifiers, false)
	}
}

func (c *controls) move(e core.MouseEvent) {
	if !c.focused {
		return
	}
	x, y, inside := c.locate(e.Position)
	if !inside && c.buttons == 0 {
		return
	}
	c.flushModifierUps()
	if c.buttons != 0 {
		c.syncModifiers(e.Modifiers, true)
	}
	c.x, c.y = x, y
	c.pointer(x, y, c.buttons)
}

func wheelSteps(delta core.Points, residue *core.Points, touchpad bool) int {
	if delta == 0 {
		return 0
	}
	if !touchpad {
		if delta < 0 {
			return -1
		}
		return 1
	}
	// Each axis can reverse independently during a diagonal gesture.
	if (delta < 0) != (*residue < 0) {
		*residue = 0
	}
	const line = 40
	*residue += delta
	n := int(*residue / line)
	*residue -= core.Points(n) * line
	return min(4, max(-4, n)) // Bound a momentum burst.
}

func (c *controls) wheel(e core.WheelEvent) {
	x, y, inside := c.locate(e.Position)
	if !c.focused || !inside || e.Phase == core.GestureCancelled {
		c.residue = core.Point{}
		return
	}
	if !e.Touchpad || e.Phase == core.GestureBegan {
		c.residue = core.Point{}
	}
	dx := wheelSteps(e.Delta.X, &c.residue.X, e.Touchpad)
	dy := wheelSteps(e.Delta.Y, &c.residue.Y, e.Touchpad)
	if e.Phase == core.GestureEnded {
		c.residue = core.Point{}
	}
	if dx == 0 && dy == 0 {
		return
	}
	c.x, c.y = x, y
	c.flushModifierUps()
	c.syncModifiers(e.Modifiers, true)
	click := func(steps int, mask byte) {
		if steps < 0 {
			steps, mask = -steps, mask<<1
		}
		for range steps {
			c.pointer(x, y, c.buttons|mask)
			c.pointer(x, y, c.buttons)
		}
	}
	// Positive NSGo deltas move content down/right, scrolling up/left.
	click(dy, 8)  // buttons 4/5
	click(dx, 32) // buttons 6/7
	c.syncModifiers(e.Modifiers, false)
}
