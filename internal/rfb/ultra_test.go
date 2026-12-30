package rfb

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestUltraAuthContinue(t *testing.T) {
	h := &handshake{version: 8, minor: 8, cfg: &Config{Password: vectorPassword}}
	server, done := runAuth(t, h)
	// The viewer identifies itself first, even when the actual method
	// and ClientInitExtraMsgSupportNew are in the initial offer.
	authStep(t, server, []byte{3, 2, 117, 17}, []byte{17})
	authStep(t, server, []byte{255, 255}, nil)
	authStep(t, server, []byte{255, 255, 3, 17, 1, 2}, []byte{2})
	checkVNCVector(t, server)
	authStep(t, server, make([]byte, 4), nil)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 2, UltraVNC: true}
	if h.negotiated != want {
		t.Fatalf("negotiated %+v, want %+v", h.negotiated, want)
	}
}

func TestUltraMixedLogins(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  AuthMode
		user  string
		offer []byte
		want  error
	}{
		{"passwordOnly", AuthAuto, " ", []byte{4, 119, 113, 1, 2}, nil},
		{"forceVNC", AuthVNC, "demo", []byte{3, 119, 1, 2}, nil},
		{"missingUser", AuthAuto, "", []byte{2, 119, 113}, ErrUsernameRequired},
		{"forceMSLogon", AuthMSLogon, "demo", []byte{2, 1, 2}, ErrSecurity},
		{"forceRA2neOnTLSOnly", AuthRA2ne, "demo", []byte{1, secVeNCrypt}, ErrSecurity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{User: tc.user, Auth: tc.mode, Password: vectorPassword}
			h := &handshake{minor: 8, version: 8, cfg: cfg}
			server, done := runAuth(t, h)
			authStep(t, server, []byte{1, 17}, []byte{17})
			authStep(t, server, []byte{255, 255, 255, 255}, nil)
			authStep(t, server, tc.offer, nil)
			if tc.want == nil {
				authStep(t, server, nil, []byte{2})
				checkVNCVector(t, server)
				authStep(t, server, make([]byte, 4), nil)
			}
			if err := <-done; !errors.Is(err, tc.want) {
				t.Fatalf("negotiated %+v, got %v, want %v", h.negotiated, err, tc.want)
			}
		})
	}
}

func TestUltraVeNCryptPasswordRetry(t *testing.T) {
	cfg := &Config{Password: vectorPassword, PromptUsername: func(context.Context) (string, error) {
		t.Error("asked for a username despite an available VNC password login")
		return "", context.Canceled
	}}
	offer := []byte{3, secUltra, secVNC, secVeNCrypt}
	h := &handshake{version: 8, minor: 8, cfg: cfg}
	server, done := runAuth(t, h)
	authStep(t, server, offer, []byte{secUltra})
	authStep(t, server, []byte{255, 255, 255, 255}, nil)
	negotiateVeNCrypt(t, server, []byte{2, secVNC, secVeNCrypt}, []uint32{subX509Plain}, 0)
	if err := <-done; !errors.Is(err, errRetryPlain) || h.retry != (loginRetry{method: secVNC, type17: true}) {
		t.Fatalf("expected a VNC retry after Type 17, got %+v, %v", h.retry, err)
	}
	retry := &handshake{version: 8, minor: 8, cfg: cfg, retry: h.retry}
	server, done = runAuth(t, retry)
	authStep(t, server, offer, []byte{secUltra})
	authStep(t, server, []byte{255, 255, 255, 255, 2, secVNC, secVeNCrypt}, []byte{secVNC})
	checkVNCVector(t, server)
	authStep(t, server, make([]byte, 4), nil)
	if err := <-done; err != nil || !retry.negotiated.UltraVNC || retry.negotiated.SecurityType != secVNC {
		t.Fatalf("negotiated %+v, error %v", retry.negotiated, err)
	}
	// A lost marker or a different second list cannot authorize another login.
	server, done = runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg, retry: h.retry})
	authStep(t, server, []byte{1, secVNC}, nil)
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("missing Type 17 on retry: %v", err)
	}
	server, done = runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg, retry: h.retry})
	authStep(t, server, offer, []byte{secUltra})
	authStep(t, server, []byte{255, 255, 255, 255, 1, secNone}, nil)
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("changed direct login on retry: %v", err)
	}
}

