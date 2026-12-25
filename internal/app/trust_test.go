package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/session"
)

func TestIdentityDecision(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dials, prompts := 0, 0
	opt := session.Options{Dial: func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, &tls.CertificateVerificationError{
			UnverifiedCertificates: []*x509.Certificate{{Raw: []byte("leaf")}},
			Err:                    x509.UnknownAuthorityError{},
		}
	}}
	const address = "test.local:5900"
	confirm := func(_ context.Context, w TrustRequest) error {
		prompts++
		if w.Kind != "certificate" || w.Address != address || w.Fingerprint == "" {
			t.Fatal("prompt lacks an identity")
		}
		cancel() // Simulate a reply posted at the same time as cancellation.
		return nil
	}
	if _, err := Dial(ctx, address, opt, nil); err == nil || dials != 1 {
		t.Fatal("trusted a certificate without a prompt")
	}
	opt.RequireTLS = true
	if _, err := Dial(ctx, address, opt, confirm); err == nil || prompts != 0 || dials != 2 {
		t.Fatal("strict TLS must not offer an exception")
	}
	opt.RequireTLS = false
	if _, err := Dial(ctx, address, opt, confirm); !errors.Is(err, context.Canceled) || prompts != 1 || dials != 3 {
		t.Fatal("stale confirmation initiated another handshake", err)
	}
}
