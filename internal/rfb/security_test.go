package rfb

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The synchronous pipe checks each message boundary, including the
// point where RFB switches to TLS.
func runAuth(t *testing.T, h *handshake) (net.Conn, <-chan error) {
	t.Helper()
	h.major = 3
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})
	deadline := time.Now().Add(5 * time.Second)
	client.SetDeadline(deadline)
	server.SetDeadline(deadline)
	h.ctx, h.conn, h.host = t.Context(), client, "127.0.0.1"
	if h.cfg == nil {
		h.cfg = &Config{}
	}
	result := make(chan error, 1)
	go func() {
		defer client.Close()
		result <- h.authenticate()
	}()
	return server, result
}

func authStep(t *testing.T, server net.Conn, send, expect []byte) {
	t.Helper()
	if len(send) > 0 {
		if _, err := server.Write(send); err != nil {
			t.Fatal(err)
		}
	}
	if len(expect) > 0 {
		got := make([]byte, len(expect))
		if _, err := io.ReadFull(server, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, expect) {
			t.Fatalf("received %x, want %x", got, expect)
		}
	}
}

func TestNoneSecurityResultByVersion(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		version, minor       int
		offer, reply, status []byte
	}{
		{"RFB33", 3, 3, []byte{0, 0, 0, 1}, nil, nil},
		{"x11vnc", 3, 6, []byte{0, 0, 0, 1}, nil, nil},
		{"RFB37", 7, 7, []byte{1, 1}, []byte{1}, nil},
		{"RFB38", 8, 8, []byte{1, 1}, []byte{1}, make([]byte, 4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, result := runAuth(t, &handshake{version: tc.version, minor: tc.minor})
			authStep(t, server, tc.offer, tc.reply)
			authStep(t, server, tc.status, nil)
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// FIPS 81, table B1, first two blocks. RFB reverses each DES key byte
// and ignores password bytes past the eighth.
func vectorPassword(Negotiation) (string, error) {
	return "\x80\xc4\xa2\xe6\x91\xd5\xb3\xf7ignored", nil
}

func checkVNCVector(t *testing.T, server net.Conn) {
	t.Helper()
	authStep(t, server, []byte("Now is the time "), []byte{
		0x3f, 0xa4, 0x0e, 0x8a, 0x98, 0x4d, 0x48, 0x15,
		0x6a, 0x27, 0x17, 0x87, 0xab, 0x88, 0x83, 0xf9,
	})
}

func TestVNCAuthenticationResult(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		version              int
		offer, reply, status []byte
		want                 error
	}{
		{"success", 3, []byte{0, 0, 0, 2}, nil, make([]byte, 4), nil},
		{"oldFailure", 7, []byte{1, 2}, []byte{2}, []byte{0, 0, 0, 1}, ErrAuth},
		{"reason", 8, []byte{2, 30, 2}, []byte{2}, []byte{0, 0, 0, 1, 0, 0, 0, 2, 'n', 'o'}, ErrAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, result := runAuth(t, &handshake{version: tc.version, cfg: &Config{Password: vectorPassword}})
			authStep(t, server, tc.offer, tc.reply)
			checkVNCVector(t, server)
			authStep(t, server, tc.status, nil)
			err := <-result
			if !errors.Is(err, tc.want) || (tc.version == 8 && !strings.Contains(err.Error(), "no")) {
				t.Fatalf("authentication result %v, want %v", err, tc.want)
			}
		})
	}
}

func TestAppleLoginWireFormat(t *testing.T) {
	cfg := &Config{User: "demo", Password: func(Negotiation) (string, error) { return "test", nil }}
	server, result := runAuth(t, &handshake{version: 8, minor: 889, cfg: cfg})
	authStep(t, server, []byte{2, 2, 30}, []byte{30})

	// Pad a known prime (2^521 - 1) to 68 bytes so the shared secret
	// always contains leading zeroes.
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 521), big.NewInt(1))
	const size = 68
	params := []byte{0, 3, 0, size}
	params = append(params, p.FillBytes(make([]byte, size))...)
	private := big.NewInt(1234)
	public := new(big.Int).Exp(big.NewInt(3), private, p)
	params = append(params, public.FillBytes(make([]byte, size))...)
	authStep(t, server, params, nil)
	reply := make([]byte, 128+size)
	if _, err := io.ReadFull(server, reply); err != nil {
		t.Fatal(err)
	}
	peer := new(big.Int).SetBytes(reply[128:])
	secret := new(big.Int).Exp(peer, private, p)
	key := md5.Sum(secret.FillBytes(make([]byte, size)))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 128; i += aes.BlockSize {
		block.Decrypt(reply[i:], reply[i:])
	}
	if !bytes.HasPrefix(reply, []byte("demo\x00")) || !bytes.HasPrefix(reply[64:], []byte("test\x00")) {
		t.Fatal("expected two NUL-terminated login fields")
	}
	authStep(t, server, make([]byte, 4), nil)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func negotiateVeNCrypt(t *testing.T, server net.Conn, offer []byte, subtypes []uint32, choice uint32) {
	t.Helper()
	authStep(t, server, offer, []byte{19})
	authStep(t, server, []byte{0, 2}, []byte{0, 2})
	list := []byte{0, byte(len(subtypes))}
	for _, subtype := range subtypes {
		list = binary.BigEndian.AppendUint32(list, subtype)
	}
	var expect []byte
	if choice != 0 {
		expect = binary.BigEndian.AppendUint32(nil, choice)
	}
	authStep(t, server, list, expect)
}

