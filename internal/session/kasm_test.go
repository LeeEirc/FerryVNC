package session

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

func TestKasmLogin(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "demo" || pass != "test" || r.URL.Path != "/websockify" || r.Header.Get("Origin") != "https://"+r.Host {
			t.Error("incorrect Kasm handshake")
		}
		http.Error(w, "private body", http.StatusUnauthorized)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	opt := Options{Web: webvnc.Endpoint{Transport: webvnc.KasmVNC}, TLS: &tls.Config{RootCAs: roots},
		PromptUsername: func(context.Context) (string, error) { return "demo", nil },
		PromptPassword: func(context.Context, error) (string, error) { return "test", nil },
	}
	_, err := Dial(t.Context(), server.Listener.Addr().String(), opt)
	if !errors.Is(err, rfb.ErrAuth) || !errors.Is(err, webvnc.ErrLogin) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	opt.AcceptTLSVNC = true
	if _, err := Dial(t.Context(), server.Listener.Addr().String(), opt); !errors.Is(err, rfb.ErrSecurity) {
		t.Fatal(err)
	}
}

func kasmLab(t *testing.T) *Session {
	t.Helper()
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" || os.Getenv("FERRY_WEB_INTERACTIVE") != "1" {
		t.Skip("requires disposable KasmVNC lab with interactive testing enabled")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(read("lab-ca.pem")) {
		t.Fatal("missing test CA")
	}
	s, err := Dial(t.Context(), "127.0.0.1:18444", Options{
		Web: webvnc.Endpoint{Transport: webvnc.KasmVNC}, TLS: &tls.Config{RootCAs: roots},
		User: "ferry", Password: strings.TrimSpace(string(read("password"))),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	desktop := matrixDesktop{session: s}
	desktop.next(t, 0, false)
	if !s.Negotiated().KasmVNC || s.FilesAvailable() || s.Transport() != webvnc.KasmVNC {
		t.Fatal("unexpected KasmVNC capabilities")
	}
	return s
}

// The dedicated lab runs xterm -e cat on a synthetic X display.
func TestKasmInputLab(t *testing.T) {
	s := kasmLab(t)
	desktop := matrixDesktop{session: s}
	s.Pointer(177, 165, 0)
	desktop.next(t, 0, true)
	var before []byte
	s.Frame(func(p []byte, _, _ int) { before = bytes.Clone(p) })
	for _, key := range []uint32{'f', 'e', 'r', 'r', 'y', 0xff0d} {
		s.Key(key, true)
		s.Key(key, false)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("no keyboard echo")
		case <-s.Done():
			t.Fatal(s.Err())
		case <-s.Frames():
			changed := false
			s.Frame(func(p []byte, _, _ int) { changed = !bytes.Equal(p, before) })
			if changed {
				return
			}
		}
	}
}
