package app

import (
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
)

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
