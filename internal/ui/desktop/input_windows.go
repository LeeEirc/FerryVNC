package desktop

import (
	"unicode"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/sys/windows"
)

// Set-1 positions corresponding to NSGo's physical codes. In particular,
// Windows reports virtual key names for A-Z and 0-9 even on other layouts.
var printableScan = map[string]uint32{
	"Digit1": 2, "Digit2": 3, "Digit3": 4, "Digit4": 5, "Digit5": 6, "Digit6": 7, "Digit7": 8, "Digit8": 9,
	"Digit9": 10, "Digit0": 11, "Minus": 12, "Equal": 13,
	"KeyQ": 16, "KeyW": 17, "KeyE": 18, "KeyR": 19, "KeyT": 20, "KeyY": 21, "KeyU": 22, "KeyI": 23,
	"KeyO": 24, "KeyP": 25, "BracketLeft": 26, "BracketRight": 27,
	"KeyA": 30, "KeyS": 31, "KeyD": 32, "KeyF": 33, "KeyG": 34, "KeyH": 35, "KeyJ": 36, "KeyK": 37,
	"KeyL": 38, "Semicolon": 39, "Quote": 40, "Backquote": 41, "Backslash": 43,
	"KeyZ": 44, "KeyX": 45, "KeyC": 46, "KeyV": 47, "KeyB": 48, "KeyN": 49, "KeyM": 50,
	"Comma": 51, "Period": 52, "Slash": 53, "IntlBackslash": 86,
}

var mapVirtualKeyEx = windows.NewLazySystemDLL("user32.dll").NewProc("MapVirtualKeyExW")

func keyboardLayout(cx *core.Scope) func(core.KeyEvent) rune {
	return func(e core.KeyEvent) rune {
		scan := printableScan[e.Code]
		if scan == 0 {
			return 0
		}
		// The NSGo engine and the window do not share a thread. Resolve the
		// window's current layout on each press, including after a switch.
		h, ok := cx.Env().NativeWindow()
		if !ok || h.Kind != core.NativeHandleWin32 {
			return 0
		}
		thread, err := windows.GetWindowThreadProcessId(windows.HWND(h.Handle), nil)
		if err != nil || thread == 0 {
			return 0
		}
		layout := windows.GetKeyboardLayout(thread)
		const scanToVirtualKey = 3
		vk, _, _ := mapVirtualKeyEx.Call(uintptr(scan), scanToVirtualKey, uintptr(layout))
		if vk == 0 {
			return 0
		}
		var state [256]byte
		if e.Modifiers.Shift {
			state[0x10] = 0x80 // VK_SHIFT
		}
		// Do not advance the OS's dead-key state while translating.
		const keepState = 4
		var buf [8]uint16
		n := windows.ToUnicodeEx(uint32(vk), scan, &state[0], &buf[0], int32(len(buf)), keepState, layout)
		if n == 1 && unicode.IsPrint(rune(buf[0])) {
			return rune(buf[0])
		}
		if n == 2 && utf16.IsSurrogate(rune(buf[0])) {
			if r := utf16.DecodeRune(rune(buf[0]), rune(buf[1])); r != unicode.ReplacementChar && unicode.IsPrint(r) {
				return r
			}
		}
		return 0
	}
}
