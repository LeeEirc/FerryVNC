package desktop

import (
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestReconnectBudgetStartsAtFirstFrame(t *testing.T) {
	const timeout = 3 * time.Second
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:first-frame", timeout)
	desktopFrame(p)
	a.WaitForGone("id:first-frame", timeout)
	drop := func(want string) {
		t.Helper()
		p.Close()
		a.WaitFor("id:connection-stage", timeout)
		if stage := a.Find("id:connection-stage").Text; !strings.Contains(stage, want) {
			t.Fatalf("expected attempt %s, got %q", want, stage)
		}
	}
	drop("1/3")
	p = testpeer.Accept(t, ln, 6)
	a.WaitFor("id:first-frame", timeout)
	a.FastForward(time.Minute)
	drop("2/3")
	p = testpeer.Accept(t, ln, 6)
	a.WaitFor("id:first-frame", timeout)
	a.FastForward(time.Minute)
	desktopFrame(p)
	a.WaitForGone("id:first-frame", timeout)
	a.FastForward(29 * time.Second)
	drop("3/3")
	p = testpeer.Accept(t, ln, 6)
	a.WaitFor("id:first-frame", timeout)
	desktopFrame(p)
	a.WaitForGone("id:first-frame", timeout)
	a.FastForward(30 * time.Second)
	drop("1/3")
	a.Press("id:cancel")
}

func TestAutoReconnect(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	const timeout = 4 * time.Second
	a.Type("id:name", "工作室")
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:advanced")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:more-menu", timeout)
	pressDesktopAction(a, "frame-mode")
	a.Press("id:mode-saver")
	p.Close()
	a.WaitFor("id:cancel", timeout)
	second := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:more-menu", timeout)
	if a.Exists("id:panel") {
		t.Fatal("reconnect opened the file panel")
	}
	withSessionInfo(a, func() {
		if a.Find("id:session-name").Text != "工作室" {
			t.Fatal("reconnect lost the session name")
		}
	})
	pressDesktopAction(a, "frame-mode")
	if !a.Find("id:mode-saver").Props.Checked {
		t.Fatal("automatic reconnect lost the frame mode")
	}
	a.Press("id:mode-saver")
	// A connection cut in the middle of a Tight block is also retryable.
	second.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 0, 16, 0x78, 0x9c, 0x01})
	second.Close()
	a.WaitFor("id:cancel", timeout)
	a.Press("id:cancel")
	a.WaitFor("id:connect", timeout)
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:more-menu", timeout)
	pressDesktopAction(a, "frame-mode")
	if !a.Find("id:mode-auto").Props.Checked {
		t.Fatal("new login inherited the previous frame mode")
	}
	a.Press("id:mode-auto")
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", timeout)
	if a.Exists("id:error") {
		t.Fatal("manual disconnect triggered retry")
	}
}

func TestReconnectFavorite(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use a temporary favorites folder in the headless process")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a := startUI(t, newConnectionRoot)
	a.Type("id:host", "localhost")
	a.Press("id:advanced")
	a.Press("id:separate-downloads")
	a.Press("id:auto-reconnect")
	a.Press("id:view-only")
	if !a.Find("id:enable-files").Props.Disabled || a.Exists("id:separate-downloads") {
		t.Fatal("view-only mode still offers file transfer")
	}
	a.Press("id:favorite")
	saved, err := app.LoadProfiles()
	want := app.Profile{Host: "localhost", Port: "5900", AutoReconnect: true, ViewOnly: true}
	if len(saved) == 1 {
		want.ID = saved[0].ID
	}
	if err != nil || len(saved) != 1 || want.ID == "" || saved[0] != want {
		t.Fatal("saved view-only profile", saved, err)
	}
	a.Press("id:new")
	a.Press("id:show-favorites")
	a.Press("role:button localhost:5900")
	a.Press("id:detail-connect")
	removeSavedDevice(a)
	if saved, err := app.LoadProfiles(); err != nil || len(saved) != 0 {
		t.Fatal("favorite did not restore view-only and reconnect settings", err)
	}
}
