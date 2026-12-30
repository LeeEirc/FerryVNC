package desktop

import (
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A clipped label has a second copy of its text in the visible tooltip.
func checkOverflowTooltip(t *testing.T, a *nsgotest.App, w *nsgotest.Surface, target, value string, clipped bool) {
	t.Helper()
	w.Hover(target)
	a.Advance(time.Second)
	want := 1
	if clipped {
		want++
	}
	if got := len(w.Query("text:" + value)); got != want {
		t.Fatalf("hover %s: got %d copies of %q, want %d\n%s", target, got, value, want, w.Dump())
	}
}

func TestDeviceAddressTooltips(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advance the simulated hover clock")
	}
	short := app.Profile{ID: "a", Host: "dev.local", Port: "5900", Name: "开发机"}
	long := app.Profile{ID: "b", Host: strings.Repeat("workstation-", 3) + "example.net", Port: "5900"}
	named := app.Profile{ID: "c", Host: long.Host, Port: "5901", Name: "工作站"}
	a := desktopTestCenter(t, []app.Profile{short, long, named})
	w := a.Surface("index:0")
	checkOverflowTooltip(t, a, w, "id:device-info-a", short.DisplayAddress(), false)
	checkOverflowTooltip(t, a, w, "id:device-info-b", long.DisplayAddress(), true)
	checkOverflowTooltip(t, a, w, "id:device-info-c", named.DisplayAddress(), true)
	w.Press("id:view-list")
	w.Resize(1840, 740)
	checkOverflowTooltip(t, a, w, "id:device-info-b", long.DisplayAddress(), false)
	w.Resize(820, 740)
	checkOverflowTooltip(t, a, w, "id:device-info-b", long.DisplayAddress(), true)
}

func TestFileLabelTooltips(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advance the simulated hover clock")
	}
	a, ln := windowTestCenter(t)
	a.Press("id:device-connect-a")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	w := a.Surface("title:工作室")
	w.WaitFor("id:files", 4*time.Second)
	w.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	long := strings.Repeat("reports-", 7) + "2026"
	file := strings.Repeat("季度报表", 8) + ".txt"
	meta := make([]byte, 44)
	p.FT(2, 1, 0, string(meta)+"file.txt")
	p.FT(2, 1, 0, string(meta)+file)
	meta[0] = 16
	p.FT(2, 1, 0, string(meta)+long)
	p.FT(2, 0, 0, "")
	w.WaitFor("role:button file.txt", 3*time.Second)
	checkOverflowTooltip(t, a, w, "id:location", "/", false)
	checkOverflowTooltip(t, a, w, "role:button file.txt", "file.txt", false)
	checkOverflowTooltip(t, a, w, "role:button "+file, file, true)
	checkOverflowTooltip(t, a, w, "role:button "+long, long, true)
	w.Press("role:button " + long)
	emptyDirectory(t, p, "C:\\"+long)
	w.WaitFor("text:/"+long, 3*time.Second)
	checkOverflowTooltip(t, a, w, "id:location", "/"+long, true)
}