func TestUltraDirectPasswordExcludedByPolicy(t *testing.T) {
	for _, cfg := range []*Config{{RequireTLS: true}, {CertificatePin: &[32]byte{}}, {Auth: AuthVeNCrypt}} {
		cfg.Password = vectorPassword
		cfg.PromptUsername = func(context.Context) (string, error) {
			t.Error("prompted before completing TLS")
			return "", context.Canceled
		}
		h := &handshake{version: 8, minor: 8, cfg: cfg}
		server, done := runAuth(t, h)
		authStep(t, server, []byte{3, secUltra, secVNC, secVeNCrypt}, []byte{secUltra})
		authStep(t, server, []byte{255, 255, 255, 255}, nil)
		negotiateVeNCrypt(t, server, []byte{2, secVNC, secVeNCrypt}, []uint32{subX509Plain}, subX509Plain)
		authStep(t, server, []byte{0}, nil) // Stop after the subtype selection.
		if err := <-done; !errors.Is(err, ErrSecurity) || h.retry.method != 0 {
			t.Fatalf("unexpected retry %+v, error %v", h.retry, err)
		}
	}
}

func TestUltraNoFallbackFromFirstList(t *testing.T) {
	h := &handshake{version: 8, minor: 8, cfg: &Config{Password: vectorPassword}}
	server, done := runAuth(t, h)
	authStep(t, server, []byte{3, secVNC, secVeNCrypt, secUltra}, []byte{secUltra})
	authStep(t, server, []byte{255, 255, 255, 255}, nil)
	// Only the first list offered VncAuth. No login in the new list can
	// use a VNC password without a username.
	negotiateVeNCrypt(t, server, []byte{1, secVeNCrypt}, []uint32{subX509Plain}, 0)
	if err := <-done; !errors.Is(err, ErrUsernameRequired) || h.retry.method != 0 {
		t.Fatalf("unexpected retry %+v, error %v", h.retry, err)
	}
}

func TestUltraNECLogin(t *testing.T) {
	// NEC offers Type 17 alongside the login methods. Its TLS-only policy
	// advertises no RSA-AES methods, even with the shared 3.889 greeting.
	for _, tc := range []struct {
		name     string
		minor    int
		auth     AuthMode
		required bool
		choice   byte
	}{
		{"standard", 8, AuthAuto, false, secVeNCrypt},
		{"preferred", 889, AuthAuto, false, secVeNCrypt},
		{"explicitTLS", 889, AuthVeNCrypt, false, secVeNCrypt},
		{"required", 889, AuthAuto, true, secVeNCrypt},
		{"explicitRA2ne", 889, AuthRA2ne, false, secRA2ne},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{User: "viewer", Auth: tc.auth, RequireTLS: tc.required}
			h := &handshake{version: 8, minor: tc.minor, cfg: cfg}
			server, done := runAuth(t, h)
			offer := []byte{4, secVeNCrypt, secRA2ne256, secRA2ne, secUltra}
			next := []byte{3, secVeNCrypt, secRA2ne256, secRA2ne}
			if tc.required {
				offer, next = []byte{2, secVeNCrypt, secUltra}, []byte{1, secVeNCrypt}
			}
			authStep(t, server, offer, []byte{secUltra})
			authStep(t, server, []byte{255, 255, 255, 255}, nil)
			want := uint32(tc.choice)
			if tc.choice == secVeNCrypt {
				want = subX509Plain
				negotiateVeNCrypt(t, server, next, []uint32{want}, want)
			} else {
				authStep(t, server, next, []byte{tc.choice})
			}
			server.Close() // stop before the TLS or RSA-AES exchange
			if err := <-done; !errors.Is(err, io.EOF) || !h.negotiated.UltraVNC || h.negotiated.SecurityType != want ||
				h.negotiated.VeNCrypt != (tc.choice == secVeNCrypt) || !slices.Contains(h.diag.Offered, secUltra) ||
				!slices.Contains(h.diag.Continue, uint32(tc.choice)) || slices.Contains(h.diag.Continue, secUltra) {
				t.Fatalf("negotiated %+v, diagnostics %+v, error %v", h.negotiated, h.diag, err)
			}
		})
	}
}

