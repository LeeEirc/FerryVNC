package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestVNCCompatWindow(t *testing.T) {
	lab := testpeer.DesktopLab(t)
	for _, tc := range lab.Targets {
		t.Run(tc.Name, func(t *testing.T) {
			args := []string{tc.Address}
			if tc.User != "" {
				args = append(args, "--username", tc.User)
			}
			if tc.CAFile != "" {
				args = append(args, "--ca-file", tc.CAFile)
			}
			r, err := launch.Parse(args, func(key string) (string, bool) {
				return lab.Password, key == "FERRYVNC_PASSWORD"
			})
			if err != nil || !r.HasPassword {
				t.Fatal("launch", err)
			}
			r.Profile.ViewOnly = true
			a, w := directTestWindow(t, r)
			const timeout = 8 * time.Second
			encryption := "未加密"
			if tc.CAFile != "" {
				encryption = "TLS"
			}
			if tc.RA2Key != [32]byte{} {
				w.WaitFor("id:ra2-fingerprint", timeout)
				shown := strings.NewReplacer("\n", "", ":", "").Replace(w.Find("id:ra2-fingerprint").Text)
				if shown != fmt.Sprintf("%X", tc.RA2Key) {
					t.Fatal("incorrect RSA-AES server fingerprint")
				}
				w.Press("id:ra2-continue")
				encryption = "全程加密（仅本次信任）"
			}
			w.WaitFor("id:more-menu", timeout)
			w.WaitForGone("id:first-frame", timeout)
			w.Press("id:session-info")
			w.WaitFor("id:authentication", timeout)
			if w.Find("id:authentication").Text != tc.Auth || w.Find("id:encryption").Text != encryption {
				t.Fatal("unexpected authentication or certificate trust")
			}
			w.Close()
			a.WaitUntil(timeout, func() bool { return a.Quits == 1 })
		})
	}
}
