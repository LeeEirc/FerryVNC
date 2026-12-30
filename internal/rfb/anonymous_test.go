package rfb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
)

// All test peers stop before a successful TLS handshake. Neither prompting
// for trust nor reading credentials is safe at this stage.
func anonymousTestConfig(t *testing.T) *Config {
	return &Config{
		User: "viewer",
		ConfirmUnverified: func(context.Context, Negotiation) error {
			t.Error("prompted before completing TLS")
			return context.Canceled
		},
		Password: func(Negotiation) (string, error) {
			t.Error("requested credentials before confirming the server")
			return "", context.Canceled
		},
	}
}

func TestVeNCryptAnonymousSelection(t *testing.T) {
	all := []uint32{260, 262, 257, 259, 258}
	for _, tc := range []struct {
		name   string
		mode   AuthMode
		offers []uint32
		want   uint32
	}{
		{"automaticNone", AuthAuto, []uint32{257}, 257},
		{"automaticVNC", AuthAuto, []uint32{257, 259, 258}, 258},
		{"automaticPlain", AuthAuto, []uint32{257, 259}, 259},
		{"preferCertificate", AuthAuto, all, 262},
		{"manualNone", AuthTLSNone, all, 257},
		{"manualVNC", AuthTLSVNC, all, 258},
		{"manualPlain", AuthTLSPlain, all, 259},
		{"vncPassword", AuthVNC, all, 258},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := anonymousTestConfig(t)
			cfg.Auth = tc.mode
			h := &handshake{version: 8, cfg: cfg}
			server, result := runAuth(t, h)
			if tc.mode == AuthTLSNone {
				authStep(t, server, []byte{2, 17, 19}, []byte{17})
				authStep(t, server, []byte{255, 255, 255, 255}, nil)
			}
			offer := []byte{1, 19}
			anonymous := tc.want >= 257 && tc.want <= 259
			if anonymous && !anontls.Available() {
				negotiateVeNCrypt(t, server, offer, tc.offers, 0)
				if err := <-result; !errors.Is(err, anontls.ErrUnavailable) || !h.diag.MissingAnonymousTLS {
					t.Fatalf("missing GnuTLS: %v, diagnostics %+v", err, h.diag)
				}
				return
			}
			negotiateVeNCrypt(t, server, offer, tc.offers, tc.want)
			authStep(t, server, []byte{0}, nil) // Server declines the subtype.
			if err := <-result; !errors.Is(err, ErrSecurity) || errors.Is(err, errRetryPlain) {
				t.Fatalf("rejected subtype: %v", err)
			}
			n := h.negotiated
			if n.SecurityType != tc.want || n.AnonymousTLS() != anonymous || n.UsesPassword() != (tc.want != 257) {
				t.Fatalf("negotiated %+v", n)
			}
		})
	}
}

func TestVeNCryptAnonymousPolicy(t *testing.T) {
	all := []uint32{257, 258, 259}
	for _, tc := range []struct {
		name   string
		mode   AuthMode
		offers []uint32
		setup  func(*Config)
		want   error
	}{
		{"strict", AuthAuto, all, func(c *Config) { c.RequireTLS = true }, ErrSecurity},
		{"strictVNC", AuthVNC, all, func(c *Config) { c.RequireTLS = true }, ErrSecurity},
		{"pin", AuthAuto, all, func(c *Config) { c.CertificatePin = &[32]byte{} }, ErrSecurity},
		{"manualX509", AuthVeNCrypt, all, nil, ErrSecurity},
		{"manualNone", AuthTLSNone, []uint32{258, 259, 260}, nil, ErrSecurity},
		{"manualVNC", AuthTLSVNC, []uint32{257, 259, 261, 2}, nil, ErrSecurity},
		{"manualPlain", AuthTLSPlain, []uint32{257, 258, 262, 256}, nil, ErrSecurity},
		{"vncPassword", AuthVNC, []uint32{257, 259}, nil, ErrSecurity},
		{"username", AuthAuto, []uint32{259}, func(c *Config) { c.User = "  " }, ErrUsernameRequired},
		{"manualUsername", AuthTLSPlain, []uint32{259}, func(c *Config) { c.User = "" }, ErrUsernameRequired},
		{"noConfirmation", AuthAuto, all, func(c *Config) { c.ConfirmUnverified = nil }, ErrSecurity},
		{"manualNoConfirmation", AuthTLSVNC, all, func(c *Config) { c.ConfirmUnverified = nil }, ErrSecurity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := anonymousTestConfig(t)
			cfg.Auth = tc.mode
			if tc.setup != nil {
				tc.setup(cfg)
			}
			h := &handshake{version: 8, cfg: cfg}
			server, result := runAuth(t, h)
			negotiateVeNCrypt(t, server, []byte{1, 19}, tc.offers, 0)
			if err := <-result; !errors.Is(err, tc.want) || h.retry.method != 0 || h.negotiated.SecurityType != 0 || h.diag.MissingAnonymousTLS {
				t.Fatalf("unexpected selection %+v (retry %+v), got %v, want %v", h.negotiated, h.retry, err, tc.want)
			}
		})
	}
}