func TestVeNCryptSelection(t *testing.T) {
	unexpectedPrompt := func(context.Context) (string, error) {
		t.Error("prompted despite an existing authentication alternative")
		return "", context.Canceled
	}
	for _, tc := range []struct {
		name     string
		cfg      *Config
		offer    []byte
		subtypes []uint32
		choice   uint32
		want     error
	}{
		{"none", nil, []byte{1, 19}, []uint32{1}, 1, nil},
		{"vnc", &Config{Password: vectorPassword}, []byte{1, 19}, []uint32{2}, 2, nil},
		{"mixedPassword", &Config{User: " ", Password: vectorPassword}, []byte{3, 119, 2, 19}, []uint32{262, 259, 1, 2}, 2, nil},
		{"promptMixedPassword", &Config{PromptUsername: unexpectedPrompt, Password: vectorPassword}, []byte{3, 119, 2, 19}, []uint32{262, 259, 1, 2}, 2, nil},
		{"promptDirectVNC", &Config{PromptUsername: unexpectedPrompt, Password: vectorPassword}, []byte{3, 119, 2, 19}, []uint32{262}, 0, errRetryPlain},
		{"promptMixedNone", &Config{PromptUsername: unexpectedPrompt, Password: vectorPassword}, []byte{2, 119, 19}, []uint32{262, 1}, 1, nil},
		{"promptDirectApple", &Config{PromptUsername: unexpectedPrompt}, []byte{2, 30, 19}, []uint32{256}, 0, errRetryPlain},
		{"promptNoPlaintext", &Config{PromptUsername: unexpectedPrompt}, []byte{1, 19}, []uint32{256}, 0, ErrSecurity},
		{"mixedMissingUser", &Config{User: " "}, []byte{2, 119, 19}, []uint32{256}, 0, ErrUsernameRequired},
		{"mixedAppleMissingUser", &Config{User: " "}, []byte{2, 30, 19}, []uint32{256}, 0, ErrUsernameRequired},
		{"mixedStrict", &Config{RequireTLS: true}, []byte{2, 119, 19}, []uint32{256}, 0, ErrSecurity},
		{"mixedManual", &Config{Auth: AuthVNC}, []byte{2, 119, 19}, []uint32{262}, 0, ErrSecurity},
		{"preferDirectVNC", &Config{Password: vectorPassword}, []byte{2, 2, 19}, []uint32{1}, 0, errRetryPlain},
		{"noPasswordCallback", nil, []byte{2, 2, 19}, []uint32{1}, 1, nil},
		{"manualVNC", &Config{Auth: AuthVNC, Password: vectorPassword}, []byte{2, 2, 19}, []uint32{1, 2, 260, 262}, 2, nil},
		{"manualVNCOnly", &Config{Auth: AuthVNC}, []byte{2, 1, 19}, []uint32{1, 260, 262}, 0, ErrSecurity},
		{"manualVNCRetry", &Config{Auth: AuthVNC}, []byte{2, 2, 19}, []uint32{1, 260, 262}, 0, errRetryPlain},
		{"manualVNCStrict", &Config{Auth: AuthVNC, RequireTLS: true}, []byte{2, 2, 19}, []uint32{1, 2, 260, 262}, 0, ErrSecurity},
		{"manualVeNCrypt", &Config{Auth: AuthVeNCrypt}, []byte{2, 2, 19}, []uint32{1, 2, 256, 257, 258, 259}, 0, ErrSecurity},
		{"missingUser", &Config{Auth: AuthVeNCrypt}, []byte{2, 2, 19}, []uint32{1, 2, 262}, 0, ErrUsernameRequired},
		{"plainRefused", nil, []byte{1, 19}, []uint32{256}, 0, ErrSecurity},
		{"otherOffer", nil, []byte{2, 1, 19}, []uint32{257}, 0, errRetryPlain},
		{"pin", &Config{CertificatePin: &[32]byte{}}, []byte{2, 1, 19}, []uint32{1, 2}, 0, ErrSecurity},
		{"requireTLS", &Config{RequireTLS: true}, []byte{2, 1, 19}, []uint32{1, 2}, 0, ErrSecurity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &handshake{version: 8, cfg: tc.cfg}
			server, result := runAuth(t, h)
			negotiateVeNCrypt(t, server, tc.offer, tc.subtypes, tc.choice)
			if tc.choice == 2 {
				checkVNCVector(t, server)
			}
			if tc.want == nil {
				authStep(t, server, make([]byte, 4), nil)
			}
			if err := <-result; !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.want == nil && (!h.negotiated.VeNCrypt || h.negotiated.SecurityType != tc.choice || h.secure) {
				t.Fatalf("unexpected negotiation %+v, secure=%v", h.negotiated, h.secure)
			}
		})
	}
}

