package desktop

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func chooseAuth(t *testing.T, a *nsgotest.App, label string) {
	t.Helper()
	a.Press("id:auth-mode")
	choice := "role:option " + label + " >> nth=0"
	a.ScrollIntoView(choice)
	a.Press(choice)
	a.WaitForGone("role:option "+label, time.Second)
	if got := a.Find("id:auth-current").Text; got != label {
		t.Fatalf("selected %q, got %q", label, got)
	}
}

func TestAuthenticationPicker(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	if a.Exists("id:auth-mode") {
		t.Fatal("expected the authentication controls to start collapsed")
	}
	a.Type("id:host", "studio.local")
	a.Press("id:advanced")
	if a.Find("id:auth-current").Text != "自动协商" {
		t.Fatal("new connections must negotiate automatically")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("auth-advanced")
	}
	chooseAuth(t, a, "Apple 屏幕共享")
	a.Press("id:connect")
	if !strings.Contains(a.Find("id:error").Text, "用户名") || a.Exists("id:desktop-only") || !a.Find("id:tls").Props.Disabled {
		t.Fatal("expected local Apple username validation and no incompatible TLS switch")
	}
	for _, method := range []string{"RA2", "RA2_256"} {
		chooseAuth(t, a, method)
		if !strings.Contains(a.Find("id:auth-hint").Text, "全程加密") || !a.Find("id:tls").Props.Disabled {
			t.Fatal("missing encryption hint or incompatible TLS option")
		}
	}
	chooseAuth(t, a, "RA2ne")
	chooseAuth(t, a, "RA2ne_256")
	if nsgotest.Target() != "" {
		a.Screenshot("auth-manual")
	}
	if !strings.Contains(a.Find("id:auth-hint").Text, "仅登录") || a.Exists("id:error") {
		t.Fatal("stale login error or wrong encryption hint")
	}
	chooseAuth(t, a, "VNC 密码")
	if !strings.Contains(a.Find("id:auth-hint").Text, "8 字节") {
		t.Fatal("missing VNC password hint")
	}
	a.Press("id:tls")
	a.Press("id:auth-mode")
	for _, choice := range authChoices {
		enabled := choice.mode == rfb.AuthAuto || choice.mode == rfb.AuthVNC || choice.mode == rfb.AuthVeNCrypt
		if a.Find("role:option "+choice.name+" >> nth=0").Props.Disabled == enabled {
			t.Fatalf("strict TLS should enable %q: %v", choice.name, enabled)
		}
	}
	a.ScrollIntoView("role:option VeNCrypt")
	a.Press("role:option VeNCrypt")
	a.WaitForGone("role:option VeNCrypt", time.Second)
	if hint := a.Find("id:auth-hint").Text; !strings.Contains(hint, "X.509") || !strings.Contains(hint, "系统信任") {
		t.Fatal("strict VeNCrypt certificate requirements missing", hint)
	}
	a.Press("id:advanced")
	if !a.Exists("role:button 高级选项 · VeNCrypt") {
		t.Fatal("collapsed form hid the manual preference")
	}
	a.Press("id:new")
	a.Press("id:advanced")
	if a.Find("id:auth-current").Text != "自动协商" {
		t.Fatal("manual preference leaked to a new connection")
	}
	if nsgotest.Target() == "" {
		a.Type("id:password", "九个字")
		if !strings.Contains(a.Find("id:auth-hint").Text, "8 字节") {
			t.Fatal("traditional VNC truncation is byte based")
		}
		a.Resize(320, 700)
		chooseAuth(t, a, "Apple 屏幕共享")
		a.Press("id:proxy-socks5")
		a.Press("id:separate-downloads")
		a.Press("id:auto-reconnect")
		a.Press("id:advanced")
		button := a.Find("id:advanced")
		if button.Frame.Size.Width > a.Find("id:connection-form").Frame.Size.Width-2*24 || !strings.HasPrefix(button.Props.Label, "高级选项 · Apple 屏幕共享") {
			t.Fatal("narrow window lost the authentication summary")
		}
	}
}

