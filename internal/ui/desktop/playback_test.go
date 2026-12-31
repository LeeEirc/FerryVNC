package desktop

import (
	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"testing"
	"time"
)

func TestDevicePlayback(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("in-memory device list")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	a.Press("id:add-device")
	a.Type("id:host", "av.local")
	a.Press("id:advanced")
	if !a.Find("id:device-hardware").Props.Checked || a.Exists("id:device-volume") {
		t.Fatal("unexpected defaults")
	}
	a.Press("id:device-hardware")
	a.Press("id:apple-high-performance")
	a.ScrollIntoView("id:device-volume")
	a.Focus("id:device-volume-thumb")
	a.KeyDown("left")
	a.KeyUp("left")
	a.Press("id:device-mute")
	if a.Find("id:device-level").Text != "99%" {
		t.Fatal("missing volume")
	}
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].Display.Playback != (video.Playback{Muted: true, Attenuation: 1, SoftwareOnly: true}) {
		t.Fatal("playback settings not saved")
	}
	a.Press("role:button av.local:5900")
	a.Press("id:detail-connect")
	if !a.Find("id:device-mute").Props.Checked || a.Find("id:device-level").Text != "99%" || a.Find("id:device-hardware").Props.Checked {
		t.Fatal("unexpected restored values")
	}
	a.Press("id:new")
	a.Press("id:advanced")
	a.Press("id:apple-high-performance")
	if a.Find("id:device-mute").Props.Checked || a.Find("id:device-level").Text != "100%" || !a.Find("id:device-hardware").Props.Checked {
		t.Fatal("playback settings leaked to a new profile")
	}
}

func TestSessionDecoderPreference(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(15 * time.Second))
	desktopFrame(p)
	waitForPeerFrame(a)
	a.Press("id:more-menu")
	if a.Exists("id:session-audio") {
		t.Fatal("advertised audio for a standard VNC connection")
	}
	a.Press("id:session-display")
	a.Press("id:session-hardware")
	a.Press("id:cancel-display")
	pressDesktopAction(a, "session-display")
	if !a.Find("id:session-hardware").Props.Checked {
		t.Fatal("cancel applied decoder change")
	}
	a.Press("id:session-hardware")
	a.Press("id:apply-display")
	pressDesktopAction(a, "session-display")
	if a.Find("id:session-hardware").Props.Checked {
		t.Fatal("did not retain decoder change")
	}
	a.Press("id:cancel-display")
}
