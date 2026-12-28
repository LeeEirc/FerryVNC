package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWebProfiles(t *testing.T) {
	tcp := Profile{Host: "::1", Port: "443"}
	secure := tcp
	secure.Transport = "wss"
	secure.WebPath = "/desktop%2Fteam"
	for _, p := range []Profile{tcp, secure} {
		addr, opt, err := p.Connection("", "")
		if err != nil || addr != "[::1]:443" || opt.Web.Transport != p.Transport || opt.RequireTLS {
			t.Fatal(addr, err)
		}
	}
	for _, p := range []Profile{tcp, {Host: "::1", Port: "443", Transport: "ws", WebPath: secure.WebPath}, {Host: "::1", Port: "443", Transport: "wss", WebPath: "/other"}} {
		if p.SameLogin(secure) {
			t.Error("gateway credential scope")
		}
	}
	secure.WebQuery = "route=private"
	if secure.DisplayAddress() != "wss://[::1]:443/desktop%2Fteam" {
		t.Error(secure.DisplayAddress())
	}
	encoded, err := json.Marshal(secure)
	if err != nil || strings.Contains(string(encoded), "private") {
		t.Error("query persisted")
	}
	for _, p := range []Profile{{Transport: "bad"}, {WebPath: "/route"}, {Transport: "ws", WebPath: "no-slash"}, {Transport: "wss", WebPath: "/a?b"}, {Transport: "ws", WebPath: "/a%0a"}} {
		p.Host, p.Port = "host", "80"
		if p.Validate() == nil {
			t.Errorf("accepted %q %q", p.Transport, p.WebPath)
		}
	}
}
