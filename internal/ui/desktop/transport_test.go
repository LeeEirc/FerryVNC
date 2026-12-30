package desktop

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func chooseTransport(t *testing.T, a *nsgotest.App, label string) {
	t.Helper()
	a.Press("id:transport")
	a.Press("role:option " + label + " >> nth=0")
	a.WaitForGone("role:option "+label, time.Second)
	if got := a.Find("id:transport-current").Text; got != label {
		t.Fatalf("selected %q, got %q", label, got)
	}
}

func TestQuickConnectHostPort(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Type("id:host", "[2001:db8::5]:5901")
	a.Press("id:name")
	if a.Find("id:host").Text != "2001:db8::5" || a.Find("id:port").Text != "5901" {
		t.Fatal("bracketed IPv6 endpoint was not split on blur")
	}
	a.Clear("id:host")
	a.Type("id:host", "2001:db8::5902")
	a.Press("id:name")
	if a.Find("id:host").Text != "2001:db8::5902" || a.Find("id:port").Text != "5901" {
		t.Fatal("bare IPv6 address changed the separate port")
	}
	a.Clear("id:host")
	a.Type("id:host", "localhost:65536")
	a.Submit("id:host")
	a.WaitFor("id:error", time.Second)
	if a.Find("id:port").Text != "5901" {
		t.Fatal("invalid endpoint replaced the port")
	}
	ln := windowTestListener(t)
	a.Clear("id:host")
	a.Type("id:host", ln.Addr().String())
	a.Submit("id:host")
	p := testpeer.Accept(t, ln, 6)
	desktopFrame(p)
	a.WaitFor("id:more-menu", 3*time.Second)
}

func TestPasteHostPort(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulated paste and in-memory devices")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	a.Press("id:quick-connect")
	a.Paste("id:host", core.PasteEvent{Text: " studio.test:5999 "})
	if a.Find("id:host").Text != "studio.test" || a.Find("id:port").Text != "5999" {
		t.Fatal("pasted endpoint was not split immediately")
	}
	a.Press("id:favorite")
	if len(saved) != 1 || saved[0].Host != "studio.test" || saved[0].Port != "5999" {
		t.Fatal("quick connect did not save the split address")
	}
	a.Press("id:new")
	chooseTransport(t, a, "WSS")
	a.Type("id:web-path", "/route")
	a.Paste("id:host", core.PasteEvent{Text: "[fe80::1%en0]:8443"})
	if a.Find("id:host").Text != "fe80::1%en0" || a.Find("id:port").Text != "8443" ||
		a.Find("id:transport-current").Text != "WSS" || a.Find("id:web-path").Text != "/route" {
		t.Fatal("host:port lost the IPv6 zone or changed gateway settings")
	}
}

func TestWebSocketForm(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	if a.Find("id:transport-current").Text != "TCP" || a.Exists("id:web-path") {
		t.Fatal("TCP must remain the default")
	}
	a.Type("id:host", "gateway.test")
	a.Type("id:password", "temporary")
	chooseTransport(t, a, "WS")
	if a.Find("id:password").Text != "" || a.Find("id:port").Text != "80" {
		t.Fatal("changing the transport kept the password or TCP port")
	}
	a.Type("id:web-path", "/websockify")
	chooseTransport(t, a, "WSS")
	if a.Find("id:web-path").Text != "/websockify" || a.Find("id:port").Text != "443" {
		t.Fatal("lost the path or kept the WS port")
	}
	a.Press("id:advanced")
	if !a.Exists("id:import-ca") || a.Find("id:tls").Props.Checked {
		t.Fatal("WSS must allow importing a gateway CA without requiring inner TLS")
	}
	if nsgotest.Target() == "" {
		a.Resize(320, 700)
		if a.Find("id:connection-form").Frame.Size.Width > 320 || a.Find("id:name").Frame.Size.Width < 80 {
			t.Fatal("narrow transport picker displaced name or overflowed the form")
		}
	}
	a.Clear("id:port")
	a.Type("id:port", "6080")
	chooseTransport(t, a, "TCP")
	if a.Exists("id:web-path") || a.Exists("id:import-ca") || a.Find("id:port").Text != "6080" {
		t.Fatal("TCP kept WebSocket options or forgot the custom port")
	}
	chooseTransport(t, a, "WS")
	if a.Find("id:web-path").Text != "" {
		t.Fatal("stale gateway path")
	}
	a.Press("id:new")
	if a.Find("id:transport-current").Text != "TCP" || a.Find("id:port").Text != "5900" {
		t.Fatal("new connection kept the gateway")
	}
}

