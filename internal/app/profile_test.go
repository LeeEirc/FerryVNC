package app

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func TestProfileDisplayPersistence(t *testing.T) {
	base := Profile{Host: "studio.local", Port: "5900", User: "alice", ID: "stable", RememberPassword: true}
	data, err := json.Marshal(base)
	if err != nil || bytes.Contains(data, []byte("Display")) {
		t.Fatalf("default device format changed: %s, %v", data, err)
	}
	p := base
	p.Display = display.Preferences{Quality: display.Smooth, MaxFPS: 24, Encoding: "zrle"}
	data, err = json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored Profile
	if err := json.Unmarshal(data, &restored); err != nil || restored != p {
		t.Fatalf("device round trip failed: %s, %v", data, err)
	}
	if !restored.SameLogin(base) || restored.ReviewKey() != base.ReviewKey() {
		t.Fatal("display preference changed credential or transfer identity")
	}
	if _, opt, err := restored.Connection("", ""); err != nil || opt.Display != p.Display {
		t.Fatalf("session did not inherit display preferences: %v", err)
	}
	restored.Display.MaxFPS = 100
	if restored.Validate() == nil {
		t.Fatal("saving an invalid cap")
	}
	if _, _, err := restored.Connection("", ""); err == nil {
		t.Fatal("connecting with an invalid cap")
	}
}

func TestProfileAppleDisplays(t *testing.T) {
	base := Profile{Host: "studio.local", Port: "5900", User: "alice", AppleHighPerformance: true}
	for _, n := range []int{0, 1, 2} {
		p := base
		p.AppleDisplays = n
		data, err := json.Marshal(p)
		var saved Profile
		if err != nil || json.Unmarshal(data, &saved) != nil || saved != p || saved.Validate() != nil {
			t.Fatalf("virtual display settings failed to round trip: %s, %v", data, err)
		}
		if bytes.Contains(data, []byte("AppleDisplays")) != (n != 0) {
			t.Fatalf("incorrect optional field: %s", data)
		}
		if !saved.SameLogin(base) || saved.ReviewKey() != base.ReviewKey() || (saved.favoriteKey() == base.favoriteKey()) != (n < 2) {
			t.Fatalf("unexpected device identities with %d virtual displays", n)
		}
		if _, opt, err := saved.Connection("", ""); err != nil || !opt.AppleHighPerformance || opt.AppleDisplays != n {
			t.Fatalf("lost session display count %d: %v", n, err)
		}
	}
	for _, n := range []int{-1, 3} {
		p := base
		p.AppleDisplays = n
		if _, _, err := p.Connection("", ""); err == nil || p.Validate() == nil {
			t.Fatalf("accepted invalid virtual display count %d", n)
		}
	}
}

func TestProfileAuthentication(t *testing.T) {
	var p Profile
	if err := json.Unmarshal([]byte(`{"Host":"studio","Port":"5900","TLS":true}`), &p); err != nil || p.Auth != rfb.AuthAuto || p.RememberPassword {
		t.Fatal("legacy favorite must default to automatic authentication without stored credentials", err)
	}
	key := p.ReviewKey()
	p.RememberPassword = true
	if key != p.ReviewKey() {
		t.Fatal("remembering a credential lost the pending review")
	}
	p.Auth = rfb.AuthVNC
	b, err := json.Marshal(p)
	var saved Profile
	if err != nil || json.Unmarshal(b, &saved) != nil || saved != p {
		t.Fatal("authentication settings did not round-trip", err)
	}
	_, opt, err := saved.Connection("temporary", "")
	if err != nil || !opt.RequireTLS || opt.Auth != rfb.AuthVNC {
		t.Fatal("session did not receive the saved restrictions", err)
	}
	for _, mode := range []rfb.AuthMode{"invalid", rfb.AuthRA2ne256, rfb.AuthApple} {
		p.Auth = mode
		if _, _, err := p.Connection("", ""); err == nil || p.Validate() == nil {
			t.Fatal("accepted incompatible authentication settings", mode)
		}
	}
}

