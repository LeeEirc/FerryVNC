package launch

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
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

func TestX11VNCFilesOption(t *testing.T) {
	for _, target := range []string{"desktop:5904", "wss://desktop/websockify"} {
		r, err := Parse([]string{"--x11vnc-files", target}, nil)
		if err != nil || !r.Profile.Files || !r.Profile.X11VNCFiles || r.AcceptTLSVNC || r.Profile.TLS {
			t.Fatalf("unexpected options for %s: %+v %v", target, r, err)
		}
	}
	for _, args := range [][]string{
		{"desktop", "--x11vnc-files=true"}, {"--x11vnc-files", "desktop", "--x11vnc-files"},
		{"ferryvnc://desktop?x11vnc-files=true"}, {"ferryvnc://desktop", "--x11vnc-files"},
		{"kasmvnc://desktop", "--x11vnc-files"},
	} {
		if r, err := Parse(args, nil); err == nil || r != (Request{}) {
			t.Errorf("accepted invalid file option: %v", args)
		}
	}
	r, err := Parse([]string{"--device", "desktop", "--x11vnc-files", "--accept-tlsvnc"}, nil)
	if err != nil || !r.AcceptTLSVNC {
		t.Fatal("device launch did not preserve separate TLS consent", err)
	}
	devices := []app.Profile{{ID: "desktop", Host: "desktop", Port: "5904", Files: true}}
	p, err := r.Resolve(devices)
	if err != nil || !p.X11VNCFiles || devices[0].X11VNCFiles {
		t.Fatal("x11vnc preference must apply only to the launched copy", err)
	}
	devices[0].Auth = rfb.AuthTight
	if p, err := r.Resolve(devices); err != nil || !p.X11VNCFiles || p.Auth != rfb.AuthTight {
		t.Fatal("file mode must be independent of the device authentication method", err)
	}
	devices[0].ViewOnly = true
	if _, err := r.Resolve(devices); err == nil {
		t.Fatal("x11vnc option should not override a read-only device")
	}
	devices[0].ViewOnly, devices[0].Files = false, false
	if _, err := r.Resolve(devices); err == nil {
		t.Fatal("x11vnc option should not enable file transfer on a desktop-only device")
	}
}

