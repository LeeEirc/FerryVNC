package launch

import (
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
)

func TestParseTargets(t *testing.T) {
	for _, tc := range []struct {
		args             []string
		host, port, user string
	}{
		{[]string{"workstation"}, "workstation", "5900", ""},
		{[]string{"192.0.2.1:5901", "--username", "alice"}, "192.0.2.1", "5901", "alice"},
		{[]string{"--username=用户", "host", "--port=5902"}, "host", "5902", "用户"},
		{[]string{"--host", "host", "--port", "65535"}, "host", "65535", ""},
		{[]string{"--host=::1"}, "::1", "5900", ""},
		{[]string{"[::1]", "--port", "1234"}, "::1", "1234", ""},
		{[]string{"[fe80::1%en0]:5901"}, "fe80::1%en0", "5901", ""},
		{[]string{"ferryvnc://host"}, "host", "5900", ""},
		{[]string{"FerryVNC://host:5901/"}, "host", "5901", ""},
		{[]string{"ferryvnc://a%40example.org@[::1]:5950"}, "::1", "5950", "a@example.org"},
		{[]string{"ferryvnc://host/?username=%E7%94%A8%E6%88%B7"}, "host", "5900", "用户"},
	} {
		r, err := Parse(tc.args, nil)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		want := app.Profile{Host: tc.host, Port: tc.port, User: tc.user, Files: true}
		if r != (Request{Profile: want}) {
			t.Errorf("%v: unexpected connection settings", tc.args)
		}
		saved := want
		saved.ID, saved.RememberPassword, saved.LastConnected = "id", true, 1
		if p, err := r.Resolve([]app.Profile{saved}); err != nil || p != want {
			t.Errorf("%v: direct endpoint must not reuse a saved profile: %v", tc.args, err)
		}
	}
}

func TestLaunchPasswords(t *testing.T) {
	never := func(string) (string, bool) {
		t.Fatal("unexpected environment lookup")
		return "", false
	}
	if r, err := Parse(nil, never); err != nil || r != (Request{}) {
		t.Fatal("empty arguments should open the device center")
	}
	for _, arg := range []string{"-h", "--help"} {
		if _, err := Parse([]string{arg}, never); !errors.Is(err, flag.ErrHelp) {
			t.Fatal("help", err)
		}
	}
	if r, err := Parse([]string{"ferryvnc://user@host:5900"}, never); err != nil || r.HasPassword {
		t.Fatal("link received an environment password", err)
	}
	for _, value := range []string{"", " a=b c ", "--value", "用户!#%@"} {
		r, err := Parse([]string{"host", "--password=" + value}, never)
		if err != nil || !r.HasPassword || r.Password != value {
			t.Fatal("explicit password must override the environment unchanged", err)
		}
	}
	for _, args := range [][]string{{"host:5900"}, {"--host", "host"}, {"--device", "设备"}} {
		r, err := Parse(args, func(key string) (string, bool) {
			if key != "FERRYVNC_PASSWORD" {
				t.Fatalf("unexpected environment variable %q", key)
			}
			return "from environment", true
		})
		if err != nil || !r.HasPassword || r.Password != "from environment" {
			t.Fatal("environment password missing", err)
		}
	}
}

func TestAcceptTLSVNC(t *testing.T) {
	for _, args := range [][]string{
		{"--accept-tlsvnc", "host:5900"},
		{"--host", "host", "--accept-tlsvnc"},
		{"--device", "设备", "--accept-tlsvnc"},
	} {
		lookup := func(key string) (string, bool) {
			if key != "FERRYVNC_PASSWORD" {
				t.Fatalf("unexpected environment lookup %q", key)
			}
			return "from environment", true
		}
		r, err := Parse(args, lookup)
		if err != nil || !r.AcceptTLSVNC || !r.HasPassword || r.Password != "from environment" {
			t.Fatalf("%v: missing TLSVNC consent or password: %v", args, err)
		}
		want := app.Profile{Host: "host", Port: "5900", Files: true}
		if args[0] == "--device" {
			want.ID, want.Name, want.TLS = "id", "设备", true
		}
		if p, err := r.Resolve([]app.Profile{want}); err != nil || p != want {
			t.Errorf("%v: TLSVNC consent changed profile settings: %v", args, err)
		}
	}
	r, err := Parse([]string{"host", "--password=--accept-tlsvnc"}, nil)
	if err != nil || r.AcceptTLSVNC || r.Password != "--accept-tlsvnc" {
		t.Fatal("password value was interpreted as TLSVNC consent", err)
	}
}

