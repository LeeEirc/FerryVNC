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
	"math"
	"math/big"
	"net"
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/ProtonMail/go-crypto/eax"
)

// All four RSA-AES methods share the same key exchange (rfbproto §§7.2.6–10).
func (h *handshake) ra2Auth(method uint32) error {
	size, newHash := 16, sha1.New
	switch method {
	case secRA2, secRA2ne:
	case secRA2_256, secRA2ne256:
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
	stream := &ra2Conn{Conn: h.conn, in: ra2Cipher{aead: in}, out: ra2Cipher{aead: out}}
	if _, err := stream.Write(digest(clientWire, serverWire)); err != nil {
		return err
	}
	subtype, err := stream.in.readProof(h.conn, digest(serverWire, clientWire))
	if err != nil {
		return err
	}
	if err := h.sendRA2Login(stream, subtype); err != nil {
		return err
	}
	// Keep both counters for the encrypted SecurityResult and desktop.
	// The "ne" variants switch back to plaintext immediately after login.
	if h.ra2.FullEncryption() {
		h.conn = stream
	}
	return nil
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

// Record boundaries are independent of RFB messages. The embedded net.Conn
// carries deadlines and cancellation in both directions.
type ra2Conn struct {
	net.Conn
	in, out ra2Cipher
	pending []byte // remainder of an authenticated record, protected by in.mu
}

type ra2Cipher struct {
	mu    sync.Mutex
	aead  cipher.AEAD
	nonce [16]byte
	buf   []byte
	err   error
}

// Each direction has its own little-endian 128-bit message index.
func (s *ra2Cipher) advance() {
	for i := range s.nonce {
		s.nonce[i]++
		if s.nonce[i] != 0 {
			return
		}
	}
	s.err = invalid("RA2 message counter exhausted")
}

func (s *ra2Cipher) readRecord(r io.Reader, limit int) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := u16(header[:])
	if n == 0 || n > limit {
		return nil, invalid("RA2 record length %d", n)
	}
	n += s.aead.Overhead()
	s.buf = slices.Grow(s.buf[:0], n)[:n]
	if _, err := io.ReadFull(r, s.buf); err != nil {
		return nil, err
	}
	data, err := s.aead.Open(s.buf[:0], s.nonce[:], s.buf, header[:])
	if err != nil {
		return nil, ErrAuth
	}
	s.advance()
	return data, nil
}

func (c *ra2Conn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.in.mu.Lock()
	defer c.in.mu.Unlock()
	if len(c.pending) == 0 {
		record, err := c.in.readRecord(c.Conn, math.MaxUint16)
		if err != nil {
			if err == ErrAuth {
				err = invalid("RA2 record authentication failed")
			}
			c.in.err = err
			c.Close()
			return 0, err
		}
		c.pending = record
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *ra2Conn) Write(p []byte) (int, error) {
	s := &c.out
	s.mu.Lock()
	defer s.mu.Unlock()
	written := 0
	for len(p) > 0 {
		if s.err != nil {
			return written, s.err
		}
		n := min(len(p), math.MaxUint16)
		header := [2]byte{byte(n >> 8), byte(n)}
		s.buf = slices.Grow(s.buf[:0], 2+n+s.aead.Overhead())
		s.buf = s.aead.Seal(append(s.buf, header[:]...), s.nonce[:], p[:n], header[:])
		s.advance()
		count, err := c.Conn.Write(s.buf)
		if count != len(s.buf) && err == nil {
			err = io.ErrShortWrite
		}
		if err != nil {
			// Even a partial header makes a retry unsafe on this stream.
			s.err = err
			c.Close()
			return written, err
		}
		p = p[n:]
		written += n
	}
	return written, nil
}

// The server hash and subtype can share a record or span multiple records.
// Never read ahead into the RA2ne plaintext SecurityResult.
func (s *ra2Cipher) readProof(r io.Reader, expected []byte) (byte, error) {
	var proof []byte
	for len(proof) <= len(expected) {
		data, err := s.readRecord(r, len(expected)+1-len(proof))
		if err != nil {
			return 0, err
		}
		proof = append(proof, data...)
		if len(proof) >= len(expected) && subtle.ConstantTimeCompare(proof[:len(expected)], expected) != 1 {
			return 0, ErrAuth
		}
	}
	return proof[len(expected)], nil
}

func (h *handshake) sendRA2Login(out io.Writer, subtype byte) error {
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
	_, err = out.Write(login)
	return err
}
