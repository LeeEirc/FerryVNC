package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Only target the dedicated loopback lab in scripts/webvnc-lab.
func TestWebVNCWindow(t *testing.T) {
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" || nsgotest.Target() != "" {
		t.Skip("requires an isolated webvnc lab and headless UI driver")
	}
	b, err := os.ReadFile(filepath.Join(dir, "password"))
	if err != nil {
		t.Fatal(err)
	}
	password := strings.TrimSpace(string(b))
	ca, err := app.ImportCA(filepath.Join(dir, "lab-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, addr string
		prompt     bool
	}{
		{"KasmCLI", "kasmvnc://127.0.0.1:18444", false},
		{"KasmLink", "ferryvnc://ferry@127.0.0.1:18444?transport=kasmvnc", true},
		{"WSSCLI", "wss://127.0.0.1:18443/websockify", false},
		{"CLI", "ws://127.0.0.1:18480/websockify", false},
		{"Link", "ferryvnc://127.0.0.1:18443/websockify?transport=wss", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{tc.addr}
			if !tc.prompt && !strings.HasPrefix(tc.addr, "ws://") {
				args = append(args, "--ca-file", filepath.Join(dir, "lab-ca.pem"))
			}
			r, err := launch.Parse(args, func(string) (string, bool) { return password, true })
			if err != nil || r.HasPassword == tc.prompt {
				t.Fatal("launch", err)
			}
			if tc.prompt {
				// Simulate a trusted system root for external link tests only.
				r.Profile.CAPEM = ca
			}
			r.Profile.ViewOnly = true
			a, w := directTestWindow(t, r)
			if tc.name == "KasmCLI" {
				w.WaitFor("id:user", 5*time.Second)
				w.Type("id:user", "ferry")
				w.Press("id:connect")
			}
			if tc.prompt {
				w.WaitFor("id:password", 5*time.Second)
				w.Type("id:password", password)
				w.Press("id:connect")
			}
			w.WaitFor("id:more-menu", 5*time.Second)
			w.WaitForGone("id:first-frame", 5*time.Second)
			w.Close()
			a.WaitUntil(5*time.Second, func() bool { return a.Quits == 1 })
		})
	}
}
