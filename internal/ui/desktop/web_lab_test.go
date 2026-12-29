package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestKasmH264WindowLab(t *testing.T) {
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" || os.Getenv("FERRY_WEB_H264") != "1" {
		t.Skip("requires a dedicated KasmVNC video lab")
	}
	testVideoWindow(t, dir, "kasm-h264", []string{"kasmvnc://127.0.0.1:18445", "--username", "ferry",
		"--ca-file", filepath.Join(dir, "lab-ca.pem"), "--quality=smooth", "--max-fps=30", "--encoding=h264"})
}

func TestOpenH264WindowLab(t *testing.T) {
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" || os.Getenv("FERRY_WEB_RFB_H264") != "1" || os.Getenv("FERRY_WEB_INTERACTIVE") != "1" {
		t.Skip("requires a dedicated Open H.264 video lab")
	}
	testVideoWindow(t, dir, "open-h264", []string{"ferryvnc://127.0.0.1:18446?quality=smooth&max-fps=30&encoding=h264"})
}

func testVideoWindow(t *testing.T, dir, screenshot string, args []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "password"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := launch.Parse(args, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.main = nil
		c.newConnection()
		c.fill(r.Profile)
		c.password.Set(strings.TrimSpace(string(b)))
		return c.view()
	})
	a.Press("id:connect")
	a.WaitFor("id:more-menu", 8*time.Second)
	a.WaitForGone("id:first-frame", 8*time.Second)
	if r.Profile.Transport == "" {
		// Draw the upstream example's RGB test bars on this test desktop.
		a.MouseDown("id:canvas", core.MouseButtonLeft)
		a.MouseUp("id:canvas", core.MouseButtonLeft)
		a.Key("p")
	}
	pressDesktopAction(a, "frame-mode")
	if !a.Find("id:mode-smooth").Props.Checked {
		t.Fatal("missing launch quality")
	}
	a.Press("id:mode-smooth")
	withSessionInfo(a, func() {
		a.Press("id:protocol-diagnostics")
		a.WaitUntil(3*time.Second, func() bool { return a.Find("id:frame-encoding").Text == "H.264" })
		a.Press("id:video-details")
		report := a.Find("id:frame-report").Text
		if !strings.Contains(report, "H.264 解码  FFmpeg") || !strings.Contains(report, "设定上限  30 FPS") {
			t.Fatal("missing video decoder or configured frame limit in diagnostics")
		}
		if nsgotest.Target() != "" {
			a.ScrollIntoView("id:frame-report")
			a.Screenshot(screenshot)
		}
	})
}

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
