package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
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

func TestWebGatewayRetry(t *testing.T) {
	for _, mode := range []string{"ws", "wss", webvnc.KasmVNC} {
		for _, tc := range []struct {
			status int   // zero closes the connection before the HTTP response
			want   Retry // next attempt after the first reconnect fails
		}{
			{0, 2}, {502, 2}, {503, 2}, {504, 2},
			{200, 0}, {302, 0}, {401, 0}, {403, 0}, {404, 0}, {500, 0},
		} {
			name := strconv.Itoa(tc.status)
			if tc.status == 0 {
				name = "disconnect"
			}
			t.Run(mode+"/"+name, func(t *testing.T) {
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.status == 0 {
						panic(http.ErrAbortHandler)
					}
					http.Error(w, "private response", tc.status)
				})
				srv := httptest.NewUnstartedServer(handler)
				opt := session.Options{Web: webvnc.Endpoint{Transport: mode}, User: "demo", Password: "test"}
				if mode == "ws" {
					srv.Start()
				} else {
					srv.StartTLS()
					roots := x509.NewCertPool()
					roots.AddCert(srv.Certificate())
					opt.TLS = &tls.Config{RootCAs: roots}
				}
				defer srv.Close()
				s, err := Dial(t.Context(), srv.Listener.Addr().String(), opt, nil)
				if s != nil {
					s.Close()
				}
				if err == nil || strings.Contains(err.Error(), "private response") {
					t.Fatal("unexpected gateway error", err)
				}
				if mode == webvnc.KasmVNC && (tc.status == 401 || tc.status == 403) {
					if !errors.Is(err, webvnc.ErrLogin) {
						t.Fatal("lost KasmVNC login error", err)
					}
				} else if tc.status != 0 && (!errors.Is(err, webvnc.ErrHandshake) || !strings.Contains(err.Error(), name)) {
					t.Fatal("lost handshake error or HTTP status", err)
				}
				first := Retry(0).AfterDisconnect(io.EOF, 0)
				if next := first.AfterFailure(err); next != tc.want {
					t.Fatalf("next retry %d, want %d for %v", next, tc.want, err)
				}
				if Retry(0).AfterFailure(err) != 0 || Retry(MaxReconnects).AfterFailure(err) != 0 {
					t.Fatal("gateway error bypassed the retry budget", err)
				}
			})
		}
	}
}

// Drop the underlying loopback connection after the first real frame.
// Reconnect must repeat the outer TLS and web login without requiring an
// unrelated inner VeNCrypt handshake.
func TestWebGatewayReconnectLab(t *testing.T) {
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" {
		t.Skip("requires the isolated webvnc lab")
	}
	ca, err := ImportCA(filepath.Join(dir, "lab-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	password, err := os.ReadFile(filepath.Join(dir, "password"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, port string }{{"ws", "18480"}, {"wss", "18443"}, {"kasmvnc", "18444"}} {
		t.Run(tc.mode, func(t *testing.T) {
			p := Profile{Host: "127.0.0.1", Port: tc.port, Transport: tc.mode, WebPath: "/websockify", AutoReconnect: true, ViewOnly: true}
			if tc.mode != "ws" {
				p.CAPEM = ca
			}
			if tc.mode == "kasmvnc" {
				p.User = "ferry"
			}
			address, opt, err := p.Connection(strings.TrimSpace(string(password)), "")
			if err != nil {
				t.Fatal(err)
			}
			var link net.Conn
			opt.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				link = c
				return c, err
			}
			for round := range 2 {
				s, err := Dial(t.Context(), address, opt, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(s.Close)
				timer := time.After(5 * time.Second)
				for s.VideoStatus().Updates == 0 {
					select {
					case <-s.Frames():
					case <-s.Done():
						t.Fatal(s.Err())
					case <-timer:
						t.Fatal("no first frame")
					}
				}
				if round == 1 {
					break
				}
				var ok bool
				opt, ok = p.ReconnectOptions(s, opt)
				if !ok || opt.Web.Transport != tc.mode || opt.RequireTLS {
					t.Fatal("changed transport policy")
				}
				link.Close()
				select {
				case <-s.Done():
				case <-time.After(3 * time.Second):
					t.Fatal("missed disconnect")
				}
				s.Close()
				if Retry(0).AfterDisconnect(s.Err(), 0) != 1 {
					t.Fatal("not retryable", s.Err())
				}
			}
		})
	}
}
