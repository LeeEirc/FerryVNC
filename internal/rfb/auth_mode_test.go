package rfb

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
)

func TestAuthModeValidationBeforeIO(t *testing.T) {
	for _, tc := range []struct {
		mode AuthMode
		user string
		tls  bool
		want string
	}{
		{"other", "", false, "未知"},
		{AuthApple, "  ", false, "用户名"},
		{AuthApple, "demo", true, "TLS"},
		{AuthRA2, "", true, "TLS"},
		{AuthRA2_256, "", true, "TLS"},
		{AuthRA2ne, "", true, "TLS"},
		{AuthRA2ne256, "", true, "TLS"},
	} {
		if tc.mode.SupportsTLS() {
			t.Fatalf("mode %q should not support TLS", tc.mode)
		}
		cfg := &Config{Auth: tc.mode, User: tc.user, RequireTLS: tc.tls}
		cfg.Dial = func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("dialed with an invalid authentication configuration")
			return nil, nil
		}
		_, dialErr := Dial(t.Context(), "unused:5900", cfg)
		_, connErr := NewConn(t.Context(), nil, cfg)
		for _, err := range []error{tc.mode.Validate(tc.tls, tc.user), dialErr, connErr} {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("mode %q: got %v, want %q", tc.mode, err, tc.want)
			}
		}
	}
	for _, mode := range []AuthMode{AuthAuto, AuthVNC, AuthVeNCrypt} {
		if err := mode.Validate(true, ""); !mode.SupportsTLS() || err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
	}
}

func TestAppleUsernameRequired(t *testing.T) {
	server, done := runAuth(t, &handshake{version: 8, minor: 889})
	authStep(t, server, []byte{1, 30}, nil)
	if err := <-done; !errors.Is(err, ErrUsernameRequired) || !errors.Is(err, ErrAuth) {
		t.Fatalf("missing Apple user: %v", err)
	}
}

func TestPasswordUsesNegotiatedMethod(t *testing.T) {
	declined := errors.New("password unavailable")
	want := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 2, VeNCrypt: true}
	cfg := &Config{Auth: AuthVNC, Password: func(n Negotiation) (string, error) {
		if n != want {
			t.Errorf("credential request for %+v, want %+v", n, want)
		}
		return "", declined
	}}
	server, done := runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg})
	negotiateVeNCrypt(t, server, []byte{2, 2, 19}, []uint32{2}, 2)
	authStep(t, server, make([]byte, 16), nil)
	if err := <-done; err != declined {
		t.Fatalf("callback error changed: %v", err)
	}

	// A direct VNC auxiliary stream has the same final method number
	// but a different negotiation. Reject it before asking for a password.
	cfg.Match = &want
	server, done = runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg})
	authStep(t, server, []byte{1, 2}, []byte{2})
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("auxiliary stream accepted direct VNC: %v", err)
	}
}

func TestManualAuthSelection(t *testing.T) {
	for _, tc := range []struct {
		mode   AuthMode
		method byte
	}{
		{AuthApple, 30},
		{AuthRA2, 5},
		{AuthRA2_256, 129},
		{AuthRA2ne, 6},
		{AuthRA2ne256, 130},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			h := &handshake{version: 8, minor: 8, cfg: &Config{Auth: tc.mode, User: "demo"}}
			server, done := runAuth(t, h)
			authStep(t, server, []byte{8, 1, 2, 5, 6, 19, 30, 129, 130}, []byte{tc.method})
			// Stop before the server key exchange.
			server.Close()
			if err := <-done; !errors.Is(err, io.EOF) || h.negotiated.SecurityType != uint32(tc.method) || h.negotiated.VeNCrypt {
				t.Fatalf("unexpected method %+v, error %v", h.negotiated, err)
			}
		})
	}
}

func TestManualAuthRejectsOtherMethods(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     Config
		version int
		offer   []byte
	}{
		{"legacy none", Config{Auth: AuthVNC}, 3, []byte{0, 0, 0, 1}},
		{"legacy vnc", Config{Auth: AuthApple, User: "demo"}, 3, []byte{0, 0, 0, 2}},
		{"vnc", Config{Auth: AuthVNC}, 7, []byte{4, 1, 6, 30, 130}},
		{"vnc strict", Config{Auth: AuthVNC, RequireTLS: true}, 8, []byte{2, 1, 2}},
		{"apple", Config{Auth: AuthApple, User: "demo"}, 8, []byte{5, 1, 2, 6, 19, 130}},
		{"ra2", Config{Auth: AuthRA2}, 8, []byte{6, 1, 2, 6, 19, 129, 130}},
		{"ra2_256", Config{Auth: AuthRA2_256}, 8, []byte{6, 1, 2, 5, 6, 19, 130}},
		{"ra2 strict", Config{RequireTLS: true}, 8, []byte{4, 5, 6, 129, 130}},
		{"ra2 pinned", Config{CertificatePin: &[32]byte{}}, 8, []byte{2, 5, 129}},
		{"ra2ne", Config{Auth: AuthRA2ne}, 8, []byte{5, 1, 2, 19, 30, 130}},
		{"ra2ne256", Config{Auth: AuthRA2ne256}, 8, []byte{5, 1, 2, 6, 19, 30}},
		{"vencrypt", Config{Auth: AuthVeNCrypt}, 8, []byte{5, 1, 2, 6, 30, 130}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, done := runAuth(t, &handshake{version: tc.version, cfg: &tc.cfg})
			authStep(t, server, tc.offer, nil)
			if err := <-done; !errors.Is(err, ErrSecurity) {
				t.Fatalf("unexpected result %v", err)
			}
		})
	}
}

