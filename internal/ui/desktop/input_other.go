//go:build !windows

package desktop

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
)

func keyboardLayout(cx *core.Scope) func(core.KeyEvent) rune {
	linux := core.Untracked(cx, cx.Env().OS) == core.OSLinux
	if linux {
		// Start GTK layout reporting without subscribing the enclosing
		// Dynamic desktop to layout changes. Read the live label on key-down.
		core.Untracked(cx, func() string { return core.KeyCodeLabel(cx, "Digit2") })
	}
	return func(e core.KeyEvent) rune {
		label := e.Key
		if linux {
			if name := core.KeyCodeLabel(cx, e.Code); name != "" {
				label = name
			}
		}
		return labeledRune(e, label)
	}
}

func labeledRune(e core.KeyEvent, label string) rune {
	if utf8.RuneCountInString(label) != 1 {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(label)
	r = unicode.ToLower(r)
	// GTK can pass a legacy X11 keysym in Key. Prefer GDK's Unicode label
	// even for letters on punctuation keys, e.g. Russian ж on Semicolon.
	// Latin-1 keysyms are already characters. Keep them when Shift selects
	// punctuation instead of an uppercase letter, e.g. German Shift+ß.
	key, _ := utf8.DecodeRuneInString(e.Key)
	if (e.Key == "" || key > unicode.MaxLatin1) && r > 127 && unicode.IsLetter(r) {
		if e.Modifiers.Shift {
			return unicode.ToUpper(r)
		}
		return r
	}
	if !e.Modifiers.Shift {
		return 0
	}
	if e.Code == "IntlBackslash" && r == '<' {
		return '>'
	}
	// On French and Belgian AZERTY the number row needs Shift. GTK may
	// already report the digit, which the US fallback would shift again.
	if len(e.Code) == 6 && strings.HasPrefix(e.Code, "Digit") {
		digit := rune(e.Code[5])
		row := [...]string{"à", "&", "é", "\"", "'", "(", "-§", "è", "_!", "ç"}
		if digit >= '0' && digit <= '9' && strings.ContainsRune(row[digit-'0'], r) {
			return digit
		}
	}
	return 0
}
