package desktop

import (
	"io"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestFirstFrameWait(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use simulated UI time and pointer events")
	}
	a, p := mockDesktop(t)
	a.WaitFor("id:first-frame", time.Second)
	if !a.Exists("id:first-frame-cancel") || a.Exists("id:first-frame-retry") {
		t.Fatal("newly initialized desktop should only offer cancellation")
	}
	// A resize allocates a canvas, but the server still hasn't sent pixels.
	sendLayout(p, 0, 0, 4, 2, 1)
	waitForCanvas(a, time.Second)
	a.MouseDownAt("id:first-frame", core.Point{X: 10, Y: 10}, core.MouseButtonLeft)
	a.MouseUpAt("id:first-frame", core.Point{X: 10, Y: 10}, core.MouseButtonLeft)
	a.Key("a")
	a.Advance(firstFrameHelpDelay)
	a.Press("id:first-frame-diagnostics")
	if a.Find("id:first-frame-report").Text == "" {
		t.Fatal("missing negotiation details while waiting for pixels")
	}
	a.Press("id:first-frame-diagnostics")
	a.Press("id:first-frame-refresh")
	// No blind keyboard or pointer input should precede this request.
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 2})
	a.Advance(time.Minute)
	if !a.Exists("id:first-frame-retry") || !a.Exists("id:first-frame-cancel") {
		t.Fatal("slow server should stay connected with recovery actions available")
	}
	desktopFrameAtSize(p, 4, 2)
	a.WaitForGone("id:first-frame", time.Second)
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	if clicks := p.ReadN(12); clicks[0] != 5 || clicks[1] != 1 || clicks[7] != 0 {
		t.Fatal("first real frame did not restore pointer input")
	}
}

func TestFirstFrameRetry(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulate a slow session without sleeping")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	first := testpeer.Accept(t, ln, 3)
	w := a.Surface("title:工作室")
	w.WaitFor("id:first-frame", time.Second)
	a.Press("id:devices-recent")
	if a.Exists("id:device-a") {
		t.Fatal("a handshake alone should not add the device to recents")
	}
	a.Advance(firstFrameHelpDelay)
	w.Press("id:first-frame-retry")
	a.WaitUntil(time.Second, func() bool { return !w.Exists("id:first-frame") })
	if _, err := first.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("retry did not release the old connection: %v", err)
	}
	second := testpeer.Accept(t, ln, 3)
	w.WaitFor("id:first-frame", time.Second)
	if w.Exists("id:first-frame-retry") || len(a.Surfaces()) != 2 {
		t.Fatal("retry should reset the delay and reuse the session window")
	}
	desktopFrame(second)
	w.WaitForGone("id:first-frame", time.Second)
	a.WaitFor("id:device-a", time.Second)
}

func TestFirstFrameCancel(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspect headless window and socket closure")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 3)
	w := a.Surface("title:工作室")
	w.WaitFor("id:first-frame-cancel", time.Second)
	w.Press("id:first-frame-cancel")
	a.WaitUntil(time.Second, func() bool { return len(a.Surfaces()) == 1 })
	if _, err := p.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("cancel did not release the connection: %v", err)
	}
}

func TestFirstFramePasswordConsent(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("in-memory credentials")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:remember-password")
	a.Type("id:password", "temporary")
	a.Press("id:connect")
	peer := passwordChallenge(t, ln, 2)
	peer.ReadN(16)
	acceptPassword(peer)
	w := a.Surface("title:工作室")
	w.WaitFor("id:first-frame", 3*time.Second)
	// The user can change their mind in the center while a server is slow.
	a.Press("id:device-more-a")
	a.Press("id:device-edit-a")
	a.Press("id:remember-password")
	a.Press("id:update-favorite")
	desktopFrame(peer)
	a.WaitFor("id:device-live-a", 3*time.Second)
	w.Close()
	a.WaitUntil(3*time.Second, func() bool { return len(a.Surfaces()) == 1 })
	if len(a.Secrets.Items()) != 0 {
		t.Fatal("a pending login ignored the current password preference")
	}
}

func TestFirstFrameDuringDeviceDetails(t *testing.T) {
	const timeout = 3 * time.Second
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:remember-password")
	a.Type("id:password", "temporary")
	a.Press("id:connect")
	peer := passwordChallenge(t, ln, 2)
	peer.ReadN(16)
	acceptPassword(peer)
	w := a.Surface("title:工作室")
	w.WaitFor("id:first-frame", timeout)
	a.Press("id:device-info-a")
	a.WaitFor("text:尚未连接", timeout)
	desktopFrame(peer)
	w.WaitForGone("id:first-frame", timeout)
	a.WaitForGone("text:尚未连接", timeout)
	w.Close()
	a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
	a.Press("id:detail-connect")
	a.WaitUntil(timeout, func() bool { return a.Exists("id:password") || len(a.Surfaces()) == 2 })
	if a.Exists("id:password") {
		t.Fatal("open details did not use the newly saved login")
	}
	passwordLogin(t, ln, true, 2)
	a.Surface("title:工作室").WaitFor("id:more-menu", timeout)
}

func TestFirstFrameDuringDeviceEdit(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("in-memory device and credential stores")
	}
	const timeout = 3 * time.Second
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:remember-password")
	a.Type("id:password", "temporary")
	a.Press("id:connect")
	peer := passwordChallenge(t, ln, 2)
	peer.ReadN(16)
	acceptPassword(peer)
	w := a.Surface("title:工作室")
	w.WaitFor("id:first-frame", timeout)

	// Open the draft before the first frame, then save it after the
	// asynchronous credential write has updated the device.
	a.Press("id:device-info-a")
	a.Press("id:detail-edit")
	a.Clear("id:name")
	a.Type("id:name", "新名称")
	a.WaitFor("text:下次登录成功后记住密码", timeout)
	desktopFrame(peer)
	a.WaitForGone("text:下次登录成功后记住密码", timeout)
	a.Press("id:update-favorite")
	w.Close()
	a.WaitUntil(timeout, func() bool { return len(a.Surfaces()) == 1 })
	a.Press("id:device-connect-a")
	if a.Exists("id:password") || len(a.Secrets.Items()) != 1 {
		t.Fatal("saving the draft lost the newly confirmed login")
	}
	passwordLogin(t, ln, true, 2)
	a.Surface("title:新名称").WaitFor("id:more-menu", timeout)
}