func TestManualVNCAfterUltra(t *testing.T) {
	for _, allow := range []bool{true, false} {
		cfg := &Config{Auth: AuthVNC, Password: vectorPassword, User: "demo"}
		h := &handshake{version: 8, minor: 8, cfg: cfg}
		server, done := runAuth(t, h)
		authStep(t, server, []byte{2, 17, 2}, []byte{17})
		authStep(t, server, []byte{255, 255, 255, 255}, nil)
		if !allow {
			authStep(t, server, []byte{4, 1, 6, 30, 130}, nil)
			if err := <-done; !errors.Is(err, ErrSecurity) {
				t.Fatalf("accepted another method after AuthContinue: %v", err)
			}
			continue
		}
		authStep(t, server, []byte{5, 1, 2, 6, 30, 130}, []byte{2})
		checkVNCVector(t, server)
		authStep(t, server, make([]byte, 4), nil)
		if err := <-done; err != nil || !h.negotiated.UltraVNC || h.negotiated.VeNCrypt {
			t.Fatalf("VNC after AuthContinue: %+v, %v", h.negotiated, err)
		}
	}
}

func TestAutoRSAEncryptionPreference(t *testing.T) {
	for _, tc := range []struct {
		offers []byte
		want   byte
		name   string
	}{
		{[]byte{4, 6, 130, 5, 129}, 129, "RA2_256"},
		{[]byte{3, 6, 130, 5}, 5, "RA2"},
		{[]byte{2, 6, 130}, 130, "RA2ne_256"},
		{[]byte{1, 6}, 6, "RA2ne"},
	} {
		h := &handshake{version: 8}
		server, done := runAuth(t, h)
		authStep(t, server, tc.offers, []byte{tc.want})
		server.Close()
		if err := <-done; !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		id := RA2Identity{SecurityType: h.negotiated.SecurityType}
		if id.Name() != tc.name {
			t.Errorf("negotiated %s, want %s", id.Name(), tc.name)
		}
	}
}

func TestVeNCryptRSAEncryption(t *testing.T) {
	for _, tc := range []struct {
		cfg    *Config
		choice uint32
		want   error
	}{
		{nil, 129, io.EOF},
		{&Config{RequireTLS: true}, 0, ErrSecurity},
		{&Config{CertificatePin: &[32]byte{}}, 0, ErrSecurity},
		{&Config{Auth: AuthVeNCrypt}, 0, ErrSecurity},
	} {
		h := &handshake{version: 8, cfg: tc.cfg}
		server, done := runAuth(t, h)
		negotiateVeNCrypt(t, server, []byte{1, 19}, []uint32{1, 2, 5, 6, 129, 130}, tc.choice)
		server.Close()
		if err := <-done; !errors.Is(err, tc.want) || !h.negotiated.VeNCrypt || h.negotiated.SecurityType != tc.choice {
			t.Fatalf("got %+v, %v, want %d, %v", h.negotiated, err, tc.choice, tc.want)
		}
	}
	// A direct encrypted method was available before VeNCrypt. Do not
	// downgrade to login-only encryption on this socket or on the retry.
	h := &handshake{version: 8}
	server, done := runAuth(t, h)
	negotiateVeNCrypt(t, server, []byte{2, 5, 19}, []uint32{1, 2, 130}, 0)
	if err := <-done; !errors.Is(err, errRetryPlain) || h.retry != (loginRetry{method: secRA2}) {
		t.Fatalf("direct RA2 fallback: %+v, %v", h.retry, err)
	}
	server, done = runAuth(t, &handshake{version: 8, retry: h.retry})
	authStep(t, server, []byte{2, 19, 130}, nil)
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("changed method on redial: %v", err)
	}
}

func TestNegotiationUsesPassword(t *testing.T) {
	for method, want := range map[uint32]bool{
		0: false, 1: false, 2: true, 5: true, 6: true, 30: true, 129: true, 130: true,
		260: false, 261: true, 262: true, 999: false,
	} {
		n := Negotiation{SecurityType: method}
		if n.UsesPassword() != want {
			t.Errorf("method %d: want UsesPassword() = %t", method, want)
		}
	}
}
