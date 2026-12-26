package desktop

import (
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
)

func TestFrameModeMenu(t *testing.T) {
	a, _ := mockDesktop(t)
	a.Resize(850, 560)
	choices := []struct{ id, name, fps string }{
		{"mode-auto", "自动", "15–60 FPS"},
		{"mode-hd", "高清", "30 FPS"},
		{"mode-smooth", "流畅", "60 FPS"},
		{"mode-saver", "省流", "15 FPS"},
	}
	for i, selected := range choices {
		a.Press("id:more-menu")
		if !a.Exists("id:frame-mode >> text:" + selected.name) {
			t.Fatalf("expected %s in the More menu\n%s", selected.name, a.Dump())
		}
		a.Press("id:frame-mode")
		for _, choice := range choices {
			id := "id:" + choice.id
			item := a.Find(id).Props
			if item.Role != core.RoleMenuItemRadio || item.Disabled || item.Checked != (choice == selected) ||
				item.Label != choice.name+"（"+choice.fps+"）" || !a.Exists(id+" >> text:"+choice.fps) {
				t.Fatalf("invalid %s option, expected %s selected\n%s", choice.name, selected.name, a.Dump())
			}
		}
		a.Press("id:" + choices[(i+1)%len(choices)].id)
		if a.Exists("id:frame-mode") || a.Exists("id:mode-auto") {
			t.Fatal("selecting a mode must close both menus")
		}
	}
	pressDesktopAction(a, "frame-mode")
	if !a.Find("id:mode-auto").Props.Checked {
		t.Fatal("automatic mode was not restored")
	}
}

func TestFrameModeReadOnlyKeyboard(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:view-only")
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:more-menu", 3*time.Second)
	a.Press("id:more-menu")
	a.Key("home")
	a.Key("down")
	a.Key("right")
	if !a.Find("id:mode-auto").Focused {
		t.Fatal("opening the submenu with the keyboard should focus its first item")
	}
	a.Key("end")
	a.Key("enter")
	if a.Exists("id:frame-mode") || !a.Find("id:more-menu").Focused {
		t.Fatal("keyboard selection should return focus to More")
	}
	pressDesktopAction(a, "frame-mode")
	if !a.Find("id:mode-saver").Props.Checked {
		t.Fatal("read-only sessions must allow changing the frame mode")
	}
}
