package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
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

func TestUnverifiedRequest(t *testing.T) {
	const address = "desktop.local:5900"
	for _, n := range []rfb.Negotiation{
		{SecurityType: 113}, {SecurityType: 118}, {SecurityType: 119}, {SecurityType: 0xfffffffa},
		{SecurityType: 257, VeNCrypt: true}, {SecurityType: 258, VeNCrypt: true}, {SecurityType: 259, VeNCrypt: true},
	} {
		w := unverifiedRequest(address, n)
		if w.Kind != "unverified" || w.Address != address || w.Fingerprint != "" || w.Action != "仅本次继续" ||
			!strings.Contains(w.Title, "无法验证服务器身份") || !strings.Contains(w.Reason, "可信网络或加密隧道") ||
			!strings.Contains(w.Notice, "不会自动重连") || !strings.Contains(w.Details, rfb.SecurityName(n.SecurityType)) ||
			strings.Contains(w.Details, "匿名 TLS 加密整个会话") != n.VeNCrypt ||
			strings.Contains(w.Details, "文件不会加密") == n.VeNCrypt {
			t.Fatalf("incorrect warning for %+v: %+v", n, w)
		}
	}
}

func TestTLSVNCConsent(t *testing.T) {
	const address = "desktop.local:5900"
	tlsVNC := rfb.Negotiation{VeNCrypt: true, SecurityType: 258}
	prompts := 0
	confirm := Confirm(func(_ context.Context, w TrustRequest) error {
		prompts++
		if w.Kind != "unverified" || w.Address != address {
			t.Fatalf("unexpected warning: %+v", w)
		}
		return context.Canceled
	})
	if err := confirm.unverified(address, false)(t.Context(), tlsVNC); !errors.Is(err, context.Canceled) || prompts != 1 {
		t.Fatal("ordinary TLSVNC must prompt")
	}
	accepted := confirm.unverified(address, true)
	if err := accepted(t.Context(), tlsVNC); err != nil || prompts != 1 {
		t.Fatal("explicit TLSVNC consent should replace the prompt", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(accepted(ctx, tlsVNC), context.Canceled) {
		t.Fatal("consent ignored cancellation")
	}
	for _, n := range []rfb.Negotiation{
		{VeNCrypt: true, SecurityType: 257}, {VeNCrypt: true, SecurityType: 259},
		{SecurityType: 258}, {SecurityType: 119}, {SecurityType: 0xfffffffa},
	} {
		before := prompts
		if err := accepted(t.Context(), n); !errors.Is(err, context.Canceled) || prompts != before+1 {
			t.Errorf("TLSVNC consent applied to %+v", n)
		}
	}
}

func TestUnverifiedDialCancellation(t *testing.T) {
	for _, custom := range []bool{false, true} {
		client, server := net.Pipe()
		server.SetDeadline(time.Now().Add(3 * time.Second))
		p := testpeer.New(t, server)
		opt := session.Options{
			User: "viewer",
			Dial: func(context.Context, string, string) (net.Conn, error) { return client, nil },
			SavedPassword: func(rfb.Negotiation) (string, error) {
				t.Error("requested password for an unconfirmed connection")
				return "", rfb.ErrAuth
			},
		}
		if custom {
			opt.ConfirmUnverified = func(context.Context, rfb.Negotiation) error { return context.Canceled }
		}
		done := make(chan error, 1)
		go func() {
			_, err := Dial(t.Context(), "desktop.local:5900", opt, nil)
			done <- err
		}()
		p.Send([]byte("RFB 003.008\n"))
		p.Want([]byte("RFB 003.008\n"))
		p.Send([]byte{1, 119})
		p.Want([]byte{119})
		if n, err := p.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Fatalf("unconfirmed login continued: n=%d err=%v", n, err)
		}
		p.Close()
		if err := <-done; err == nil || errors.Is(err, context.Canceled) != custom {
			t.Fatalf("custom=%t got %v", custom, err)
		}
	}
}

func TestRA2DialConfirmation(t *testing.T) {
	const address = "desktop.local:5900"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, 4+2*key.Size())
	binary.BigEndian.PutUint32(wire, uint32(key.N.BitLen()))
	key.N.FillBytes(wire[4 : 4+key.Size()])
	binary.BigEndian.PutUint32(wire[len(wire)-4:], uint32(key.E))
	sum := sha256.Sum256(wire)
	for _, tc := range []struct {
		name   string
		method byte
	}{
		{"cancel", 6}, {"accept", 130}, {"custom", 6}, {"strict", 130}, {"no prompt", 6},
		{"cancel", 5}, {"accept", 129},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.name, tc.method), func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			server.SetDeadline(time.Now().Add(3 * time.Second))
			p := testpeer.New(t, server)
			dials := 0
			opt := session.Options{RequireTLS: tc.name == "strict", Dial: func(context.Context, string, string) (net.Conn, error) {
				dials++
				if dials > 1 {
					return nil, errors.New("unexpected redial")
				}
				return client, nil
			}}
			var prompt TrustRequest
			var confirm Confirm = func(_ context.Context, w TrustRequest) error {
				prompt = w
				if tc.name == "accept" {
					return nil
				}
				return context.Canceled
			}
			var custom rfb.RA2Identity
			switch tc.name {
			case "no prompt":
				confirm = nil
			case "custom":
				opt.VerifyRA2 = func(_ context.Context, id rfb.RA2Identity) error {
					custom = id
					return context.Canceled
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := Dial(t.Context(), address, opt, confirm)
				done <- err
			}()
			p.Send([]byte("RFB 003.008\n"))
			p.Want([]byte("RFB 003.008\n"))
			if tc.name == "accept" {
				p.Send([]byte{1, 17})
				p.Want([]byte{17})
				p.Send([]byte{255, 255, 255, 255}) // UltraVNC AuthContinue
			}
			p.Send([]byte{1, tc.method})
			if !opt.RequireTLS {
				p.Want([]byte{tc.method})
				p.Send(wire)
			}
			if tc.name == "accept" {
				// The client must continue the same handshake with its own public key.
				p.ReadN(4)
				p.Close()
			} else if n, err := p.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatalf("client continued before confirming the key: n=%d, err=%v", n, err)
			}
			err := <-done
			if err == nil || dials != 1 {
				t.Fatalf("expected one interrupted handshake, got %d dials, err=%v", dials, err)
			}
			if (tc.name == "cancel" || tc.name == "custom") && !errors.Is(err, context.Canceled) {
				t.Fatal("lost cancellation", err)
			}
			if tc.name == "custom" && custom.Fingerprint != sum {
				t.Fatal("caller-supplied verifier was replaced")
			}
			if tc.name != "accept" && tc.name != "cancel" {
				if prompt.Kind != "" {
					t.Fatalf("unexpected prompt %q", prompt.Kind)
				}
				return
			}
			flat := strings.NewReplacer(":", "", "\n", "").Replace(prompt.Fingerprint)
			id := rfb.RA2Identity{SecurityType: uint32(tc.method)}
			full := tc.method == 5 || tc.method == 129
			if prompt.Kind != "ra2" || prompt.Address != address || flat != fmt.Sprintf("%X", sum) ||
				!strings.Contains(prompt.Details, id.Name()) || !strings.Contains(prompt.Notice, "仅本次") ||
				strings.Contains(prompt.Details, "全程加密") != full || strings.Contains(prompt.Reason, "文件不会加密") == full {
				t.Fatalf("incorrect RSA-AES prompt: %+v", prompt)
			}
		})
	}
}