func TestAdditionalAuthenticationOptions(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Type("id:host", "studio.local")
	a.Press("id:advanced")
	for _, tc := range []struct {
		label, user, hint string
	}{
		{"MS-Logon", "必填", "Windows 用户名"},
		{"Tight", "可选", "VNC 密码或免登录"},
		{"TLSNone", "可选", "免登录"},
		{"TLSVNC", "可选", "8 字节"},
		{"TLSPlain", "必填", "用户名和密码"},
	} {
		chooseAuth(t, a, tc.label)
		if got := a.Find("id:user").Input.Placeholder; got != tc.user {
			t.Fatalf("%s username placeholder: %q", tc.label, got)
		}
		if !a.Find("id:tls").Props.Disabled || a.Exists("id:error") {
			t.Fatalf("%s left incompatible strict TLS or stale error visible", tc.label)
		}
		hint := a.Find("id:auth-hint").Text
		if !strings.Contains(hint, tc.hint) || strings.HasPrefix(tc.label, "TLS") && !strings.Contains(hint, "无法验证服务器身份") {
			t.Fatalf("%s missing authentication hint: %s", tc.label, hint)
		}
		if strings.Contains(hint, "GnuTLS") != (strings.HasPrefix(tc.label, "TLS") && !anontls.Available()) {
			t.Fatalf("%s unexpected runtime hint: %s", tc.label, hint)
		}
		if tc.user == "必填" {
			a.Press("id:connect")
			if !strings.Contains(a.Find("id:error").Text, "用户名") {
				t.Fatal("expected local username validation for", tc.label)
			}
		}
	}
	chooseAuth(t, a, "VeNCrypt")
	if a.Find("id:tls").Props.Disabled || !strings.Contains(a.Find("id:auth-hint").Text, "X.509") {
		t.Fatal("manual VeNCrypt must require X.509 even outside strict TLS")
	}
}

func TestAuthenticationPickerScroll(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Resize(360, 500)
	a.Press("id:advanced")
	a.ScrollIntoView("id:auth-mode")
	a.Press("id:auth-mode")
	a.ScrollIntoView("role:option TLSPlain")
	if a.Find("role:listbox").Offset.Y <= 0 {
		t.Fatal("expected the authentication options to scroll in a small window")
	}
	a.Press("role:option TLSPlain")
	if a.Find("id:auth-current").Text != "TLSPlain" {
		t.Fatal("last option unreachable")
	}
	chooseAuth(t, a, "自动协商")
}

func TestManualAuthenticationFailure(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	chooseAuth(t, a, "RA2ne_256")
	a.Press("id:connect")
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(3 * time.Second))
	peer := testpeer.New(t, nc)
	peer.Send([]byte("RFB 003.008\n"))
	peer.Want([]byte("RFB 003.008\n"))
	peer.Send([]byte{3, 1, 2, 6})
	a.WaitFor("id:error", 3*time.Second)
	if !strings.Contains(a.Find("id:error").Text, "RA2ne_256") || a.Exists("id:desktop-only") {
		t.Fatal("the server cannot meet the selected authentication requirement")
	}
}

func passwordChallenge(t *testing.T, ln net.Listener, methods ...byte) testpeer.Peer {
	t.Helper()
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	nc.SetDeadline(time.Now().Add(4 * time.Second))
	p := testpeer.New(t, nc)
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	if len(methods) == 0 {
		methods = []byte{1, 2, 130}
	}
	p.Send(append([]byte{byte(len(methods))}, methods...))
	p.Want([]byte{2})
	p.Send([]byte("test challenge 1"))
	return p
}

// Complete RFB 3.8 VNC authentication against a loopback test server.
func passwordLogin(t *testing.T, ln net.Listener, accept bool, methods ...byte) (testpeer.Peer, []byte) {
	t.Helper()
	p := passwordChallenge(t, ln, methods...)
	response := p.ReadN(16)
	if !accept {
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0})
		return p, response
	}
	acceptPassword(p)
	desktopFrame(p)
	return p, response
}

func acceptPassword(p testpeer.Peer) {
	p.Send(make([]byte, 4))
	p.Want([]byte{1})
	p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
	p.ReadN(20)                                               // SetPixelFormat
	p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4) // SetEncodings
	p.ReadN(10)                                               // Initial full update request
}

