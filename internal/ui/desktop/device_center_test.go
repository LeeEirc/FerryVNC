package desktop

import (
	"errors"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func exampleDevices() []app.Profile {
	return []app.Profile{
		{ID: "g", Name: "工作室 Mac", Host: "studio.local", Port: "5900", User: "eric", Auth: rfb.AuthApple, Starred: true},
		{ID: "b", Name: "开发环境", Host: "dev.example.net", Port: "5901", User: "alex", Files: true, LastConnected: 1777622400},
		{ID: "c", Name: "设计工作站", Host: "design.local", Port: "5900", Auth: rfb.AuthVNC, Starred: true},
		{ID: "n", Name: "测试机", Host: "192.0.2.35", Port: "5900", ViewOnly: true},
		{ID: "a", Name: "构建服务器", Host: "build.local", Port: "5902", Auth: rfb.AuthRA2ne256},
		{ID: "f", Name: "家庭电脑", Host: "home.local", Port: "5900", LastConnected: 1777708800},
	}
}

func TestDeviceCenterViews(t *testing.T) {
	var list bool
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, exampleDevices(), nil)
		c.save = func([]app.Profile) error { return nil }
		c.saveView = func(v bool) error { list = v; return nil }
		return c.view()
	})
	shot := func(name string) {
		if nsgotest.Target() != "" {
			a.Screenshot("devices-" + name)
		}
	}
	if !a.Exists("id:device-grid") || a.Find("id:device-b").Parent.Frame.Origin.Y != a.Find("id:device-g").Parent.Frame.Origin.Y || a.Find("id:device-n").Parent.Frame.Origin.Y <= a.Find("id:device-g").Parent.Frame.Origin.Y {
		t.Fatal("expected three cards per row at 1120 points", a.Find("id:device-g").Frame, a.Find("id:device-b").Frame, a.Find("id:device-n").Frame, a.Find("id:device-grid").Frame)
	}
	shot("grid")
	a.Press("id:device-info-b")
	shot("details")
	a.Press("id:close-details")
	a.Press("id:view-list")
	if !a.Exists("id:device-list") || nsgotest.Target() == "" && !list {
		t.Fatal("list preference not saved")
	}
	shot("list")
	a.Press("id:devices-starred")
	if a.Exists("id:device-b") || !a.Exists("id:device-c") {
		t.Fatal("star filter")
	}
	a.Press("id:device-star-c")
	if a.Exists("id:device-c") {
		t.Fatal("unstar did not update the filter")
	}
	a.Press("id:devices-recent")
	if a.Exists("id:device-c") || a.Find("id:device-f").Frame.Origin.Y >= a.Find("id:device-b").Frame.Origin.Y {
		t.Fatal("recent ordering")
	}
	a.Type("id:device-search", "ALEX")
	a.Press("id:view-grid")
	if !a.Exists("id:device-b") || a.Exists("id:device-f") || nsgotest.Target() == "" && list {
		t.Fatal("search did not survive changing the view")
	}
	a.Press("id:clear-search")
	a.Press("id:devices-all")
	a.SetEnvironment(core.Environment{OS: "macos", Dark: true})
	shot("dark")
	a.Resize(660, 520)
	shot("compact")
	if a.Find("id:add-device").Frame.Origin.X+a.Find("id:add-device").Frame.Size.Width > 660 {
		t.Fatal("actions overflow a narrow window")
	}
	if nsgotest.Target() == "" {
		a.Resize(390, 760)
		if a.Find("id:device-g").Frame.Size.Width > 390 || a.Find("id:device-b").Parent.Frame.Origin.Y <= a.Find("id:device-g").Parent.Frame.Origin.Y {
			t.Fatal("narrow layout must stack cards")
		}
		a.Press("id:device-info-g")
		a.Press("id:detail-copy")
		if a.Find("id:name").Text != "工作室 Mac 副本" || a.Exists("id:password") {
			t.Fatal("copy should open settings without credentials")
		}
		a.Press("id:cancel-edit")
		a.Press("id:device-info-g")
		a.Press("id:detail-remove")
		a.Press("id:cancel-remove")
		a.Press("id:close-details")
		if !a.Exists("id:device-g") {
			t.Fatal("cancel unexpectedly removed a device")
		}
	}
}

func TestDevicePasswordPreference(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, []app.Profile{{
			ID: "a", Host: "studio.local", Port: "5900", Name: "工作室", LastConnected: 100,
		}}, nil)
		c.save = func([]app.Profile) error { return nil }
		return c.view()
	})
	a.Press("id:device-connect-a")
	if a.Exists("id:auth-mode") || a.Find("id:remember-password").Props.Checked {
		t.Fatal("an existing device must offer opt-in without expanding advanced settings")
	}
	a.Press("id:remember-password")
	a.Press("id:show-favorites")
	a.Press("id:device-connect-a")
	if !a.Exists("id:password") || !a.Find("id:remember-password").Props.Checked {
		t.Fatal("a previous connection is not proof that a password was saved")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("password-device")
	}
	a.Press("id:show-favorites")
	a.Press("id:device-more-a")
	a.Press("id:device-edit-a")
	a.Press("id:remember-password")
	a.Press("id:cancel-edit")
	a.Press("id:device-connect-a")
	if !a.Find("id:remember-password").Props.Checked {
		t.Fatal("cancelling an edit changed the password preference")
	}
	a.Press("id:show-favorites")
	a.Press("id:add-device")
	a.Type("id:host", "example.test")
	a.Press("id:remember-password")
	a.Press("id:update-favorite")
	a.Press("role:button example.test:5900")
	a.Press("id:detail-connect")
	if !a.Find("id:remember-password").Props.Checked || a.Find("id:password").Text != "" {
		t.Fatal("new device should prompt for a password and remember it after login")
	}
}

func TestDeviceCenterLoadFailure(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		return newDeviceCenter(cx, nil, errors.New("unreadable")).view()
	})
	if !a.Exists("id:center-notice") || !a.Exists("id:quick-connect") {
		t.Fatal("quick connect unavailable")
	}
	a.Press("id:add-device")
	a.Type("id:host", "studio.local")
	a.Press("id:update-favorite")
	if !a.Exists("id:error") || a.Find("id:host").Text != "studio.local" {
		t.Fatal("cannot replace unreadable profiles or lose the draft")
	}
}
