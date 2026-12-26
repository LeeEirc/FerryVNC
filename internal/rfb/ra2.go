package rfb

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"unicode/utf8"

	"github.com/ProtonMail/go-crypto/eax"
)

// RA2ne and RA2ne_256 protect only the login exchange. SecurityResult
// and all later messages use the original stream (rfbproto §§7.2.6–10).
func (h *handshake) ra2Auth(method uint32) error {
	size, newHash := 16, sha1.New
	switch method {
	case secRA2ne:
	case secRA2ne256:
		size, newHash = 32, sha256.New
	default:
		return ErrSecurity
	}
	server, serverWire, err := readRA2Key(h.conn)
	if err != nil {
		return err
	}
	if err := h.verifyRA2(method, serverWire); err != nil {
		return err
	}
	client, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	if err := h.ctx.Err(); err != nil {
		return err
	}
	n := client.Size()
	clientWire := make([]byte, 4+2*n)
	binary.BigEndian.PutUint32(clientWire, uint32(client.N.BitLen()))
	client.N.FillBytes(clientWire[4 : 4+n])
	big.NewInt(int64(client.E)).FillBytes(clientWire[4+n:])
	if _, err := h.conn.Write(clientWire); err != nil {
		return err
	}

	clientRandom := make([]byte, size)
	defer clear(clientRandom)
	rand.Read(clientRandom)
	encrypted, err := rsa.EncryptPKCS1v15(rand.Reader, server, clientRandom)
	if err != nil {
		return err
	}
	length := binary.BigEndian.AppendUint16(nil, uint16(len(encrypted)))
	if _, err := h.conn.Write(append(length, encrypted...)); err != nil {
		return err
	}
	if _, err := io.ReadFull(h.conn, length); err != nil {
		return err
	}
	if u16(length) != n {
		return invalid("RA2 encrypted random length")
	}
	response := make([]byte, n)
	if _, err := io.ReadFull(h.conn, response); err != nil {
		return err
	}
	// The session-key API requires a random fallback of the expected length.
	// The authenticated server proof below confirms the resulting keys.
	serverRandom := make([]byte, size)
	defer clear(serverRandom)
	rand.Read(serverRandom)
	if err := rsa.DecryptPKCS1v15SessionKey(nil, client, response, serverRandom); err != nil {
		return ErrAuth
	}
	digest := func(first, second []byte) []byte {
		d := newHash()
		d.Write(first)
		d.Write(second)
		return d.Sum(nil)
	}
	channel := func(first, second []byte) (cipher.AEAD, error) {
		key := digest(first, second)
		defer clear(key)
		block, err := aes.NewCipher(key[:size])
		if err != nil {
			return nil, err
		}
		return eax.NewEAX(block)
	}
	out, err := channel(serverRandom, clientRandom)
	if err != nil {
		return err
	}
	in, err := channel(clientRandom, serverRandom)
	if err != nil {
		return err
	}
	if err := writeRA2Record(h.conn, out, 0, digest(clientWire, serverWire)); err != nil {
		return err
	}
	subtype, err := readRA2Proof(h.conn, in, digest(serverWire, clientWire))
	if err != nil {
		return err
	}
	return h.sendRA2Login(out, subtype)
}

// The wire hash includes the bit count and both fixed-width integers,
// including every leading zero of the exponent.
func readRA2Key(r io.Reader) (*rsa.PublicKey, []byte, error) {
	var bits uint32
	if err := binary.Read(r, binary.BigEndian, &bits); err != nil {
		return nil, nil, err
	}
	if bits < 1024 || bits > 8192 {
		return nil, nil, invalid("RA2 RSA key size %d", bits)
	}
	n := (bits + 7) / 8
	wire := make([]byte, 4+2*n)
	binary.BigEndian.PutUint32(wire, bits)
	if _, err := io.ReadFull(r, wire[4:]); err != nil {
		return nil, nil, err
	}
	modulus := new(big.Int).SetBytes(wire[4 : 4+n])
	exponent := new(big.Int).SetBytes(wire[4+n:])
	if modulus.BitLen() != int(bits) || modulus.Bit(0) == 0 ||
		exponent.BitLen() > 31 || exponent.Bit(0) == 0 || exponent.Int64() < 3 {
		return nil, nil, invalid("RA2 RSA public key")
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}, wire, nil
}

func writeRA2Record(w io.Writer, aead cipher.AEAD, index byte, data []byte) error {
	nonce := [16]byte{index}
	header := binary.BigEndian.AppendUint16(nil, uint16(len(data)))
	sealed := aead.Seal(nil, nonce[:], data, header)
	_, err := w.Write(append(header, sealed...))
	return err
}

// The server hash and subtype can share a record or span multiple records.
// At most 33 nonempty records fit, so only the low byte of the little-endian
// counter changes. Never read ahead into the plaintext SecurityResult.
func readRA2Proof(r io.Reader, aead cipher.AEAD, expected []byte) (byte, error) {
	var nonce [16]byte
	var header [2]byte
	var proof []byte
	for len(proof) <= len(expected) {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return 0, err
		}
		n := u16(header[:])
		if n == 0 || n > len(expected)+1-len(proof) {
			return 0, invalid("RA2 server proof length")
		}
		record := make([]byte, n+aead.Overhead())
		if _, err := io.ReadFull(r, record); err != nil {
			return 0, err
		}
		data, err := aead.Open(nil, nonce[:], record, header[:])
		if err != nil {
			return 0, ErrAuth
		}
		nonce[0]++
		proof = append(proof, data...)
		if len(proof) >= len(expected) && subtle.ConstantTimeCompare(proof[:len(expected)], expected) != 1 {
			return 0, ErrAuth
		}
	}
	return proof[len(expected)], nil
}

func (h *handshake) sendRA2Login(out cipher.AEAD, subtype byte) error {
	if subtype != 1 && subtype != 2 {
		return invalid("RA2 login subtype %d", subtype)
	}
	h.negotiated.RA2Subtype = subtype
	if expected := h.cfg.Match; expected != nil && *expected != h.negotiated {
		return fmt.Errorf("%w: auxiliary connection negotiated a different RA2 login subtype", ErrSecurity)
	}
	var user string
	if subtype == 1 {
		user = h.cfg.User
		if user == "" {
			return fmt.Errorf("%w for RA2", ErrUsernameRequired)
		}
		if len(user) > 255 || !utf8.ValidString(user) {
			return fmt.Errorf("%w: RA2 requires a UTF-8 username of 1–255 bytes", ErrAuth)
		}
	}
	password, err := h.password()
	if err != nil {
		return err
	}
	if len(password) > 255 || !utf8.ValidString(password) {
		return fmt.Errorf("%w: RA2 requires a UTF-8 password of at most 255 bytes", ErrAuth)
	}
	login := make([]byte, 2+len(user)+len(password))
	defer clear(login)
	login[0] = byte(len(user))
	copy(login[1:], user)
	login[1+len(user)] = byte(len(password))
	copy(login[2+len(user):], password)
	return writeRA2Record(h.conn, out, 1, login)
}
