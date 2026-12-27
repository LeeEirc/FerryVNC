package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func TestPasswordAccount(t *testing.T) {
	p := Profile{
		Host: "[2001:db8::1]", Port: "5900", User: "Viewer",
		Proxy: proxy.Config{Kind: proxy.SSH, Host: "gateway.example", Port: "22", User: "dev", KeyFile: "client.key"},
	}
	key := passwordAccount(p)
	if key == "" || strings.Contains(key, "Viewer") || strings.Contains(key, "gateway.example") {
		t.Fatal("expected an opaque account")
	}
	alias := p
	alias.Host, alias.Port, alias.Name = " 2001:0db8::1 ", "05900", "收藏"
	alias.Proxy.Host, alias.Proxy.Port = "Gateway.Example", "022"
	alias.Files, alias.AutoReconnect, alias.SeparateDownloads, alias.RememberPassword = true, true, true, true
	if passwordAccount(alias) != key {
		t.Fatal("equivalent endpoints and unrelated options should share a password")
	}
	for name, change := range map[string]func(*Profile){
		"host":       func(p *Profile) { p.Host = "other" },
		"port":       func(p *Profile) { p.Port = "5901" },
		"user":       func(p *Profile) { p.User = "viewer" },
		"auth":       func(p *Profile) { p.Auth = rfb.AuthVNC },
		"TLS":        func(p *Profile) { p.TLS = true },
		"direct":     func(p *Profile) { p.Proxy = proxy.Config{} },
		"proxy kind": func(p *Profile) { p.Proxy.Kind = proxy.SOCKS5 },
		"proxy host": func(p *Profile) { p.Proxy.Host = "other" },
		"proxy port": func(p *Profile) { p.Proxy.Port = "2222" },
		"proxy user": func(p *Profile) { p.Proxy.User = "Dev" },
		"proxy key":  func(p *Profile) { p.Proxy.KeyFile = "other.key" },
	} {
		other := p
		change(&other)
		if passwordAccount(other) == key {
			t.Errorf("%s changed without changing the account", name)
		}
	}
}

type memoryPasswords map[string]string

func (s memoryPasswords) Get(account string) (string, bool, error) {
	if s == nil {
		return "", false, errors.New("unavailable")
	}
	value, ok := s[account]
	return value, ok, nil
}

func (s memoryPasswords) Set(account, value string) error {
	if s == nil {
		return errors.New("unavailable")
	}
	s[account] = value
	return nil
}

func (s memoryPasswords) Delete(account string) error {
	if s == nil {
		return errors.New("unavailable")
	}
	delete(s, account)
	return nil
}

func TestPasswordMemoryStore(t *testing.T) {
	store := memoryPasswords{}
	p := Profile{Host: "desktop.example", Port: "5900", RememberPassword: true}
	off := p
	off.RememberPassword = false
	vnc := rfb.Negotiation{SecurityType: 2}
	if _, err := p.LoadPassword(store, vnc); err == nil {
		t.Fatal("missing password must prompt for manual input")
	}
	if err := p.SavePassword(store, "first", vnc); err != nil || len(store) != 1 {
		t.Fatal("password was not saved to the in-memory store", err)
	}
	if password, err := off.LoadPassword(store, vnc); password != "" || err != nil {
		t.Fatal("an opted-out favorite must not read a shared password")
	}
	for _, method := range []uint32{6, 30, 261, 262} {
		password, err := p.LoadPassword(store, rfb.Negotiation{SecurityType: method})
		if password != "" || err == nil || !strings.Contains(err.Error(), "认证方式已变化") {
			t.Fatal("reusing a password after a method change must require manual entry")
		}
	}
	for _, n := range []uint32{0, 1, 260} { // no negotiation, None, X509None
		if err := p.SavePassword(store, "unused", rfb.Negotiation{SecurityType: n}); err != nil {
			t.Fatal(err)
		}
	}
	if p.SavePassword(store, "", vnc) != nil || off.SavePassword(store, "unused", vnc) != nil || off.ForgetPassword(store, nil) != nil {
		t.Fatal("expected a no-op")
	}
	alias := p
	alias.Name = "工作室"
	if err := p.ForgetPassword(store, []Profile{alias}); err != nil {
		t.Fatal(err)
	}
	if password, err := alias.LoadPassword(store, vnc); password != "first" || err != nil {
		t.Fatal("shared password was overwritten or removed")
	}
	tls := rfb.Negotiation{SecurityType: 261}
	if err := alias.SavePassword(store, "updated", tls); err != nil {
		t.Fatal(err)
	}
	if password, err := alias.LoadPassword(store, tls); password != "updated" || err != nil {
		t.Fatal("a successful new login must update the method and password together")
	}
	if password, err := alias.LoadPassword(store, vnc); password != "" || err == nil {
		t.Fatal("a stored TLS credential must not be used for ordinary VNC")
	}
	ra := rfb.Negotiation{SecurityType: 130, RA2Subtype: 1}
	if err := alias.SavePassword(store, "updated", ra); err != nil {
		t.Fatal(err)
	}
	ra.RA2Subtype = 2
	if password, err := alias.LoadPassword(store, ra); password != "" || err == nil {
		t.Fatal("a different RA2 login must not receive the stored password")
	}
	if err := store.Set(passwordAccount(alias), "invalid"); err != nil {
		t.Fatal(err)
	}
	if password, err := alias.LoadPassword(store, tls); password != "" || err == nil {
		t.Fatal("a malformed entry must require manual input")
	}
	if err := alias.ForgetPassword(store, []Profile{off}); err != nil || len(store) != 0 {
		t.Fatal("last opted-in favorite left a password behind", err)
	}
}

