package rfb

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/ProtonMail/go-crypto/eax"
)

func testRA2Cipher(t *testing.T, key []byte) cipher.AEAD {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	a, err := eax.NewEAX(block)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func testRA2Record(a cipher.AEAD, index uint64, msg []byte) []byte {
	var nonce [16]byte
	binary.LittleEndian.PutUint64(nonce[:], index)
	header := []byte{byte(len(msg) >> 8), byte(len(msg))}
	return append(header, a.Seal(nil, nonce[:], msg, header)...)
}

func TestRA2Wire(t *testing.T) {
	// Use different RSA sizes for the two directions.
	server, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	serverKey := append([]byte{0, 0, 12, 0}, server.N.Bytes()...)
	serverKey = append(serverKey, make([]byte, server.Size())...)
	binary.BigEndian.PutUint32(serverKey[len(serverKey)-4:], uint32(server.E))
	clientKeys := make(map[string]bool)
	for _, tc := range []struct {
		name            string
		method, subtype byte
		want            error
	}{
		{"username", 6, 1, nil},
		{"password256", 130, 2, nil},
		{"rejected", 6, 2, ErrAuth},
		{"random length", 130, 1, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, password := strings.Repeat("猫", 85), strings.Repeat("x", 252)+"云"
			asked := false
			cfg := &Config{
				User: user,
				Password: func(n Negotiation) (string, error) {
					if n.SecurityType != uint32(tc.method) || n.RA2Subtype != tc.subtype || n.VeNCrypt {
						t.Errorf("unexpected credential request for %+v", n)
					}
					asked = true
					return password, nil
				},
				VerifyRA2: func(context.Context, RA2Identity) error { return nil },
			}
			ultra := tc.method == 130 && tc.want == nil
			if ultra {
				cfg.Match = &Negotiation{AdvertisedMinor: 8, Minor: 8, SecurityType: 130, RA2Subtype: 2, UltraVNC: true}
			}
			h := &handshake{version: 8, minor: 8, cfg: cfg}
			conn, result := runAuth(t, h)
			p := testpeer.New(t, conn)
			if ultra {
				p.Send([]byte{3, 17, 6, 130})
				p.Want([]byte{17})
				p.Send([]byte{255, 255, 255, 255, 4, 1, 2, 6, 130})
			} else {
				p.Send([]byte{3, 1, 2, tc.method})
			}
			p.Want([]byte{tc.method})
			p.Send(serverKey)
			clientKey := p.ReadN(4 + 2*256)
			if binary.BigEndian.Uint32(clientKey) != 2048 || clientKeys[string(clientKey)] {
				t.Fatal("expected a fresh 2048-bit client key")
			}
			clientKeys[string(clientKey)] = true
			if new(big.Int).SetBytes(clientKey[260:]).Cmp(big.NewInt(65537)) != 0 {
				t.Fatal("incorrect padded exponent")
			}
			client := &rsa.PublicKey{N: new(big.Int).SetBytes(clientKey[4:260]), E: 65537}
			size := 16
			if tc.method == 130 {
				size = 32
			}
			digest := func(a, b []byte) []byte {
				data := bytes.Join([][]byte{a, b}, nil)
				if tc.method == 130 {
					hash := sha256.Sum256(data)
					return hash[:]
				}
				hash := sha1.Sum(data)
				return hash[:]
			}
			p.Want([]byte{1, 128})
			ciphertext := p.ReadN(server.Size())
			if tc.want == ErrProtocol {
				p.Send([]byte{0, 255})
				if err := <-result; !errors.Is(err, tc.want) || asked {
					t.Fatal("accepted incorrect encrypted random length", err)
				}
				return
			}
			cr, sr := make([]byte, size), make([]byte, size)
			rand.Read(cr)
			rand.Read(sr)
			if err := rsa.DecryptPKCS1v15SessionKey(nil, server, ciphertext, cr); err != nil {
				t.Fatal(err)
			}
			sealed, err := rsa.EncryptPKCS1v15(rand.Reader, client, sr)
			if err != nil {
				t.Fatal(err)
			}
			p.Send(append([]byte{1, 0}, sealed...))
			in := testRA2Cipher(t, digest(sr, cr)[:size])
			out := testRA2Cipher(t, digest(cr, sr)[:size])
			p.Want(testRA2Record(in, 0, digest(clientKey, serverKey)))
			proof := digest(serverKey, clientKey)
			parts := [][]byte{proof, {tc.subtype}}
			if tc.method == 130 {
				parts = [][]byte{proof[:1], proof[1:17], append(proof[17:], tc.subtype)}
			} else if tc.want == ErrAuth {
				parts = [][]byte{append(proof, tc.subtype)}
			}
			for i, part := range parts {
				p.Send(testRA2Record(out, uint64(i), part))
			}
			if tc.subtype == 2 {
				user = ""
			}
			login := append([]byte{byte(len(user))}, user...)
			login = append(append(login, byte(len(password))), password...)
			expect := testRA2Record(in, 1, login)
			if !bytes.Equal(p.ReadN(len(expect)), expect) {
				t.Fatal("incorrect encrypted credentials")
			}
			// SecurityResult and its optional reason are already plaintext.
			if tc.want == ErrAuth {
				p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 2, 'n', 'o'})
			} else {
				p.Send(make([]byte, 4))
			}
			err = <-result
			if !errors.Is(err, tc.want) || (tc.want == ErrAuth && !strings.Contains(err.Error(), "no")) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if h.negotiated.UltraVNC != ultra || h.negotiated.SecurityType != uint32(tc.method) || h.negotiated.RA2Subtype != tc.subtype ||
				h.secure || h.ra2.SecurityType != uint32(tc.method) || h.ra2.Fingerprint != sha256.Sum256(serverKey) {
				t.Fatal("incorrect security status or server key binding")
			}
		})
	}
}