func TestAppleHighPerformanceOption(t *testing.T) {
	const option = "--apple-high-performance"
	r, err := Parse([]string{option, "studio.local", "--username", "alice", "--encoding=tight"}, nil)
	if err != nil || !r.Profile.AppleHighPerformance || r.Profile.User != "alice" ||
		r.Profile.Display.Encoding != "tight" || r.Profile.Auth != rfb.AuthAuto || r.AcceptTLSVNC {
		t.Fatalf("unexpected Apple launch options: %+v, %v", r, err)
	}
	for _, args := range [][]string{
		{"studio", option + "=true"}, {option, "studio", option},
		{"ferryvnc://studio?apple-high-performance=true"}, {"ferryvnc://studio", option},
	} {
		if r, err := Parse(args, nil); err == nil || r != (Request{}) {
			t.Errorf("accepted invalid Apple option: %v", args)
		}
	}
	r, err = Parse([]string{"--device", "studio", option}, nil)
	if err != nil {
		t.Fatal(err)
	}
	device := app.Profile{ID: "studio", Host: "studio.local", Port: "5900"}
	for _, saved := range []app.Profile{
		device,
		{ID: device.ID, Host: device.Host, Port: "443", Transport: "wss", WebPath: "/vnc"},
		{ID: device.ID, Host: device.Host, Port: device.Port, TLS: true, Auth: rfb.AuthVeNCrypt},
		{ID: device.ID, Host: device.Host, Port: device.Port, Proxy: proxy.Config{Kind: proxy.SOCKS5, Host: "proxy.local", Port: "1080"}},
	} {
		devices := []app.Profile{saved}
		want := saved
		want.AppleHighPerformance = true
		if got, err := r.Resolve(devices); err != nil || got != want || devices[0] != saved {
			t.Fatalf("Apple override changed saved settings or fallback route: %+v, %v", got, err)
		}
	}
	r, err = Parse([]string{"--device", "studio"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	device.AppleHighPerformance = true
	if got, err := r.Resolve([]app.Profile{device}); err != nil || got != device {
		t.Fatalf("saved Apple preference was reset: %+v, %v", got, err)
	}
}

func TestAppleDisplaysOption(t *testing.T) {
	const mode, count = "--apple-high-performance", "--apple-displays"
	r, err := Parse([]string{"studio", count, "2", mode, "--encoding=tight"}, nil)
	if err != nil || !r.Profile.AppleHighPerformance || r.Profile.AppleDisplays != 2 || r.Profile.Display.Encoding != "tight" {
		t.Fatalf("unexpected Apple display options: %+v, %v", r, err)
	}
	for _, args := range [][]string{
		{"studio", count, "2"}, {"studio", count + "=1"},
		{"studio", mode, count}, {"studio", mode, count + "=0"}, {"--device", "studio", count + "=3"},
		{"studio", mode, count + "=01"}, {"studio", mode, count + "=1", count, "2"},
		{"ferryvnc://studio?apple-displays=2"}, {"ferryvnc://studio", mode, count, "2"},
	} {
		if r, err := Parse(args, nil); err == nil || r != (Request{}) {
			t.Errorf("accepted invalid display option: %v", args)
		}
	}
	base := app.Profile{ID: "studio", Host: "studio.local", Port: "5900"}
	devices := []app.Profile{base}
	r, err = Parse([]string{"--device", base.ID, count + "=2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(devices); err == nil || devices[0] != base {
		t.Fatal("display count alone enabled high performance mode")
	}
	explicit, err := Parse([]string{"--device", base.ID, mode, count, "2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := explicit.Resolve(devices); err != nil || !p.AppleHighPerformance || p.AppleDisplays != 2 || devices[0] != base {
		t.Fatal("explicit opt-in must apply to the launch copy only", err)
	}
	devices[0].AppleHighPerformance = true
	if p, err := r.Resolve(devices); err != nil || p.AppleDisplays != 2 || devices[0].AppleDisplays != 0 {
		t.Fatal("existing high performance opt-in was not used for this launch", err)
	}
	devices[0].AppleDisplays = 2
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"--device", base.ID}, 2},
		{[]string{"--device", base.ID, mode, count, "1"}, 1},
	} {
		r, err := Parse(tc.args, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := r.Resolve(devices); err != nil || p.AppleDisplays != tc.want || devices[0].AppleDisplays != 2 {
			t.Fatalf("device override %q: %d, %v", tc.args, p.AppleDisplays, err)
		}
	}
}

func TestWebSocketCommand(t *testing.T) {
	const query = "token=a%2Fb%3D%3D&route=one+two&route=three"
	for _, tc := range []struct {
		args []string
		want app.Profile
	}{
		{[]string{"ws://gateway"}, app.Profile{Host: "gateway", Port: "80", Transport: "ws", WebPath: "/"}},
		{[]string{"wss://example.org/vnc%2F1?" + query, "--username", "alice"},
			app.Profile{Host: "example.org", Port: "443", User: "alice", Transport: "wss", WebPath: "/vnc%2F1", WebQuery: query}},
		{[]string{"--host", "ws://[::1]:6080/websockify"}, app.Profile{Host: "::1", Port: "6080", Transport: "ws", WebPath: "/websockify"}},
		{[]string{"--username=bob", "--host=WSS://gateway:8443/desktop%20one"},
			app.Profile{Host: "gateway", Port: "8443", User: "bob", Transport: "wss", WebPath: "/desktop%20one"}},
	} {
		tc.want.Files = true
		r, err := Parse(tc.args, func(key string) (string, bool) {
			return "env", key == "FERRYVNC_PASSWORD"
		})
		if err != nil || r != (Request{Profile: tc.want, HasPassword: true, Password: "env"}) {
			t.Fatalf("WebSocket target or password changed: %v", err)
		}
		if p, err := r.Resolve(nil); err != nil || p != tc.want {
			t.Fatalf("WebSocket address lost when resolving the request: %v", err)
		}
	}
	r, err := Parse([]string{"wss://gateway/vnc", "--accept-tlsvnc", "--password=override"}, func(string) (string, bool) {
		t.Fatal("explicit override should skip the environment")
		return "", false
	})
	if err != nil || !r.AcceptTLSVNC || !r.HasPassword || r.Password != "override" {
		t.Fatal("missing WebSocket CLI options", err)
	}
}

func TestWebSocketLinks(t *testing.T) {
	never := func(string) (string, bool) {
		t.Fatal("external links must not inherit credentials")
		return "", false
	}
	for _, tc := range []struct {
		link string
		want app.Profile
	}{
		{"ferryvnc://gateway?transport=ws", app.Profile{Host: "gateway", Port: "80", Transport: "ws", WebPath: "/"}},
		{"ferryvnc://alice@gateway/websockify?transport=wss", app.Profile{Host: "gateway", Port: "443", User: "alice", Transport: "wss", WebPath: "/websockify"}},
		{"ferryvnc://[::1]:6080/a%2fb?username=alice%40lab&transport=ws",
			app.Profile{Host: "::1", Port: "6080", User: "alice@lab", Transport: "ws", WebPath: "/a%2fb"}},
	} {
		tc.want.Files = true
		r, err := Parse([]string{tc.link}, never)
		if err != nil || r != (Request{Profile: tc.want}) {
			t.Errorf("%s: expected an independent temporary WebSocket connection: %v", tc.link, err)
		}
	}
}

func TestKasmVNCCommand(t *testing.T) {
	for _, tc := range []struct {
		args                   []string
		host, port, user, path string
	}{
		{[]string{"--protocol", "kasmvnc", "https://desktop.example.com", "--username", "alice"},
			"desktop.example.com", "443", "alice", "/websockify"},
		{[]string{"--host=https://desktop:8443/", "--protocol=kasmvnc"},
			"desktop", "8443", "", "/websockify"},
		{[]string{"wss://[::1]:8443/proxy/a%2Fb/websockify", "--protocol=kasmvnc"},
			"::1", "8443", "", "/proxy/a%2Fb/websockify"},
		{[]string{"kasmvnc://desktop:6901/websockify"}, "desktop", "6901", "", "/websockify"},
		{[]string{"kasmvnc://desktop"}, "desktop", "443", "", "/websockify"},
	} {
		want := app.Profile{Transport: "kasmvnc", Host: tc.host, Port: tc.port, WebPath: tc.path, User: tc.user}
		r, err := Parse(tc.args, func(key string) (string, bool) {
			return "test", key == "FERRYVNC_PASSWORD"
		})
		if err != nil || r != (Request{Profile: want, Password: "test", HasPassword: true}) {
			t.Errorf("incorrect KasmVNC endpoint or launch options for %q: %v", tc.args, err)
		}
	}
	r, err := Parse([]string{"--protocol=kasmvnc", "https://desktop", "--password=test"}, func(string) (string, bool) {
		t.Fatal("explicit KasmVNC password should override the environment")
		return "", false
	})
	if err != nil || !r.HasPassword || r.Password != "test" {
		t.Fatal("explicit KasmVNC password was lost", err)
	}
}

func TestKasmVNCLinks(t *testing.T) {
	for _, tc := range []struct {
		link       string
		port, path string
	}{
		{"ferryvnc://alice@desktop?transport=kasmvnc", "443", "/websockify"},
		{"ferryvnc://desktop:6901/proxy%2F1/websockify?transport=kasmvnc&username=alice", "6901", "/proxy%2F1/websockify"},
	} {
		r, err := Parse([]string{tc.link}, func(string) (string, bool) {
			t.Fatal("external KasmVNC launch read the environment")
			return "", false
		})
		want := app.Profile{Transport: "kasmvnc", Host: "desktop", Port: tc.port, WebPath: tc.path, User: "alice"}
		if err != nil || r != (Request{Profile: want}) {
			t.Errorf("incorrect KasmVNC link handling for %s: %v", tc.link, err)
		}
	}
}

func TestDirectCAFile(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	leaf := server.Certificate()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	file := filepath.Join(t.TempDir(), "test CA.pem")
	if err := os.WriteFile(file, cert, 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"--device=id", "ws://desktop", "ferryvnc://desktop", "ferryvnc://desktop?transport=wss"} {
		if r, err := Parse([]string{target, "--ca-file", file}, nil); err == nil || r != (Request{}) {
			t.Errorf("unexpected CA override on %s", target)
		}
	}
	for _, tc := range []struct {
		args   []string
		data   []byte
		rfbTLS bool
	}{
		{[]string{"127.0.0.1:5901", "--ca-file", file}, cert, true},
		{[]string{"--host", "127.0.0.1", "--username", "ferry", "--ca-file=" + file}, leaf.Raw, true},
		{[]string{"wss://127.0.0.1/websockify", "--ca-file", file}, cert, false},
		{[]string{"--ca-file=" + file, "--protocol", "kasmvnc", "https://127.0.0.1"}, leaf.Raw, false},
		{[]string{"kasmvnc://127.0.0.1", "--ca-file", file}, cert, false},
	} {
		if err := os.WriteFile(file, tc.data, 0600); err != nil {
			t.Fatal(err)
		}
		r, err := Parse(tc.args, nil)
		if err != nil || r.Profile.CAPEM != string(cert) || r.Profile.TLS != tc.rfbTLS || r.Profile.ID != "" {
			t.Fatal("unexpected CA or RFB TLS requirement", err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		_, opt, err := r.Profile.Connection("", "")
		if err != nil || opt.RequireTLS != tc.rfbTLS || opt.TLS == nil || opt.TLS.RootCAs == nil || opt.TLS.InsecureSkipVerify {
			t.Fatal("certificate verification is not configured", err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "127.0.0.1", Roots: opt.TLS.RootCAs}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectCAFileRejected(t *testing.T) {
	never := func(string) (string, bool) {
		t.Fatal("invalid CA options must not trigger a credential lookup")
		return "", false
	}
	dir := t.TempDir()
	bad := filepath.Join(dir, "secret.pem")
	if err := os.WriteFile(bad, []byte("secret test data"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := Parse([]string{"desktop", "--ca-file", bad, "--accept-tlsvnc"}, never); err == nil ||
		!strings.Contains(err.Error(), "--accept-tlsvnc") || r != (Request{}) {
		t.Error("conflicting TLS options should fail before reading the CA")
	}
	for _, path := range []string{filepath.Join(dir, "secret-missing.pem"), bad} {
		r, err := Parse([]string{"wss://gateway", "--ca-file", path}, never)
		if err == nil || strings.Contains(err.Error(), "secret") || r != (Request{}) {
			t.Error("missing or malformed CA accepted or path disclosed")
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
		{"ws://"}, {"wss:///path"}, {"ws://::1"}, {"wss://[host]/path"}, {"wss://gateway:"},
		{"ws://gateway/path", "--port", "9000"}, {"--host=wss://gateway:443/path", "--port=443"},
		{"wss://alice:secret@gateway/path"}, {"ws://alice@gateway/path"}, {"ws://gateway/path#secret"},
		{"wss://gateway/%zzsecret"}, {"ws://gateway/path?token=%zzsecret"}, {"wss://gateway?Password=secret"},
		{"wss://gateway/websockify", "--device=other"}, {"--host", "ferryvnc://gateway?transport=ws"},
		{"ferryvnc://gateway?transport=ws", "--password=secret"}, {"ferryvnc://gateway?transport="},
		{"ferryvnc://gateway?transport=wss&transport=ws"}, {"ferryvnc://gateway?transport=http"},
		{"ferryvnc://gateway?transport=wss&password=secret"}, {"ferryvnc://gateway?transport=wss&token=secret"},
		{"ferryvnc://gateway?transport=ws&accept-tlsvnc=true"}, {"ferryvnc://gateway?transport=ws&username="},
		{"ferryvnc://alice@gateway/websockify?username=bob&transport=ws"},
		{"ferryvnc://alice:secret@gateway?transport=wss"}, {"ferryvnc://gateway/path?transport=ws#secret"},
		{"--protocol"}, {"--protocol=", "https://desktop"}, {"--protocol=unsupported", "wss://gateway"},
		{"--protocol=kasmvnc", "--device=id"}, {"--protocol=kasmvnc", "--protocol=kasmvnc", "https://desktop"},
		{"https://desktop"}, {"--protocol=kasmvnc", "http://desktop"}, {"--protocol=kasmvnc", "ws://desktop"},
		{"--protocol=kasmvnc", "ferryvnc://desktop?transport=kasmvnc"}, {"--protocol=kasmvnc", "desktop"},
		{"--protocol=kasmvnc", "https://desktop/?token=secret"}, {"--protocol=kasmvnc", "https://user:secret@desktop"},
		{"kasmvnc://user:secret@desktop"}, {"kasmvnc://desktop?token=secret"}, {"kasmvnc://desktop#secret"},
		{"kasmvnc://desktop", "--username=alice:secret"}, {"ferryvnc://alice%3Asecret@desktop?transport=kasmvnc"},
		{"kasmvnc://desktop", "--accept-tlsvnc"}, {"--accept-tlsvnc", "--protocol=kasmvnc", "wss://desktop"},
		{"ferryvnc://desktop?transport=kasmvnc&token=secret"}, {"ferryvnc://user:secret@desktop?transport=kasmvnc"},
		{"ferryvnc://desktop?transport=kasmvnc", "--password=secret"},
		{"wss://gateway", "--ca-file"}, {"wss://gateway", "--ca-file="}, {"wss://gateway", "--ca-file=a", "--ca-file=b"},
		{"ferryvnc://gateway?transport=wss", "--ca-file", "secret"}, {"ferryvnc://gateway?transport=wss&ca-file=secret"},
		{"ferryvnc://desktop?transport=kasmvnc&ca-file=secret"},
	} {
		r, err := Parse(args, never)
		if err == nil || strings.Contains(err.Error(), "secret") || r != (Request{}) {
			t.Errorf("invalid input %d accepted or disclosed", i)
		}
	}
}