func TestWebSocketDevice(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulated paste and in-memory device store")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	a.Press("id:add-device")
	a.Type("id:name", "Web")
	a.Paste("id:host", core.PasteEvent{Text: "wss://gateway.test:8443/vnc%2F1"})
	a.WaitFor("id:web-path", time.Second)
	if a.Find("id:host").Text != "gateway.test" || a.Find("id:port").Text != "8443" || a.Find("id:web-path").Text != "/vnc%2F1" {
		t.Fatal("pasted URL lost endpoint or escaped path")
	}
	a.Press("id:remember-password")
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].Transport != "wss" || !saved[0].RememberPassword || saved[0].WebPath != "/vnc%2F1" {
		t.Fatal("failed to save WSS profile")
	}
	a.Press("role:button Web")
	if !a.Exists("text:wss://gateway.test:8443/vnc%2F1") {
		t.Fatal("missing complete WebSocket address in details")
	}
	a.Press("id:detail-edit")
	if a.Find("id:transport-current").Text != "WSS" || a.Find("id:web-path").Text != "/vnc%2F1" {
		t.Fatal("editing lost gateway settings")
	}
	a.Type("id:web-path", "?token=temporary")
	a.Press("id:update-favorite")
	if !a.Exists("id:error") || strings.Contains(a.Find("id:error").Text, "temporary") || saved[0].WebPath != "/vnc%2F1" {
		t.Fatal("must reject a gateway query without echoing or saving it")
	}
	a.Clear("id:web-path")
	a.Type("id:web-path", "/other")
	a.Press("id:update-favorite")
	if saved[0].RememberPassword || saved[0].WebPath != "/other" {
		t.Fatal("changed gateway path kept previous credentials or did not save")
	}
	a.Press("id:quick-connect")
	for _, bad := range []string{"ws://user:temporary@host/", "wss://host/?token=temporary"} {
		a.Clear("id:host")
		a.Paste("id:host", core.PasteEvent{Text: bad})
		a.Press("id:favorite")
		if len(saved) != 1 || !a.Exists("id:error") || strings.Contains(a.Find("id:error").Text, "temporary") {
			t.Fatal("bad gateway address saved or reported a secret")
		}
	}
	a.Clear("id:host")
	a.Type("id:host", "ws://gateway.test/websockify")
	a.Press("id:favorite")
	if len(saved) != 2 || saved[1].Transport != "ws" || saved[1].Port != "80" || saved[1].WebPath != "/websockify" {
		t.Fatal("saving a typed gateway address did not split the URL")
	}
}

func TestKasmVNCForm(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Type("id:host", "kasm.test")
	a.Press("id:advanced")
	chooseAuth(t, a, "VNC 密码")
	a.Press("id:tls")
	a.Press("id:x11vnc-files")
	a.Press("id:separate-downloads")
	a.Type("id:password", "temporary")
	chooseTransport(t, a, "KasmVNC")
	if nsgotest.Target() == "" {
		a.Resize(320, 700)
		if a.Find("id:connection-form").Frame.Size.Width > 320 || a.Find("id:transport-current").Frame.Size.Width < 50 {
			t.Fatal("KasmVNC transport does not fit the narrow connection form")
		}
	}
	if a.Find("id:port").Text != "443" || a.Find("id:web-path").Text != "/websockify" || a.Find("id:password").Text != "" {
		t.Fatal("KasmVNC must use gateway defaults and clear a previous VNC password")
	}
	if !strings.Contains(a.Find("id:auth-hint").Text, "HTTPS Basic") || !strings.Contains(a.Find("id:transport-hint").Text, "WSS") {
		t.Fatal("missing secure login and transport hints")
	}
	for _, id := range []string{"auth-mode", "tls", "enable-files", "x11vnc-files", "separate-downloads"} {
		if a.Exists("id:" + id) {
			t.Fatal("inapplicable KasmVNC setting", id)
		}
	}
	for _, id := range []string{"import-ca", "proxy-ssh", "view-only", "auto-reconnect"} {
		if !a.Exists("id:"+id) || a.Find("id:"+id).Props.Disabled {
			t.Fatal("unavailable KasmVNC setting", id)
		}
	}
	a.Press("id:auto-reconnect")
	chooseTransport(t, a, "WS")
	if a.Find("id:port").Text != "80" || a.Find("id:web-path").Text != "" || a.Find("id:auth-current").Text != "自动协商" ||
		a.Find("id:tls").Props.Checked || a.Find("id:enable-files").Props.Checked || !a.Find("id:auto-reconnect").Props.Checked {
		t.Fatal("switching back to WS lost shared settings or restored obsolete options")
	}
	a.Press("id:enable-files")
	if a.Find("id:x11vnc-files").Props.Checked {
		t.Fatal("unexpected x11vnc option after switching back from KasmVNC")
	}
}