func TestQuickConnectRememberPassword(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("temporary device configuration and in-memory credentials")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	if a.Find("id:remember-password").Props.Checked || a.Exists("id:auth-mode") {
		t.Fatal("remembering a password should be optional and visible without advanced settings")
	}
	a.Type("id:password", "verified")
	a.Press("id:remember-password")
	a.Press("id:connect")
	if len(a.Secrets.Items()) != 0 {
		t.Fatal("saved a password before authentication")
	}
	first, initial := passwordLogin(t, ln, true, 2)
	a.WaitFor("id:session-info", 3*time.Second)
	a.WaitForGone("id:first-frame", 3*time.Second)
	a.WaitUntil(3*time.Second, func() bool {
		devices, err := app.LoadProfiles()
		return err == nil && len(devices) == 1 && autoLogin(devices[0])
	})
	devices, err := app.LoadProfiles()
	if err != nil || len(devices) != 1 || !autoLogin(devices[0]) || len(a.Secrets.Items()) != 1 {
		t.Fatal("quick connect did not create a device with a remembered login", err)
	}
	path, err := config.Path(app.FavoritesFile)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("verified")) {
		t.Fatal("device settings should never contain a password", err)
	}
	first.Close()
	a.WaitFor("id:connect", 3*time.Second)
	a.Press("id:show-favorites")
	a.Press("id:device-connect-" + devices[0].ID)
	second, again := passwordLogin(t, ln, true, 2)
	defer second.Close()
	a.WaitFor("id:session-info", 3*time.Second)
	if !bytes.Equal(initial, again) {
		t.Fatal("the quick connection did not reuse its verified password")
	}
}

func TestRememberedLogin(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use a temporary favorites folder in the headless process")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	chooseAuth(t, a, "VNC 密码")
	a.Press("id:favorite")
	a.Press("id:remember-password")
	a.Press("id:show-favorites")
	a.Press("role:button " + ln.Addr().String())
	a.Press("id:detail-connect")
	saved, err := app.LoadProfiles()
	if err != nil || len(saved) != 1 || saved[0].Auth != rfb.AuthVNC || !saved[0].RememberPassword || a.Find("id:auth-current").Text != "VNC 密码" {
		t.Fatal("favorite lost its authentication settings", err)
	}
	a.Type("id:password", "invalid")
	a.Press("id:connect")
	bad, rejected := passwordLogin(t, ln, false)
	a.WaitFor("id:error", 3*time.Second)
	bad.Close()
	if !strings.Contains(a.Find("id:error").Text, "认证失败") || a.Exists("id:desktop-only") || len(a.Secrets.Items()) != 0 {
		t.Fatal("a rejected password should not be saved")
	}
	var first []byte
	for i := range 2 {
		if i == 0 {
			a.Type("id:password", "verified")
		}
		a.Press("id:connect")
		peer, response := passwordLogin(t, ln, true)
		a.WaitFor("id:session-info", 3*time.Second)
		a.WaitForGone("id:first-frame", 3*time.Second)
		a.WaitUntil(3*time.Second, func() bool { return len(a.Secrets.Items()) == 1 })
		if i == 0 {
			first = response
		}
		if bytes.Equal(rejected, response) || !bytes.Equal(first, response) || len(a.Secrets.Items()) != 1 {
			t.Fatal("blank input did not reuse the accepted password")
		}
		withSessionInfo(a, func() {
			if a.Find("id:authentication").Text != "VNC 密码" || a.Find("id:protocol").Text != "RFB 3.8" || a.Exists("id:server-extension") {
				t.Fatal("wrong authentication or protocol details")
			}
		})
		peer.Close()
		a.WaitFor("id:connect", 3*time.Second)
	}
	a.Type("id:user", "different")
	if a.Exists("id:remember-password") {
		t.Fatal("changed account still associated with the saved credential")
	}
	a.Clear("id:user")
	a.Press("id:remember-password")
	a.WaitUntil(2*time.Second, func() bool { return len(a.Secrets.Items()) == 0 })
}
