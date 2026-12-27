package rfb

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"
)

func TestMSLogonWire(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method uint32
	}{
		{"legacy", secMSLogonLegacy},
		{"II", secMSLogonII},
		{"III", secMSLogonIII},
		{"IV", secMSLogonIV},
		{"prompt", secMSLogonIV},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const user = "DOMAIN\\用户"
			password := strings.Repeat("测", 21)
			confirmed := false
			cfg := &Config{User: user}
			if tc.name == "prompt" {
				cfg.User = ""
				cfg.PromptUsername = func(context.Context) (string, error) {
					if !confirmed {
						t.Error("prompted before confirming MS-Logon")
					}
					return user, nil
				}
			}
			cfg.ConfirmUnverified = func(_ context.Context, n Negotiation) error {
				confirmed = n.SecurityType == tc.method
				return nil
			}
			cfg.Password = func(n Negotiation) (string, error) {
				if !confirmed || n.SecurityType != tc.method {
					t.Errorf("unexpected credential type %d", n.SecurityType)
				}
				return password, nil
			}
			h := &handshake{minor: 8, version: 8, cfg: cfg}
			if tc.method == secMSLogonLegacy {
				h.version, h.minor = 3, 6
			}
			server, done := runAuth(t, h)
			if tc.method == secMSLogonLegacy {
				authStep(t, server, []byte{255, 255, 255, 250}, nil)
			} else {
				authStep(t, server, []byte{1, 17}, []byte{17})
				authStep(t, server, []byte{255, 255, 255, 255}, nil)
				authStep(t, server, []byte{1, byte(tc.method)}, []byte{byte(tc.method)})
			}
			read := testpeer.New(t, server).ReadN
			var shared []byte
			if tc.method == secMSLogonLegacy || tc.method == secMSLogonII {
				g, p, x := big.NewInt(7), big.NewInt(2147483647), big.NewInt(321)
				pub := new(big.Int).Exp(g, x, p)
				params := binary.BigEndian.AppendUint64(nil, g.Uint64())
				params = binary.BigEndian.AppendUint64(params, p.Uint64())
				authStep(t, server, binary.BigEndian.AppendUint64(params, pub.Uint64()), nil)
				client := new(big.Int).SetBytes(read(8))
				shared = new(big.Int).Exp(client, x, p).FillBytes(make([]byte, 8))
			} else {
				priv, err := ecdh.X25519().GenerateKey(rand.Reader)
				if err != nil {
					t.Fatal(err)
				}
				authStep(t, server, priv.PublicKey().Bytes(), nil)
				client, err := ecdh.X25519().NewPublicKey(read(32))
				if err != nil {
					t.Fatal(err)
				}
				shared, err = priv.ECDH(client)
				if err != nil {
					t.Fatal(err)
				}
			}
			check := func(got []byte, want string) {
				t.Helper()
				if !bytes.HasPrefix(got, []byte(want+"\x00")) {
					t.Fatal("incorrect MS-Logon field")
				}
			}
			if tc.method == secMSLogonIV {
				derive := func(n int, label string) []byte {
					h, err := blake2b.New(n, shared)
					if err != nil {
						t.Fatal(err)
					}
					io.WriteString(h, "uvnc-mslogon4-"+label)
					return h.Sum(nil)
				}
				aead, err := chacha20poly1305.NewX(derive(32, "key"))
				if err != nil {
					t.Fatal(err)
				}
				open := func(n int, label string) []byte {
					data, err := aead.Open(nil, derive(24, label), read(n+16), nil)
					if err != nil {
						t.Fatal(err)
					}
					return data
				}
				check(open(256, "user"), user)
				check(open(64, "passwd"), password)
			} else {
				if tc.method == secMSLogonIII {
					digest := sha256.Sum256(shared)
					shared = digest[:8]
				}
				key := bytes.Clone(shared)
				for i := range key {
					key[i] = bits.Reverse8(key[i])
				}
				block, err := des.NewCipher(key)
				if err != nil {
					t.Fatal(err)
				}
				open := func(n int) []byte {
					b := read(n)
					cipher.NewCBCDecrypter(block, shared).CryptBlocks(b, b)
					return b
				}
				check(open(256), user)
				check(open(64), password)
			}
			authStep(t, server, make([]byte, 4), nil)
			if err := <-done; err != nil || h.secure {
				t.Fatalf("expected login followed by unencrypted RFB, got %v", err)
			}
		})
	}
}

