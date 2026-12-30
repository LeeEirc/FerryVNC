package desktop

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestX11VNCFilesForm(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("in-memory device list")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	const option = "id:x11vnc-files"
	a.Press("id:add-device")
	a.Type("id:host", "desktop")
	a.Press("id:advanced")
	if a.Find(option).Props.Checked {
		t.Fatal("x11vnc compatibility must be opt-in")
	}
	a.Press(option)
	a.Press("id:advanced")
	if !a.Exists("role:button 高级选项 · x11vnc 兼容") {
		t.Fatal("collapsed form hid the explicit file protocol")
	}
	a.Press("id:update-favorite")
	if len(saved) != 1 || !saved[0].X11VNCFiles || !saved[0].Files {
		t.Fatal("file mode missing from saved device")
	}
	a.Press("role:button desktop:5900")
	if !a.Exists("text:开启 · x11vnc 兼容") {
		t.Fatal("device details omitted the selected file mode")
	}
	a.Press("id:detail-edit")
	if !a.Find(option).Props.Checked {
		t.Fatal("editing reset the saved option")
	}
	a.Press("id:enable-files")
	if a.Exists(option) {
		t.Fatal("desktop-only mode still offers x11vnc file transfer")
	}
	a.Press("id:enable-files")
	if a.Find(option).Props.Checked {
		t.Fatal("re-enabling files should restore automatic detection")
	}
	chooseAuth(t, a, "TLSVNC")
	a.Press(option)
	chooseAuth(t, a, "TLSNone")
	if a.Exists(option) {
		t.Fatal("incompatible authentication method still offers x11vnc mode")
	}
	chooseAuth(t, a, "VeNCrypt")
	if a.Find(option).Props.Checked {
		t.Fatal("old file mode silently restored after authentication changed")
	}
	a.Press(option)
	a.Press("id:view-only")
	if a.Exists(option) {
		t.Fatal("read-only mode still offers x11vnc file transfer")
	}
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].X11VNCFiles || saved[0].Files || !saved[0].ViewOnly {
		t.Fatal("saving a read-only device retained file options")
	}
}

func TestDirectX11VNCFilesOverX509VNC(t *testing.T) {
	ln := directListener(t)
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	ca := filepath.Join(t.TempDir(), "test.crt")
	if err := os.WriteFile(ca, fixture.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	req, err := launch.Parse([]string{ln.Addr().String(), "--ca-file", ca, "--password=test", "--x11vnc-files"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, w := directTestWindow(t, req)
	const timeout = 3 * time.Second
	desktop := func() testpeer.Peer {
		t.Helper()
		p := acceptLoginTLS(t, ln, fixture.TLS, 5, true)
		p.Send(make([]byte, 16))
		p.ReadN(16)
		acceptPassword(p)
		desktopFrame(p)
		w.WaitFor("id:session-info", timeout)
		w.WaitForGone("id:first-frame", timeout)
		return p
	}
	p := desktop()
	w.Press("id:session-info")
	if w.Find("id:protocol").Text != "RFB 3.8 · x11vnc 兼容" || w.Find("id:authentication").Text != "X509VNC" ||
		w.Find("id:encryption").Text != "TLS" {
		t.Fatal("incorrect x11vnc protocol or TLS status")
	}
	w.Press("id:protocol-diagnostics")
	w.Press("id:negotiation-details")
	if !strings.Contains(w.Find("id:protocol-report").Text, "手动选择 x11vnc") {
		t.Fatal("diagnostics omitted manual x11vnc mode")
	}
	w.Press("id:session-info")
	w.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	p.FT(2, 1, 0, string(make([]byte, 44))+"report.bin")
	p.FT(2, 0, 0, "")
	w.WaitFor("role:button report.bin", timeout)
	p.Close()
	w.WaitFor("id:desktop-only", timeout)
	w.Type("id:password", "test")
	w.Press("id:desktop-only")
	desktop()
	if !w.Find("id:files").Props.Disabled {
		t.Fatal("desktop-only retry retained file access")
	}
	w.Press("id:session-info")
	if w.Find("id:protocol").Text != "RFB 3.8" || w.Find("id:authentication").Text != "X509VNC" {
		t.Fatal("desktop-only retry retained the file mode or changed authentication")
	}
}