func TestConnectionOptions(t *testing.T) {
	p := Profile{Host: "::1", Port: "5900", User: "dev", TLS: true, ViewOnly: true, Files: true, SeparateDownloads: true}
	address, opt, err := p.Connection("temporary", "")
	if err != nil || address != "[::1]:5900" || opt.User != p.User || opt.Password != "temporary" ||
		!opt.RequireTLS || !opt.ViewOnly || opt.Files || opt.SeparateDownloads || opt.Dial != nil {
		t.Fatal("read-only session options", err)
	}
	p.ViewOnly = false
	p.Files = false
	if p.Normalized().SeparateDownloads {
		t.Fatal("desktop-only session must have no download connection")
	}
	p.Proxy = proxy.Config{Kind: proxy.SOCKS5, Host: "gateway", Port: "1080", User: "proxy"}
	if err := p.Validate(); err != nil {
		t.Fatal("favorites must be valid without a proxy password", err)
	}
	if _, _, err := p.Connection("", ""); err == nil {
		t.Fatal("incomplete proxy credentials accepted for connection")
	}
	if _, opt, err := p.Connection("", "proxy-password"); err != nil || opt.Dial == nil {
		t.Fatal("missing proxy dialer", err)
	}
}

func TestX11VNCFilesProfile(t *testing.T) {
	p := Profile{Host: "desktop", Port: "5904", Files: true}
	data, err := json.Marshal(p)
	if err != nil || bytes.Contains(data, []byte("X11VNCFiles")) {
		t.Fatalf("default profile must keep auto detection: %s, %v", data, err)
	}
	explicit := p
	explicit.X11VNCFiles = true
	if !p.SameLogin(explicit) || p.ReviewKey() == explicit.ReviewKey() {
		t.Fatal("the file protocol must distinguish transfer reviews without changing login credentials")
	}
	data, err = json.Marshal(explicit)
	var saved Profile
	if err != nil || json.Unmarshal(data, &saved) != nil || saved != explicit {
		t.Fatal("x11vnc preference did not round-trip", err)
	}
	saved.User = "demo"
	for _, mode := range []rfb.AuthMode{
		rfb.AuthAuto, rfb.AuthVNC, rfb.AuthApple, rfb.AuthMSLogon, rfb.AuthTight,
		rfb.AuthRA2, rfb.AuthRA2_256, rfb.AuthRA2ne, rfb.AuthRA2ne256,
		rfb.AuthVeNCrypt, rfb.AuthTLSNone, rfb.AuthTLSVNC, rfb.AuthTLSPlain,
	} {
		saved.Auth, saved.TLS = mode, mode.SupportsTLS()
		_, opt, err := saved.Connection("", "")
		if err != nil || !opt.Files || !opt.X11VNCFiles || opt.RequireTLS != saved.TLS || opt.Auth != mode || opt.AcceptTLSVNC {
			t.Fatalf("lost the preference or changed the authentication policy for %q: %v", mode, err)
		}
	}
	for _, change := range []func(*Profile){
		func(p *Profile) { p.Files = false },
		func(p *Profile) { p.ViewOnly = true },
		func(p *Profile) { p.Transport = "kasmvnc" },
	} {
		q := explicit
		change(&q)
		if _, opt, err := q.Connection("", ""); err != nil || opt.X11VNCFiles {
			t.Fatalf("inapplicable file mode for %+v: %v", q, err)
		}
	}
}

func TestProfile(t *testing.T) {
	for _, host := range []string{"::1", "[::1]"} {
		addr, err := (Profile{Host: host, Port: "5900"}).Address()
		if err != nil || addr != "[::1]:5900" {
			t.Fatal(addr, err)
		}
	}
	if _, err := (Profile{Host: "host", Port: "65536"}).Address(); err == nil {
		t.Fatal("port")
	}
}

func TestProfileName(t *testing.T) {
	p := Profile{Host: "::1", Port: "5900", Files: true}
	key := p.ReviewKey()
	for _, name := range []string{"", "  "} {
		p.Name = name
		if p.DisplayName() != "[::1]:5900" || p.Normalized().Name != "" {
			t.Fatal("missing name should use the formatted address")
		}
	}
	p.Name = "  工作室  "
	if p.DisplayName() != "工作室" || p.Normalized().Name != "工作室" || p.ReviewKey() != key {
		t.Fatal("renaming a connection must preserve pending file reviews")
	}
}