func TestUltraAuxiliaryPreservesLoginAfterUsernamePrompt(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		// A desktop without a username selected RA2 and then asked for
		// one. Having that username now makes X509Plain eligible as well.
		main := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: secRA2, RA2Subtype: 1, UltraVNC: true, VeNCrypt: wrapped}
		cfg := &Config{Match: &main, NoFramebuffer: true, User: "demo"}
		h := &handshake{version: 8, minor: 8, cfg: cfg}
		server, done := runAuth(t, h)
		authStep(t, server, []byte{2, secUltra, secVeNCrypt}, []byte{secUltra})
		authStep(t, server, []byte{255, 255, 255, 255}, nil)
		offer := []byte{2, secRA2, secVeNCrypt}
		if wrapped {
			negotiateVeNCrypt(t, server, offer, []uint32{subX509Plain, secRA2}, secRA2)
		} else {
			authStep(t, server, offer, []byte{secRA2})
		}
		server.Close() // Stop before the key exchange and login subtype.
		err := <-done
		main.RA2Subtype = 0
		if !errors.Is(err, io.EOF) || h.negotiated != main {
			t.Fatalf("negotiated %+v, want %+v, error %v", h.negotiated, main, err)
		}
	}
}

func TestUltraAuxiliaryRespectsPolicy(t *testing.T) {
	main := Negotiation{SecurityType: secRA2, VeNCrypt: true, UltraVNC: true}
	for _, cfg := range []*Config{{RequireTLS: true}, {CertificatePin: &[32]byte{}}, {Auth: AuthVNC}} {
		cfg.Match = &main
		h := &handshake{version: 8, cfg: cfg}
		server, done := runAuth(t, h)
		authStep(t, server, []byte{1, secUltra}, []byte{secUltra})
		authStep(t, server, []byte{255, 255, 255, 255}, nil)
		negotiateVeNCrypt(t, server, []byte{1, secVeNCrypt}, []uint32{subX509VNC, secRA2}, 0)
		if err := <-done; !errors.Is(err, ErrSecurity) || h.negotiated.SecurityType != 0 {
			t.Fatalf("selected a forbidden auxiliary login %+v, error %v", h.negotiated, err)
		}
	}
}

func TestUltraAuthBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		first, next, choice, last []byte
		want                      error
	}{
		{"premature success", []byte{0, 0, 0, 0}, nil, nil, nil, ErrProtocol},
		{"rejected", []byte{0, 0, 0, 1, 0, 0, 0, 2, 'n', 'o'}, nil, nil, nil, ErrAuth},
		{"empty list", nil, []byte{0, 0, 0, 0, 2, 'n', 'o'}, nil, nil, ErrSecurity},
		{"repeated marker", nil, []byte{1, 17}, nil, nil, ErrSecurity},
		{"unsupported second round", nil, []byte{2, 112, 114}, nil, nil, ErrSecurity},
		{"unexpected continuation", nil, []byte{1, 1}, []byte{1}, []byte{255, 255, 255, 255}, ErrProtocol},
		{"second round rejected", nil, []byte{1, 1}, []byte{1}, []byte{0, 0, 0, 1, 0, 0, 0, 2, 'n', 'o'}, ErrAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, done := runAuth(t, &handshake{version: 8, minor: 8})
			authStep(t, server, []byte{2, 17, 1}, []byte{17})
			if tc.first != nil {
				authStep(t, server, tc.first, nil)
			} else {
				authStep(t, server, append([]byte{255, 255, 255, 255}, tc.next...), tc.choice)
				authStep(t, server, tc.last, nil)
			}
			err := <-done
			if !errors.Is(err, tc.want) || tc.want == ErrAuth && !strings.Contains(err.Error(), "no") {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestAppleBannerDoesNotNegotiateUltra(t *testing.T) {
	h := &handshake{version: 8, minor: 889}
	server, done := runAuth(t, h)
	authStep(t, server, []byte{2, 17, 1}, []byte{1})
	authStep(t, server, make([]byte, 4), nil)
	if err := <-done; err != nil || h.negotiated.UltraVNC {
		t.Fatalf("Apple server classified as UltraVNC: %+v, %v", h.negotiated, err)
	}

	// A forced login must not filter Apple out of the original offer when
	// deciding whether the shared banner permits an UltraVNC declaration.
	h = &handshake{version: 8, minor: 889, cfg: &Config{Auth: AuthVeNCrypt, User: "viewer"}}
	server, done = runAuth(t, h)
	negotiateVeNCrypt(t, server, []byte{3, secUltra, secVeNCrypt, secApple}, []uint32{subX509Plain}, subX509Plain)
	server.Close()
	if err := <-done; !errors.Is(err, io.EOF) || h.negotiated.UltraVNC {
		t.Fatalf("Apple offer misclassified with manual TLS: %+v, %v", h.negotiated, err)
	}
}

func TestSharedAppleGreeting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		offer []byte
		auth  AuthMode
		want  byte
		ultra bool
	}{
		{"Type 17 auto", []byte{3, 130, 6, 17}, AuthAuto, 130, true},
		{"Type 17 explicit RA2ne", []byte{3, 130, 6, 17}, AuthRA2ne, 6, true},
		{"Apple", []byte{4, 130, 6, 17, 30}, AuthAuto, 30, false},
		{"Apple explicit RA2ne", []byte{3, 6, 17, 30}, AuthRA2ne, 6, false},
		{"RA2ne only", []byte{2, 130, 6}, AuthAuto, 130, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &handshake{version: 8, minor: 889, cfg: &Config{User: "viewer", Auth: tc.auth}}
			server, done := runAuth(t, h)
			if tc.ultra {
				authStep(t, server, tc.offer, []byte{17})
				authStep(t, server, []byte{255, 255, 255, 255, 2, 130, 6}, []byte{tc.want})
			} else {
				authStep(t, server, tc.offer, []byte{tc.want})
			}
			server.Close() // Stop before the key exchange.
			if err := <-done; !errors.Is(err, io.EOF) || h.negotiated.UltraVNC != tc.ultra {
				t.Fatalf("negotiated %+v, error %v", h.negotiated, err)
			}
		})
	}
}

func TestUltraRequiresTLS(t *testing.T) {
	for _, cfg := range []*Config{{RequireTLS: true}, {CertificatePin: &[32]byte{}}} {
		server, done := runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg})
		authStep(t, server, []byte{2, 17, 1}, []byte{17})
		authStep(t, server, []byte{255, 255, 255, 255}, nil)
		negotiateVeNCrypt(t, server, []byte{4, 6, 130, 2, 19}, []uint32{1, 2}, 0)
		if err := <-done; !errors.Is(err, ErrSecurity) {
			t.Fatalf("accepted a non-TLS login after Type 17: %v", err)
		}
	}
}

func TestUltraVeNCryptPinned(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	pin := sha256.Sum256(fixture.Certificate().Raw)
	h := &handshake{version: 8, minor: 8, cfg: &Config{CertificatePin: &pin}}
	server, done := runAuth(t, h)
	authStep(t, server, []byte{1, 17}, []byte{17})
	authStep(t, server, []byte{255, 255, 255, 255}, nil)
	negotiateVeNCrypt(t, server, []byte{2, 6, 19}, []uint32{1, 260}, 260)
	authStep(t, server, []byte{1}, nil)
	encrypted := tls.Server(server, fixture.TLS)
	if err := encrypted.Handshake(); err != nil {
		t.Fatal(err)
	}
	authStep(t, encrypted, make([]byte, 4), nil)
	if err := <-done; err != nil || !h.secure || !h.negotiated.UltraVNC || h.negotiated.SecurityType != 260 {
		t.Fatalf("pinned TLS after Type 17: %+v, %v", h.negotiated, err)
	}
}

func TestUltraAuxiliaryMethodMismatch(t *testing.T) {
	main := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 130, UltraVNC: true}
	cfg := &Config{Match: &main, Password: vectorPassword}
	server, done := runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg})
	authStep(t, server, []byte{1, 17}, []byte{17})
	authStep(t, server, []byte{255, 255, 255, 255, 1, 2}, []byte{2})
	// Stop before even reading a challenge for the substituted method.
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatal("auxiliary connection accepted different credentials", err)
	}
}