func TestVeNCryptDeferredUsername(t *testing.T) {
	for _, tc := range []struct {
		name       string
		offers     []uint32
		noConsent  bool
		runtimeErr error
		want       uint32
		wantErr    error
	}{
		{"anonymousPlain", []uint32{259}, false, nil, 259, nil},
		{"certificateFirst", []uint32{259, 262}, false, nil, 262, nil},
		{"existingLogin", []uint32{259, 258, 262}, false, nil, 258, nil},
		{"noConsent", []uint32{259}, true, nil, 0, ErrSecurity},
		{"noRuntime", []uint32{259}, false, anontls.ErrUnavailable, 0, anontls.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := anonymousTestConfig(t)
			cfg.User = ""
			cfg.PromptUsername = func(context.Context) (string, error) {
				t.Fatal("prompted before selecting a method")
				return "", context.Canceled
			}
			if tc.noConsent {
				cfg.ConfirmUnverified = nil
			}
			h := &handshake{cfg: cfg}
			method, err := h.selectVeNCrypt(tc.offers, 0, false, func() error { return tc.runtimeErr })
			if method != tc.want || !errors.Is(err, tc.wantErr) || h.diag.MissingAnonymousTLS != (tc.runtimeErr != nil) {
				t.Fatalf("selected %d, error %v, diagnostics %+v", method, err, h.diag)
			}
		})
	}
}

func TestVeNCryptDoNotRedialForUsername(t *testing.T) {
	cfg := &Config{PromptUsername: func(context.Context) (string, error) {
		t.Error("prompted before verifying the certificate")
		return "", context.Canceled
	}}
	h := &handshake{version: 8, cfg: cfg}
	server, done := runAuth(t, h)
	authStep(t, server, []byte{2, 17, 19}, []byte{17})
	authStep(t, server, []byte{255, 255, 255, 255}, nil)
	negotiateVeNCrypt(t, server, []byte{1, 19}, []uint32{262}, 262)
	authStep(t, server, []byte{0}, nil) // Server rejects the subtype.
	if err := <-done; !errors.Is(err, ErrSecurity) || h.retry.method != 0 {
		t.Fatalf("retry %+v, error %v", h.retry, err)
	}
}

func TestVeNCryptAnonymousConfig(t *testing.T) {
	for _, mode := range []AuthMode{AuthTLSNone, AuthTLSVNC, AuthTLSPlain} {
		if err := mode.Validate(false, "viewer"); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if mode.SupportsTLS() || mode.Validate(true, "viewer") == nil {
			t.Fatalf("allowed %s with strict TLS", mode)
		}
		if (mode.Validate(false, " ") != nil) != (mode == AuthTLSPlain) {
			t.Fatalf("incorrect username requirement for %s", mode)
		}
	}
}

// Exercise missing runtime handling even on systems with GnuTLS installed.
func TestVeNCryptMissingRuntime(t *testing.T) {
	unavailable := fmt.Errorf("%w: test runtime could not load", anontls.ErrUnavailable)
	for _, tc := range []struct {
		name     string
		mode     AuthMode
		offers   []uint32
		fallback uint32
		strict   bool
		want     uint32
		wantErr  error
		checks   int
	}{
		{"onlyAnonymous", AuthAuto, []uint32{257, 258, 259}, 0, false, 0, unavailable, 1},
		{"manualNeverDowngrades", AuthTLSVNC, []uint32{1, 2, 258, 261}, secVNC, false, 0, unavailable, 1},
		{"subtypeVNC", AuthAuto, []uint32{1, 2, 258}, 0, false, secVNC, nil, 1},
		{"directVNC", AuthAuto, []uint32{1, 258}, secVNC, false, 0, errRetryPlain, 1},
		{"certificateFirst", AuthAuto, []uint32{257, 258, 260}, secVNC, false, subX509None, nil, 0},
		{"strict", AuthAuto, []uint32{1, 2, 258}, 0, true, 0, ErrSecurity, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := anonymousTestConfig(t)
			cfg.Auth, cfg.RequireTLS = tc.mode, tc.strict
			h := &handshake{cfg: cfg}
			checks := 0
			method, err := h.selectVeNCrypt(tc.offers, tc.fallback, false, func() error {
				checks++
				return unavailable
			})
			if method != tc.want || !errors.Is(err, tc.wantErr) || checks != tc.checks || h.diag.MissingAnonymousTLS != (tc.checks != 0) {
				t.Fatalf("selected %d, error %v, runtime checks %d, diagnostics %+v", method, err, checks, h.diag)
			}
		})
	}
}

func TestVeNCryptTLSFailureStopsDial(t *testing.T) {
	// Always exercise the standard TLS path, even without the optional library.
	for _, subtype := range []uint32{261, 258} {
		t.Run(SecurityName(subtype), func(t *testing.T) {
			if subtype == 258 && !anontls.Available() {
				t.Skip("anonymous TLS requires GnuTLS")
			}
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			server.SetDeadline(time.Now().Add(5 * time.Second))
			cfg := anonymousTestConfig(t)
			dials := 0
			cfg.Dial = func(context.Context, string, string) (net.Conn, error) {
				dials++
				if dials > 1 {
					return nil, errors.New("unexpected plaintext retry")
				}
				return client, nil
			}
			result := make(chan error, 1)
			go func() {
				_, err := Dial(t.Context(), "127.0.0.1:5900", cfg)
				result <- err
			}()
			banner := []byte("RFB 003.008\n")
			authStep(t, server, banner, banner)
			negotiateVeNCrypt(t, server, []byte{2, 2, 19}, []uint32{subtype}, subtype)
			authStep(t, server, []byte{1}, nil)
			server.Close() // Disconnect during TLS with ordinary VNC also offered.
			if err := <-result; !errors.Is(err, ErrTLS) || dials != 1 {
				t.Fatalf("TLS failure: %v, dialed %d times", err, dials)
			}
		})
	}
}
