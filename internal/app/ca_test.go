package app

import (
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfileCustomCA(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	leaf := server.Certificate()
	der := leaf.Raw
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	path := filepath.Join(t.TempDir(), "test.crt")
	for _, input := range [][]byte{der, []byte(cert)} {
		if err := os.WriteFile(path, input, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := ImportCA(path)
		if err != nil || got != cert {
			t.Fatal("failed to import public CA", err)
		}
	}
	for _, data := range []string{"invalid", cert + cert, cert + "unrelated"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ImportCA(path); err == nil {
			t.Fatal("accepted malformed CA file")
		}
	}
	p := Profile{Host: "127.0.0.1", Port: "5900", TLS: true, CAPEM: cert}
	_, opt, err := p.Connection("", "")
	if err != nil || !opt.RequireTLS || opt.TLS == nil || opt.TLS.InsecureSkipVerify || opt.TLS.RootCAs == nil {
		t.Fatal("expected private CA and full TLS verification", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: p.Host, Roots: opt.TLS.RootCAs}); err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "invalid.test", Roots: opt.TLS.RootCAs}); err == nil {
		t.Fatal("accepted incorrect hostname")
	}
	other := p
	other.CAPEM = ""
	_, regular, err := other.Connection("", "")
	if err != nil || regular.TLS != nil || other.SameLogin(p) {
		t.Fatal("CA or password shared across devices", err)
	}
	for _, bad := range []Profile{{Host: p.Host, Port: p.Port, CAPEM: cert}, {Host: p.Host, Port: p.Port, TLS: true, CAPEM: "bad"}} {
		if bad.Validate() == nil {
			t.Fatal("saved invalid CA settings")
		}
		if _, _, err := bad.Connection("", ""); err == nil {
			t.Fatal("invalid CA settings silently ignored")
		}
	}
}

func TestRememberCertificateChecks(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	leaf := server.Certificate()
	unknown := x509.UnknownAuthorityError{Cert: leaf}
	if !rememberCertificate("127.0.0.1:5900", leaf, unknown) {
		t.Fatal("expected eligible self-signed certificate")
	}
	if rememberCertificate("different.test:5900", leaf, unknown) || rememberCertificate("127.0.0.1:5900", leaf, x509.HostnameError{Certificate: leaf}) {
		t.Fatal("remembered a hostname error")
	}
	expired := *leaf
	expired.NotAfter = time.Now().Add(-time.Hour)
	if rememberCertificate("127.0.0.1:5900", &expired, unknown) {
		t.Fatal("remembered expired certificate")
	}
}

func TestDeviceIdentityDuringEdits(t *testing.T) {
	p := Profile{ID: "one", Host: "localhost", Port: "5900", Identity: ServerIdentity{Method: "RA2", Fingerprint: strings.Repeat("ab", 32)}}
	next := p
	next.Name = "renamed"
	next.Identity = ServerIdentity{}
	out, err := ChangeFavorite([]Profile{p}, &p, &next)
	if err != nil || out[0].Identity != p.Identity {
		t.Fatal("rename dropped verified identity", err)
	}
	if p.ReviewKey() != next.ReviewKey() || !p.SameLogin(next) {
		t.Fatal("identity changed login or file review")
	}
	out, err = ChangeFavorite([]Profile{next}, &p, &p)
	if err != nil || out[0].Identity.Fingerprint != "" {
		t.Fatal("stale edit restored revoked trust", err)
	}
	next = p
	next.User = "different"
	out, err = ChangeFavorite([]Profile{p}, &p, &next)
	if err != nil || out[0].Identity.Fingerprint != "" {
		t.Fatal("edit transferred trust", err)
	}
	out, err = ChangeFavorite([]Profile{p}, nil, &next)
	if err != nil || out[1].Identity.Fingerprint != "" {
		t.Fatal("copy transferred trust", err)
	}
}