func TestMSLogonRequiresConfirmation(t *testing.T) {
	for _, mode := range []AuthMode{AuthAuto, AuthMSLogon} {
		cfg := &Config{Auth: mode, User: "demo", Password: func(Negotiation) (string, error) {
			t.Error("requested a password without confirmation")
			return "", ErrAuth
		}}
		want := ErrSecurity
		if mode == AuthMSLogon {
			cfg.ConfirmUnverified = func(context.Context, Negotiation) error { return context.Canceled }
			want = context.Canceled
		}
		server, done := runAuth(t, &handshake{minor: 8, version: 8, cfg: cfg})
		authStep(t, server, []byte{4, secVNC, secMSLogonII, secMSLogonIII, secMSLogonIV}, []byte{secMSLogonIV})
		if err := <-done; !errors.Is(err, want) {
			t.Fatalf("mode %q got %v, want %v", mode, err, want)
		}
	}
}

func TestMSLogonIVInterop(t *testing.T) {
	// Independent UltraVNC-style vector generated using libsodium's
	// crypto_generichash and crypto_aead_xchacha20poly1305_ietf_encrypt.
	shared := make([]byte, 32)
	for i := range shared {
		shared[i] = byte(i)
	}
	name, pass := make([]byte, 256), make([]byte, 64)
	copy(name, "demo")
	copy(pass, "test")
	got, err := sealMSLogonIV(nil, shared, name, pass)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(got)) != "916f91178f31b3b64385cc7c8367f41cbfcefc99859fe5cf936d5795ee8dea8e" {
		t.Fatalf("MS-Logon IV interoperability: %v", err)
	}
}

func TestMSLogonValidation(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	validKey := key.PublicKey().Bytes()
	for _, tc := range []struct {
		method uint32
		user   string
		offer  []byte
		pass   string
		want   error
	}{
		{secMSLogonII, "", nil, "", ErrUsernameRequired},
		{secMSLogonII, "name\x00suffix", nil, "", ErrAuth},
		{secMSLogonIII, strings.Repeat("x", 256), nil, "", ErrAuth},
		{secMSLogonIV, "\xff", nil, "", ErrAuth},
		{secMSLogonII, "demo", make([]byte, 24), "", ErrProtocol},
		{secMSLogonIII, "demo", make([]byte, 32), "", ErrProtocol},
		{secMSLogonIV, "demo", make([]byte, 32), "", ErrProtocol},
		{secMSLogonIV, "demo", validKey, strings.Repeat("a", 64), ErrAuth},
		{secMSLogonIII, "demo", validKey, "bad\x00password", ErrAuth},
	} {
		client, server := net.Pipe()
		server.SetDeadline(time.Now().Add(time.Second))
		h := &handshake{ctx: t.Context(), conn: client, cfg: &Config{User: tc.user, Password: func(Negotiation) (string, error) {
			if tc.pass == "" {
				t.Error("requested password before checking user and server key")
			}
			return tc.pass, nil
		}}}
		done := make(chan error, 1)
		go func() {
			defer client.Close()
			done <- h.msLogon(tc.method)
		}()
		authStep(t, server, tc.offer, nil)
		if n, err := server.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Fatal("expected no credentials after validation failure")
		}
		server.Close()
		if err := <-done; !errors.Is(err, tc.want) {
			t.Fatalf("type %d got %v, want %v", tc.method, err, tc.want)
		}
	}
}
