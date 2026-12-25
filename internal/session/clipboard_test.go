package session

import (
	"strings"
	"testing"
)

func TestClipboardCapabilitiesChangeWhileQueued(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		caps       byte
	}{
		{"CRLF expansion", strings.Repeat("\n", 8<<20), 31},
		{"Latin-1 downgrade", "中文", 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := connect(t, false, 3)
			advertise := func(flags byte) {
				p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, flags, 0, 0, 1, 0, 0, 0, 0})
				p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
			}
			if tc.caps == 23 {
				advertise(31)
			}
			func() {
				s.dispatch.Lock()
				defer s.dispatch.Unlock()
				if err := s.SetClipboard(tc.text); err != nil {
					t.Fatal(err)
				}
				advertise(tc.caps)
				s.Key('z', true)
			}()
			// No lossy text, no disconnection and no dropped key.
			p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z'})
			p.frame(s)
		})
	}
}