func TestRA2AuxiliaryMismatch(t *testing.T) {
	main := Negotiation{AdvertisedMinor: 8, Minor: 8, SecurityType: 130, RA2Subtype: 2}
	cfg := &Config{Match: &main, Password: func(Negotiation) (string, error) {
		t.Error("requested a password for a different login subtype")
		return "", ErrAuth
	}}
	server, done := runAuth(t, &handshake{version: 8, minor: 8, cfg: cfg})
	authStep(t, server, []byte{1, 6}, []byte{6})
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("expected rejection before key exchange, got %v", err)
	}

	for _, tc := range []struct{ desktop, auxiliary byte }{{1, 2}, {2, 1}, {0, 2}} {
		main.RA2Subtype = tc.desktop
		h := handshake{cfg: cfg, negotiated: Negotiation{AdvertisedMinor: 8, Minor: 8, SecurityType: 130}}
		if err := h.sendRA2Login(nil, tc.auxiliary); !errors.Is(err, ErrSecurity) {
			t.Fatalf("expected rejection before credential lookup for %+v, got %v", tc, err)
		}
	}
}

func TestRA2KeyCheckBeforeLogin(t *testing.T) {
	key := make([]byte, 4+512)
	key[2], key[4], key[259], key[513], key[515] = 8, 0x80, 1, 1, 1
	declined := errors.New("declined server key")
	for _, tc := range []struct {
		name string
		wire []byte
		want error
	}{
		{"small", []byte{0, 0, 3, 255}, ErrProtocol},
		{"large", []byte{0, 0, 32, 1}, ErrProtocol},
		{"missing modulus", append([]byte{0, 0, 8, 0}, make([]byte, 512)...), ErrProtocol},
		{"invalid exponent", append(bytes.Clone(key[:515]), 2), ErrProtocol},
		{"declined", key, declined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{
				VerifyRA2: func(context.Context, RA2Identity) error { return declined },
				Password:  func(Negotiation) (string, error) { t.Error("password requested before approval"); return "", nil },
			}
			server, result := runAuth(t, &handshake{version: 8, cfg: cfg})
			authStep(t, server, []byte{1, 6}, []byte{6})
			authStep(t, server, tc.wire, nil)
			if err := <-result; !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRA2ProofBounds(t *testing.T) {
	a := testRA2Cipher(t, make([]byte, 16))
	hash := make([]byte, 20)
	// Reading the last authenticated byte must not drain the raw stream.
	wire := new(bytes.Buffer)
	for i, b := range append(hash, 2) {
		wire.Write(testRA2Record(a, uint64(i), []byte{b}))
	}
	status := []byte{0, 0, 0, 1}
	wire.Write(status)
	if subtype, err := readRA2Proof(wire, a, hash); err != nil || subtype != 2 || !bytes.Equal(wire.Bytes(), status) {
		t.Fatal("incorrect boundary after server proof", err)
	}
	badTag := testRA2Record(a, 0, hash)
	badTag[len(badTag)-1] ^= 1
	for _, tc := range []struct {
		data []byte
		want error
	}{
		{[]byte{0, 0}, ErrProtocol},
		{[]byte{0, 22}, ErrProtocol},
		{badTag, ErrAuth},
		{testRA2Record(a, 0, bytes.Repeat([]byte{1}, 20)), ErrAuth},
	} {
		if _, err := readRA2Proof(bytes.NewReader(tc.data), a, hash); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}

func TestRA2LoginBounds(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	long := strings.Repeat("云", 86)
	for _, tc := range []struct {
		subtype        byte
		user, password string
		want           error
	}{
		{1, "", "x", ErrUsernameRequired},
		{1, long, "x", ErrAuth},
		{2, "", long, ErrAuth},
		{3, "", "x", ErrProtocol},
	} {
		cfg := &Config{User: tc.user, Password: func(Negotiation) (string, error) { return tc.password, nil }}
		h := handshake{ctx: t.Context(), conn: client, cfg: cfg}
		if err := h.sendRA2Login(nil, tc.subtype); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}