func TestKasmVNCWSSPath(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	const path = "/tenant%2Fblue/websockify"
	a.Type("id:host", "wss://gateway.test:8443"+path)
	a.Press("id:name")
	if a.Find("id:transport-current").Text != "WSS" || a.Find("id:web-path").Text != path {
		t.Fatal("a WSS address must default to a standard gateway")
	}
	for _, mode := range []string{"KasmVNC", "WSS"} {
		chooseTransport(t, a, mode)
		if a.Find("id:web-path").Text != path || a.Find("id:port").Text != "8443" {
			t.Fatalf("switching to %s lost the gateway path or port", mode)
		}
	}
	a.Clear("id:web-path")
	a.Type("id:web-path", "/")
	chooseTransport(t, a, "KasmVNC")
	if a.Find("id:web-path").Text != "/websockify" {
		t.Fatal("the gateway root should use the default KasmVNC path")
	}
	a.Clear("id:host")
	a.Type("id:host", "wss://other.test:9443"+path)
	a.Press("id:name")
	if a.Find("id:transport-current").Text != "KasmVNC" || a.Find("id:host").Text != "other.test" ||
		a.Find("id:port").Text != "9443" || a.Find("id:web-path").Text != path {
		t.Fatal("a typed WSS address must respect the selected KasmVNC mode")
	}
}

func TestKasmVNCDevice(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("simulated paste and in-memory device store")
	}
	var saved []app.Profile
	a := startUI(t, func(cx *core.Scope) core.Node {
		c := newDeviceCenter(cx, nil, nil)
		c.save = func(next []app.Profile) error { saved = next; return nil }
		return c.view()
	})
	a.Press("id:add-device")
	a.Type("id:name", "Kasm")
	a.Paste("id:host", core.PasteEvent{Text: "https://kasm.test:8443/"})
	if a.Find("id:transport-current").Text != "KasmVNC" || a.Find("id:port").Text != "8443" || a.Find("id:web-path").Text != "/websockify" {
		t.Fatal("KasmVNC HTTPS address was not split")
	}
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	ca := filepath.Join(t.TempDir(), "gateway.crt")
	if err := os.WriteFile(ca, fixture.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	a.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: ca}} }
	a.Press("id:advanced")
	a.Press("id:import-ca")
	a.WaitFor("id:ca-name", time.Second)
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].Transport != "kasmvnc" || saved[0].Files || saved[0].TLS || saved[0].User != "" || saved[0].CAPEM == "" {
		t.Fatal("KasmVNC did not allow saving a device for deferred login")
	}
	a.Press("role:button Kasm")
	if !a.Exists("text:HTTPS Basic") || !a.Exists("text:KasmVNC") {
		t.Fatal("device details omitted login method or transport")
	}
	a.Press("id:detail-edit")
	if a.Find("id:web-path").Text != "/websockify" || a.Exists("id:auth-mode") || !a.Exists("id:ca-name") {
		t.Fatal("missing KasmVNC device settings")
	}
	a.Clear("id:host")
	a.Paste("id:host", core.PasteEvent{Text: "wss://gateway.test:9443/tenant%2Fblue/websockify"})
	if a.Find("id:transport-current").Text != "KasmVNC" || a.Find("id:web-path").Text != "/tenant%2Fblue/websockify" {
		t.Fatal("pasting a WSS address lost the selected KasmVNC mode or path")
	}
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].Transport != "kasmvnc" || saved[0].Host != "gateway.test" ||
		saved[0].Port != "9443" || saved[0].WebPath != "/tenant%2Fblue/websockify" || saved[0].CAPEM == "" {
		t.Fatal("failed to save the KasmVNC gateway settings")
	}
	a.Press("role:button Kasm")
	a.Press("id:detail-edit")
	a.Clear("id:host")
	a.Paste("id:host", core.PasteEvent{Text: "kasmvnc://kasm.test/user%2F1/ws"})
	a.Type("id:user", "demo")
	a.Press("id:update-favorite")
	if len(saved) != 1 || saved[0].WebPath != "/user%2F1/ws" || saved[0].Port != "443" || saved[0].User != "demo" {
		t.Fatal("failed to save custom KasmVNC path")
	}
}
