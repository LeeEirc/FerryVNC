package desktop

import (
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Do not depend on (or include in test screenshots) the user's own favorites.
func newConnectionRoot(cx *core.Scope) core.Node {
	// Exercise the single-surface fallback, including the same connection drawer.
	c := newDeviceCenter(cx, nil, nil)
	c.main = nil
	c.newConnection()
	return c.view()
}

func connectionRoot(cx *core.Scope, profiles []app.Profile, err error) core.Node {
	c := newDeviceCenter(cx, profiles, err)
	return c.view()
}

func removeSavedDevice(a *nsgotest.App) {
	a.Press("id:show-favorites")
	a.Press("role:button 更多操作")
	a.Press("text:删除设备")
	a.Press("id:confirm-remove")
}

func TestConnectionLibrary(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		return connectionRoot(cx, []app.Profile{
			{ID: "a", Name: "工作室", Host: "studio.local", Port: "5900", User: "dev", Files: true, TLS: true},
			{ID: "b", Host: "build.local", Port: "5901", User: "alex", Proxy: proxy.Config{Kind: proxy.SSH, Host: "gateway.local", Port: "22", User: "dev"}},
			{ID: "c", Host: "192.0.2.38", Port: "5900", ViewOnly: true},
			{ID: "d", Host: "2001:db8::18", Port: "5900", Files: true},
		}, nil)
	})
	if a.Exists("id:host") || !a.Exists("role:button [2001:db8::18]:5900") {
		t.Fatal(a.Dump())
	}
	if nsgotest.Target() != "" {
		a.Screenshot("favorites")
	}
	top := a.Find("id:device-connect-a").Bounds().Origin.Y
	for _, id := range []string{"b", "c"} {
		if y := a.Find("id:device-connect-" + id).Bounds().Origin.Y; y < top-1 || y > top+1 {
			t.Fatalf("card actions shifted between a Chinese name and a bare endpoint: %v vs %v", top, y)
		}
	}
	if !a.Exists("text:studio.local:5900") {
		t.Fatal("named favorite lost the endpoint", a.Dump())
	}
	a.Press("role:button 工作室")
	a.Press("id:detail-connect")
	if !a.Exists("id:tls") || a.Find("id:user").Text != "dev" || a.Find("id:name").Text != "工作室" {
		t.Fatal(a.Dump())
	}
	a.Type("id:password", "temporary")
	a.Press("id:show-favorites")
	a.Press("id:quick-connect")
	if a.Find("id:name").Text != "" || a.Find("id:host").Text != "" || a.Find("id:password").Text != "" || a.Exists("id:tls") {
		t.Fatal("new connection kept settings or credentials")
	}
}

func TestConnectionAppearance(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Resize(850, 560)
	a.Type("id:name", "工作室")
	if nsgotest.Target() != "" {
		a.Screenshot("connect-compact")
	}
	a.Type("id:host", "studio.local")
	a.SetEnvironment(core.Environment{OS: "macos", Dark: true})
	if nsgotest.Target() != "" {
		a.Screenshot("connect-dark")
	}
	if a.Find("id:name").Text != "工作室" || a.Find("id:host").Text != "studio.local" || a.Find("id:connection-form").Style.Background != core.RGBA(0x292b2d, .8) {
		t.Fatal("theme change lost the draft or left the form in light mode")
	}
	if nsgotest.Target() == "" {
		a.SetEnvironment(core.Environment{OS: "macos", Dark: true, IncreaseContrast: true})
		if a.Find("id:connection-form").Style.Background != ferryTheme().Dark.Surface {
			t.Fatal("high contrast form should have an opaque background")
		}
		a.Resize(390, 760)
		if a.Find("id:connection-form").Frame.Size.Width > 390 || a.Find("id:password").Parent.Frame.Origin.Y <= a.Find("id:user").Parent.Frame.Origin.Y || a.Find("id:password").Frame.Size.Height == 0 {
			t.Fatal("narrow form did not stack", a.Dump())
		}
	}
}

func TestCancelEditFavorite(t *testing.T) {
	a := startUI(t, func(cx *core.Scope) core.Node {
		return connectionRoot(cx, []app.Profile{{
			Host: "studio.local", Port: "5900", User: "dev",
			Proxy: proxy.Config{Kind: proxy.SSH, Host: "gateway.local", Port: "22", User: "dev"},
		}}, nil)
	})
	a.Press("role:button 更多操作")
	a.Press("text:编辑设备")
	if a.Exists("id:password") || a.Exists("id:proxy-password") || a.Exists("id:connect") || !a.Exists("id:proxy-host") {
		t.Fatal("editing should only expose saved settings", a.Dump())
	}
	if nsgotest.Target() != "" {
		a.Screenshot("edit-favorite")
	}
	a.Clear("id:user")
	a.Press("id:cancel-edit")
	a.Press("role:button studio.local:5900")
	a.Press("id:detail-connect")
	if a.Find("id:user").Text != "dev" || !a.Exists("id:password") || !a.Exists("id:proxy-password") {
		t.Fatal("canceling an edit changed the saved connection")
	}
}

func TestEditFavorite(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("temporary configuration only")
	}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, t.TempDir())
	}
	a := startUI(t, Root)
	a.Press("id:add-device")
	a.Type("id:name", "原名")
	a.Type("id:host", "studio.local")
	a.Press("id:update-favorite")
	a.Press("role:button 更多操作")
	a.Press("text:编辑设备")
	if a.Find("id:name").Text != "原名" {
		t.Fatal("favorite name missing in editor")
	}
	a.Clear("id:name")
	a.Type("id:name", "  工作室  ")
	a.Type("id:user", "dev")
	a.Submit("id:user")
	if !a.Exists("id:device-grid") || a.Exists("id:cancel") {
		t.Fatal("submitting changes should return to the library without dialing")
	}
	saved, err := app.LoadProfiles()
	if err != nil || len(saved) != 1 || saved[0].Name != "工作室" || saved[0].User != "dev" || !a.Exists("role:button 工作室") {
		t.Fatal(saved, err)
	}
	a.Press("role:button 更多操作")
	a.Press("text:删除设备")
	a.Press("id:confirm-remove")
	if !a.Exists("id:empty-devices") || a.Exists("id:host") {
		t.Fatal(a.Dump())
	}
	if saved, err = app.LoadProfiles(); err != nil || len(saved) != 0 {
		t.Fatal(saved, err)
	}
}