func TestResolveDevice(t *testing.T) {
	saved := app.Profile{
		ID: "id", Name: "办公室", Host: "host", Port: "5900", User: "alice",
		TLS: true, ViewOnly: true, RememberPassword: true, AutoReconnect: true,
		Proxy: proxy.Config{Kind: proxy.SOCKS5, Host: "jump", Port: "1080"},
	}
	profiles := []app.Profile{saved}
	r, err := Parse([]string{"--device", "办公室"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := r.Resolve(profiles); err != nil || p != saved {
		t.Fatal("saved login settings changed", err)
	}
	r, err = Parse([]string{"--password", "transient", "--device=id"}, nil)
	if err != nil || !r.HasPassword || r.Password != "transient" {
		t.Fatal("device password", err)
	}
	want := saved
	want.RememberPassword = false
	if p, err := r.Resolve(profiles); err != nil || p != want || profiles[0] != saved {
		t.Fatal("explicit password must never be saved or change device settings", err)
	}
	other := saved
	other.ID = "other"
	profiles = append(profiles, other)
	for _, name := range []string{"办公室", "办公", "unknown"} {
		if _, err := (Request{Device: name}).Resolve(profiles); err == nil {
			t.Fatal("accepted ambiguous, partial or absent device name")
		}
	}
	profiles[0].Name = "other"
	if p, err := (Request{Device: "other"}).Resolve(profiles); err != nil || p != other {
		t.Fatal("exact device ID should win over a name", err)
	}
}

func TestInvalidRequests(t *testing.T) {
	never := func(string) (string, bool) {
		t.Fatal("invalid requests should not read credentials")
		return "", false
	}
	for i, args := range [][]string{
		{""}, {"--host"}, {"--port", "5900"}, {"--password", "secret"},
		{"--device", ""}, {"--device", "id", "host"}, {"--device=id", "--username=bob"},
		{"--device", "id", "--port", "5900"}, {"one", "two"}, {"host", "--host", "host"},
		{"host", "--password-stdin"}, {"--secret"}, {"host", "--password=secret", "--password=other"},
		{"--accept-tlsvnc"}, {"host", "--accept-tlsvnc", "--accept-tlsvnc"},
		{"host", "--accept-tlsvnc="}, {"host", "--accept-tlsvnc=false"}, {"host", "--accept-tlsvnc", "true"},
		{"ferryvnc://host", "--accept-tlsvnc"}, {"--accept-tlsvnc", "ferryvnc://host"},
		{"ferryvnc://host?accept-tlsvnc=1"}, {"ferryvnc://host?username=alice&accept-tlsvnc=true"},
		{"host:0"}, {"host:65536"}, {"host:"}, {":5900"}, {"host:1", "--port", "2"},
		{"[::1"}, {"[host]"}, {"some host"}, {"host/path"}, {"foo:secret@host"},
		{"host", "--username", "secret\n"}, {"ferryvnc://host", "--password=secret"},
		{"--host", "ferryvnc://host"}, {"vnc://secret@host"}, {"ferryvnc://"},
		{"ferryvnc://alice:secret@host"}, {"ferryvnc://alice:@host"}, {"ferryvnc://host:secret"},
		{"ferryvnc://host?password=secret"}, {"ferryvnc://host/?device=id"},
		{"ferryvnc://host?username=a&username=b"}, {"ferryvnc://a@host?username=b"},
		{"ferryvnc://host?username=%0Asecret"}, {"ferryvnc://host?username=%zzsecret"},
		{"ferryvnc://host?username=secret;password=value"}, {"ferryvnc://host/secret"},
		{"ferryvnc://host#secret"}, {"ferryvnc://::1"}, {"ferryvnc://[::1]:65536"},
	} {
		r, err := Parse(args, never)
		if err == nil || strings.Contains(err.Error(), "secret") || r != (Request{}) {
			t.Errorf("invalid input %d accepted or disclosed", i)
		}
	}
}