func TestVeNCryptCertificatePolicy(t *testing.T) {
	unexpectedPrompt := func(context.Context) (string, error) {
		t.Error("prompted before verifying the certificate")
		return "", context.Canceled
	}
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	pin := sha256.Sum256(fixture.Certificate().Raw)
	changed := pin
	changed[0] ^= 1
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	trusted := &tls.Config{RootCAs: roots}
	for _, tc := range []struct {
		name    string
		cfg     *Config
		subtype uint32
		want    error
	}{
		{"pinnedNone", &Config{CertificatePin: &pin}, 260, nil},
		{"pinnedVNC", &Config{CertificatePin: &pin, Password: vectorPassword}, 261, nil},
		{"trustedPlain", &Config{TLS: trusted, RequireTLS: true, User: "猫", Password: func(Negotiation) (string, error) { return "test", nil }}, 262, nil},
		{"manualVNC", &Config{Auth: AuthVNC, TLS: trusted, User: "demo", Password: vectorPassword}, 261, nil},
		{"manualStrictVNC", &Config{Auth: AuthVNC, TLS: trusted, RequireTLS: true, Password: vectorPassword}, 261, nil},
		{"manualPinnedVeNCrypt", &Config{Auth: AuthVeNCrypt, CertificatePin: &pin}, 260, nil},
		{"manualVeNCryptVNC", &Config{Auth: AuthVeNCrypt, TLS: trusted, Password: vectorPassword}, 261, nil},
		{"manualVeNCryptPlain", &Config{Auth: AuthVeNCrypt, TLS: trusted, User: "猫", Password: func(Negotiation) (string, error) { return "test", nil }}, 262, nil},
		{"unknownIssuer", &Config{}, 260, ErrTLS},
		{"unknownIssuerPrompt", &Config{PromptUsername: unexpectedPrompt, RequireTLS: true}, 262, ErrTLS},
		{"pinMismatch", &Config{CertificatePin: &changed}, 260, ErrCertificateChanged},
		{"requirePKI", &Config{CertificatePin: &pin, RequireTLS: true, TLS: &tls.Config{InsecureSkipVerify: true}}, 260, ErrTLS},
		{"requireBoth", &Config{CertificatePin: &changed, RequireTLS: true, TLS: trusted}, 260, ErrCertificateChanged},
		{"trustBoth", &Config{CertificatePin: &pin, RequireTLS: true, TLS: trusted}, 260, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &handshake{version: 8, cfg: tc.cfg}
			server, result := runAuth(t, h)
			subtypes := []uint32{1, 2, 256, tc.subtype}
			if tc.cfg.Auth == AuthVNC {
				subtypes = append(subtypes, 260, 262)
			}
			negotiateVeNCrypt(t, server, []byte{3, 1, 2, 19}, subtypes, tc.subtype)
			authStep(t, server, []byte{1}, nil)
			encrypted := tls.Server(server, fixture.TLS)
			if err := encrypted.Handshake(); err != nil && tc.want == nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				switch tc.subtype {
				case 261:
					checkVNCVector(t, encrypted)
				case 262:
					authStep(t, encrypted, nil, append([]byte{0, 0, 0, 3, 0, 0, 0, 4}, "猫test"...))
				}
				authStep(t, encrypted, make([]byte, 4), nil)
			}
			err := <-result
			if !errors.Is(err, tc.want) || h.secure != (err == nil) {
				t.Fatalf("got %v, secure=%v, want %v", err, h.secure, tc.want)
			}
			if err == nil && (!h.negotiated.VeNCrypt || h.negotiated.SecurityType != tc.subtype) {
				t.Fatalf("unexpected negotiation %+v", h.negotiated)
			}
			var failure *tls.CertificateVerificationError
			if tc.want == ErrTLS && !errors.As(err, &failure) {
				t.Fatalf("lost underlying TLS error: %v", err)
			}
		})
	}
	if trusted.ServerName != "" || trusted.InsecureSkipVerify || trusted.VerifyConnection != nil {
		t.Fatal("authentication changed caller TLS settings")
	}
}
