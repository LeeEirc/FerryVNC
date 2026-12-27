package rfb

import (
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"
)

// UltraVNC MS-Logon protects the two credentials only. None of the
// versions authenticates the peer or wraps the subsequent RFB stream.
func (h *handshake) msLogon(method uint32) error {
	const userLen, passLen = 256, 64
	user := h.cfg.User
	if strings.TrimSpace(user) == "" {
		return ErrUsernameRequired
	}
	valid := func(s string, n int) bool {
		return len(s) < n && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
	}
	if !valid(user, userLen) {
		return fmt.Errorf("%w: MS-Logon requires a UTF-8 username of at most 255 bytes", ErrAuth)
	}
	reply, shared, err := msLogonExchange(h.conn, method)
	if err != nil {
		return err
	}
	defer clear(shared)
	password, err := h.password()
	if err != nil {
		return err
	}
	if !valid(password, passLen) {
		return fmt.Errorf("%w: MS-Logon requires a UTF-8 password of at most 63 bytes", ErrAuth)
	}

	var fields [userLen + passLen]byte
	defer clear(fields[:])
	rand.Read(fields[:])
	name, pass := fields[:userLen], fields[userLen:]
	name[copy(name, user)] = 0
	pass[copy(pass, password)] = 0
	if method == secMSLogonIV {
		reply, err = sealMSLogonIV(reply, shared, name, pass)
		if err != nil {
			return err
		}
	} else {
		// MS-Logon II and III use the VNC bit order on the DES key,
		// but the original bytes as the IV for each independent field.
		var key [des.BlockSize]byte
		defer clear(key[:])
		for i := range key {
			key[i] = bits.Reverse8(shared[i])
		}
		block, err := des.NewCipher(key[:])
		if err != nil {
			return err
		}
		iv := shared[:des.BlockSize]
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(name, name)
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(pass, pass)
		reply = append(reply, fields[:]...)
	}
	_, err = h.conn.Write(reply)
	return err
}

func msLogonExchange(r io.Reader, method uint32) (public, shared []byte, err error) {
	switch method {
	case secMSLogonII, secMSLogonLegacy:
		return msLogonDH(r)
	case secMSLogonIII, secMSLogonIV:
	default:
		return nil, nil, ErrSecurity
	}
	var wire [32]byte
	if _, err := io.ReadFull(r, wire[:]); err != nil {
		return nil, nil, err
	}
	curve := ecdh.X25519()
	server, err := curve.NewPublicKey(wire[:])
	if err != nil {
		return nil, nil, invalid("MS-Logon server key")
	}
	client, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	shared, err = client.ECDH(server)
	if err != nil {
		return nil, nil, invalid("MS-Logon key exchange")
	}
	if method == secMSLogonIII {
		digest := sha256.Sum256(shared)
		clear(shared)
		shared = digest[:]
	}
	return client.PublicKey().Bytes(), shared, nil
}

// rfbproto MSLogonII. All integers occupy exactly eight bytes, big-endian.
func msLogonDH(r io.Reader) (public, shared []byte, err error) {
	var params [24]byte
	if _, err := io.ReadFull(r, params[:]); err != nil {
		return nil, nil, err
	}
	g := new(big.Int).SetBytes(params[:8])
	p := new(big.Int).SetBytes(params[8:16])
	peer := new(big.Int).SetBytes(params[16:])
	one := big.NewInt(1)
	limit := new(big.Int).Sub(p, one)
	if g.Cmp(one) <= 0 || g.Cmp(limit) >= 0 || peer.Cmp(one) <= 0 || peer.Cmp(limit) >= 0 || !p.ProbablyPrime(16) {
		return nil, nil, invalid("MS-Logon DH parameters")
	}
	private, err := rand.Int(rand.Reader, new(big.Int).Sub(p, big.NewInt(3)))
	if err != nil {
		return nil, nil, err
	}
	private.Add(private, big.NewInt(2))
	pub := new(big.Int).Exp(g, private, p)
	secret := new(big.Int).Exp(peer, private, p)
	return pub.FillBytes(make([]byte, 8)), secret.FillBytes(make([]byte, 8)), nil
}

// UltraVNC AuthMsLogonIV uses keyed BLAKE2b with a distinct output size
// for the key and nonces. Each credential carries its own authentication tag.
func sealMSLogonIV(dst, shared, user, password []byte) ([]byte, error) {
	derive := func(label string, size int) ([]byte, error) {
		h, err := blake2b.New(size, shared)
		if err != nil {
			return nil, err
		}
		h.Write([]byte(label))
		return h.Sum(nil), nil
	}
	key, err := derive("uvnc-mslogon4-key", chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	userNonce, err := derive("uvnc-mslogon4-user", aead.NonceSize())
	if err != nil {
		return nil, err
	}
	passNonce, err := derive("uvnc-mslogon4-passwd", aead.NonceSize())
	if err != nil {
		return nil, err
	}
	dst = aead.Seal(dst, userNonce, user, nil)
	return aead.Seal(dst, passNonce, password, nil), nil
}