func TestPasswordNegotiatedMethod(t *testing.T) {
	store := memoryPasswords{}
	p := Profile{Host: "desktop.example", Port: "5900", User: "viewer", RememberPassword: true}
	methods := []rfb.Negotiation{
		{SecurityType: 2},
		{SecurityType: 2, Tight: true},
		{SecurityType: 2, VeNCrypt: true},
		{SecurityType: 258, VeNCrypt: true}, // TLSVNC
		{SecurityType: 259, VeNCrypt: true}, // TLSPlain
		{SecurityType: 261, VeNCrypt: true}, // X509VNC
		{SecurityType: 113}, {SecurityType: 118}, {SecurityType: 119}, {SecurityType: 0xfffffffa},
	}
	for _, saved := range methods {
		if err := p.SavePassword(store, "example", saved); err != nil {
			t.Fatal(err)
		}
		for _, current := range methods {
			password, err := p.LoadPassword(store, current)
			if current == saved {
				if err != nil || password != "example" {
					t.Fatalf("failed to restore %+v: %v", current, err)
				}
			} else if err == nil || password != "" {
				t.Fatalf("reused a password from %+v for %+v", saved, current)
			}
		}
	}
	for _, n := range []rfb.Negotiation{{SecurityType: 1, Tight: true}, {SecurityType: 257, VeNCrypt: true}} {
		if password, err := p.LoadPassword(store, n); password != "" || err != nil {
			t.Fatalf("requested a password for %+v", n)
		}
	}
}

func TestPasswordUnavailable(t *testing.T) {
	var store memoryPasswords
	p := Profile{Host: "desktop.example", Port: "5900", RememberPassword: true}
	_, readErr := p.LoadPassword(store, rfb.Negotiation{SecurityType: 2})
	writeErr := p.SavePassword(store, "secret", rfb.Negotiation{SecurityType: 2})
	if p.CanUseSavedPassword() {
		t.Fatal("a failed write should require manual login")
	}
	for _, err := range []error{readErr, writeErr, p.ForgetPassword(store, nil)} {
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), p.Host) {
			t.Fatal("expected a private error for an unavailable system store")
		}
	}
}

func TestPasswordPending(t *testing.T) {
	p := Profile{Host: "test.example", Port: "5900", RememberPassword: true, LastConnected: 100}
	ready := p
	p.PasswordPending = true
	if p.ReviewKey() != ready.ReviewKey() || p.CanUseSavedPassword() || !ready.CanUseSavedPassword() {
		t.Fatal("only a completed write should enable saved login, without changing the review key")
	}
	store := memoryPasswords{}
	vnc := rfb.Negotiation{SecurityType: 2}
	if err := ready.SavePassword(store, "shared", vnc); err != nil {
		t.Fatal(err)
	}
	if got, err := p.LoadPassword(store, vnc); err != nil || got != "" {
		t.Fatal("a pending device reused another device's password")
	}
	if err := p.SavePassword(store, "unused", rfb.Negotiation{SecurityType: 1}); err != nil || p.CanUseSavedPassword() {
		t.Fatal("a login without authentication should leave the request pending")
	}
	if err := p.SavePassword(store, "verified", vnc); err != nil || !p.CanUseSavedPassword() {
		t.Fatal("a successful password login should complete the request")
	}
}
