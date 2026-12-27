package rfb

import (
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"io"
	"net/http/httptest"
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
