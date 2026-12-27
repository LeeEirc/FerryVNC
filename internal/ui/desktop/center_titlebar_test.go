package desktop

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDeviceCenterTitleBar(t *testing.T) {
	a := desktopTestCenter(t, exampleDevices())
	bar := a.WaitFor("id:center-titlebar", 3*time.Second).Bounds()
	body := a.Find("id:device-center").Bounds()
	tools := a.Find("id:center-tools").Bounds()
	if bar.Origin.Y != 0 || bar.Size.Width != body.Size.Width || bar.Size.Height < CenterTitleHeight ||
		body.Origin.Y != bar.Size.Height || a.Find("id:center-name").Text != "FerryVNC" ||
		a.Find("id:device-grid").Bounds().Origin.Y-body.Origin.Y > 24 {
		t.Fatalf("expected a single title above the library, got title %v, library %v", bar, body)
	}
	for _, id := range []string{"device-search", "view-grid", "view-list", "add-device"} {
		b := a.Find("id:" + id).Bounds()
		if b.Origin.Y < 0 || b.Origin.Y+b.Size.Height > bar.Size.Height || b.Size.Width < 25 {
			t.Fatalf("title control %s outside the title: %v", id, b)
		}
	}
	if nsgotest.Target() != "" {
		a.Screenshot("center-titlebar")
	}
	a.Press("id:devices-starred")
	if a.Exists("id:device-b") || !a.Exists("id:device-g") {
		t.Fatal("sidebar did not filter the device grid")
	}
	a.Press("id:devices-all")
	a.Type("id:device-search", "ALEX")
	a.Press("id:view-list")
	if !a.Exists("id:device-list") || !a.Exists("id:device-b") || a.Exists("id:device-g") {
		t.Fatal("search should survive switching to the list")
	}
	a.Press("id:clear-search")
	a.Press("id:device-info-g")
	checkDrawer := func() {
		t.Helper()
		panel := a.WaitFor("id:device-drawer", time.Second).Bounds()
		handle := a.Find("id:drawer-drag").Bounds()
		if panel.Origin.Y != bar.Size.Height || handle.Size.Width != tools.Origin.X ||
			panel.Origin.X+panel.Size.Width != bar.Size.Width {
			t.Fatalf("expected a drawer below the draggable title, got drawer %v, handle %v, tools %v", panel, handle, tools)
		}
	}
	checkDrawer()
	a.Press("id:detail-edit")
	checkDrawer()
	a.Press("id:cancel-edit")
	a.Press("id:add-device")
	checkDrawer()
	if nsgotest.Target() != "" {
		a.Screenshot("center-drawer")
	}
	a.Press("id:drawer-tools")
	if a.Exists("id:device-drawer") || !a.Exists("id:device-list") {
		t.Fatal("the first click above the drawer should only dismiss it")
	}
	a.Press("id:quick-connect")
	checkDrawer()
	a.Press("id:show-favorites")
}

func TestDeviceCenterTitleBarCompact(t *testing.T) {
	a := desktopTestCenter(t, exampleDevices())
	a.Resize(660, 480)
	a.WaitUntil(3*time.Second, func() bool { return a.Find("id:center-titlebar").Frame.Size.Width < 700 })
	check := func(p core.Edges) {
		t.Helper()
		bar := a.Find("id:center-titlebar").Bounds()
		name := a.Find("id:center-name").Bounds()
		tools := a.Find("id:center-tools").Bounds()
		search := a.Find("id:device-search").Bounds()
		if name.Origin.X < p.Left || tools.Origin.X+tools.Size.Width > bar.Size.Width-p.Right ||
			tools.Origin.X-name.Origin.X-name.Size.Width < 50 || search.Size.Width < 90 ||
			bar.Size.Height < p.Top || a.Find("id:devices-all").Bounds().Origin.X >= 82 {
			t.Fatalf("expected safe window controls and drag space with %v: title %v name %v tools %v search %v", p, bar, name, tools, search)
		}
	}
	check(core.Edges{})
	if nsgotest.Target() != "" {
		a.Screenshot("center-titlebar-compact")
		a.Press("id:add-device")
		a.WaitFor("id:host", time.Second)
		a.Press("id:cancel-edit")
		return
	}
	if a.Find("id:center-titlebar").Props.WindowDrag != core.WindowDragOn || a.Find("id:center-tools").Props.WindowDrag != core.WindowDragOff {
		t.Fatal("only the background should be draggable")
	}
	for _, p := range []core.Edges{{Left: 78, Top: 44}, {Right: 138, Top: 44}, {Left: 40, Right: 72, Top: 48}} {
		a.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, TitleBar: p})
		check(p)
	}
	a.Resize(540, 480)
	a.Press("id:expand-search")
	a.Type("id:device-search", "studio")
	searchID := a.Find("id:device-search").ID
	a.Resize(900, 580)
	a.Resize(540, 480)
	if a.Find("id:device-search").ID != searchID || a.Find("id:device-search").Text != "studio" || a.Exists("id:device-b") {
		t.Fatal("a resize replaced the active search or lost its query")
	}
	a.Press("id:add-device")
	a.Type("id:host", "studio.local")
	inputID := a.Find("id:host").ID
	a.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, FullScreen: true})
	a.Resize(1120, 740)
	if a.Find("id:host").ID != inputID || a.Find("id:host").Text != "studio.local" || a.Find("id:device-drawer").Bounds().Origin.Y != CenterTitleHeight {
		t.Fatal("entering fullscreen lost the draft or covered the title")
	}
	a.Press("id:cancel-edit")
	if !a.Exists("id:center-titlebar") || a.Find("id:device-search").Text != "studio" {
		t.Fatal("the device center still needs its title controls in fullscreen")
	}
}
