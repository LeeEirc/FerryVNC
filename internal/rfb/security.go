package rfb

import (
	"crypto/aes"
	"crypto/des"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"slices"
	"strings"
)

const (
	secNone     = 1
	secVNC      = 2
	secRA2ne    = 6
	secUltra    = 17
	secVeNCrypt = 19
	secApple    = 30
	secRA2ne256 = 130

	authContinue = 0xffffffff

	subX509None  = 260
	subX509VNC   = 261
	subX509Plain = 262
)

// RA2Identity identifies the server key in its complete RFB wire encoding,
// including the length field and the padded public exponent.
type RA2Identity struct {
	SecurityType uint32
	Fingerprint  [32]byte
}

func (id RA2Identity) Name() string {
	if id.SecurityType == secRA2ne256 {
		return "RA2ne_256"
	}
	return "RA2ne"
}

func (h *handshake) verifyRA2(method uint32, serverKeyWire []byte) error {
	if h.cfg.VerifyRA2 == nil {
		return fmt.Errorf("%w: RA2ne requires server key verification", ErrSecurity)
	}
	id := RA2Identity{SecurityType: method, Fingerprint: sha256.Sum256(serverKeyWire)}
	if err := h.cfg.VerifyRA2(h.ctx, id); err != nil {
		return err
	}
	if err := h.deadline(); err != nil {
		return err
	}
	h.ra2 = id
	return nil
}

// RFC 6143 §§7.1–7.2. Only the original None handshake skips
// SecurityResult in RFB 3.3 and 3.7.
func (h *handshake) authenticate() error {
	h.negotiated = Negotiation{AdvertisedMinor: h.minor, Minor: h.version, UltraVNC: h.minor == 6}
	method, err := h.securityType()
	if err != nil {
		return err
	}
	// Type 17 identifies an UltraVNC viewer. WinVNC sends AuthContinue
	// followed by a fresh list on this stream. It is not a login method.
	if method == secUltra {
		if err := h.securityResult(authContinue); err != nil {
			return err
		}
		h.negotiated.UltraVNC = true
		method, err = h.securityType()
		if err != nil {
			return err
		}
	}
	h.negotiated.SecurityType = method
	if h.cfg.Match != nil {
		expected := *h.cfg.Match
		if method == secRA2ne || method == secRA2ne256 {
			// The server sends its login subtype after the key exchange.
			expected.RA2Subtype = 0
		}
		if expected != h.negotiated {
			return fmt.Errorf("%w: auxiliary connection negotiated different security or protocol", ErrSecurity)
		}
	}
	switch method {
	case secNone:
		if h.version < 8 {
			return nil
		}
	case subX509None:
	case secVNC, subX509VNC:
		err = h.vncAuth()
	case secRA2ne, secRA2ne256:
		err = h.ra2Auth(method)
	case secApple:
		err = h.appleAuth()
	case subX509Plain:
		err = h.sendLogin()
	default:
		return fmt.Errorf("%w: security type %d", ErrSecurity, method)
	}
	if err != nil {
		return err
	}
	return h.securityResult(0)
}

func (h *handshake) securityResult(expected uint32) error {
	var status uint32
	if err := binary.Read(h.conn, binary.BigEndian, &status); err != nil {
		return err
	}
	if status == expected {
		return nil
	}
	if status == authContinue || status == 0 {
		return invalid("unexpected security result %#x", status)
	}
	if h.version >= 8 {
		if reason := h.reason(); reason != "" {
			return fmt.Errorf("%w: %s", ErrAuth, reason)
		}
	}
	return fmt.Errorf("%w: status %d", ErrAuth, status)
}

func (h *handshake) securityType() (uint32, error) {
	if h.version == 3 {
		var method uint32
		if err := binary.Read(h.conn, binary.BigEndian, &method); err != nil {
			return 0, err
		}
		if method == 0 {
			return 0, fmt.Errorf("%w: %s", ErrSecurity, h.reason())
		}
		if h.cfg.tlsOnly() || !h.cfg.Auth.allows(method) || (method != secNone && method != secVNC) {
			return 0, fmt.Errorf("%w: server requires security type %d", ErrSecurity, method)
		}
		return method, nil
	}

	var count [1]byte
	if _, err := io.ReadFull(h.conn, count[:]); err != nil {
		return 0, err
	}
	if count[0] == 0 {
		return 0, fmt.Errorf("%w: %s", ErrSecurity, h.reason())
	}
	offered := make([]byte, count[0])
	if _, err := io.ReadFull(h.conn, offered); err != nil {
		return 0, err
	}

	has := func(method byte) bool {
		return h.cfg.Auth.allows(uint32(method)) && slices.Contains(offered, method)
	}
	ultra := h.version == 8 && !h.negotiated.UltraVNC && slices.Contains(offered, secUltra)
	if ultra && h.minor == 889 {
		// Some UltraVNC-compatible servers also advertise RFB 3.889.
		// Skip Type 17 whenever the server offers Apple authentication.
		ultra = !slices.Contains(offered, secApple) && (has(secRA2ne256) || has(secRA2ne))
	}
	var method byte
	// The marker may precede VeNCrypt. Enforce the TLS policy again
	// against the actual authentication list after AuthContinue.
	if ultra {
		method = secUltra
	} else if !h.cfg.tlsOnly() {
		switch {
		case h.minor == 889 && h.cfg.User != "" && has(secApple):
			method = secApple
		case has(secRA2ne256):
			method = secRA2ne256
		case has(secRA2ne):
			method = secRA2ne
		case h.cfg.User != "" && has(secApple):
			method = secApple
		case h.cfg.Password != nil && has(secVNC):
			method = secVNC
		case has(secNone):
			method = secNone
		case has(secVNC):
			method = secVNC
		}
	}
	if !h.retry && has(secVeNCrypt) {
		if _, err := h.conn.Write([]byte{secVeNCrypt}); err != nil {
			return 0, err
		}
		h.negotiated.VeNCrypt = true
		return h.veNCrypt(method != 0 && !h.cfg.tlsOnly())
	}
	if method == 0 {
		if !h.cfg.tlsOnly() && has(secApple) {
			return 0, fmt.Errorf("%w for Apple screen sharing", ErrUsernameRequired)
		}
		return 0, fmt.Errorf("%w: available security types %v", ErrSecurity, offered)
	}
	_, err := h.conn.Write([]byte{method})
	return uint32(method), err
}

// VeNCrypt 0.2 accepts a version with 0 and a TLS subtype with 1.
// Only the X509 subtypes can carry a username and password here.
func (h *handshake) veNCrypt(canRetry bool) (uint32, error) {
	var version [2]byte
	if _, err := io.ReadFull(h.conn, version[:]); err != nil {
		return 0, err
	}
	if version[0] == 0 && version[1] < 2 {
		return 0, fmt.Errorf("%w: VeNCrypt %d.%d", ErrSecurity, version[0], version[1])
	}
	if _, err := h.conn.Write([]byte{0, 2}); err != nil {
		return 0, err
	}
	var ack [1]byte
	if _, err := io.ReadFull(h.conn, ack[:]); err != nil {
		return 0, err
	}
	if ack[0] != 0 {
		return 0, fmt.Errorf("%w: VeNCrypt version rejected", ErrSecurity)
	}
	var count uint8
	if err := binary.Read(h.conn, binary.BigEndian, &count); err != nil {
		return 0, err
	}
	offered := make([]uint32, count)
	if err := binary.Read(h.conn, binary.BigEndian, offered); err != nil {
		return 0, err
	}
	var method uint32
	for _, candidate := range []uint32{subX509Plain, subX509VNC, subX509None, secVNC, secNone} {
		if candidate == subX509Plain && h.cfg.User == "" {
			continue
		}
		if h.cfg.tlsOnly() && (candidate == secVNC || candidate == secNone) {
			continue
		}
		if h.cfg.Auth.allows(candidate) && slices.Contains(offered, candidate) {
			method = candidate
			break
		}
	}
	if method == 0 {
		if canRetry {
			return 0, errRetryPlain
		}
		if h.cfg.Auth.allows(subX509Plain) && slices.Contains(offered, subX509Plain) {
			return 0, fmt.Errorf("%w for X509Plain", ErrUsernameRequired)
		}
		return 0, fmt.Errorf("%w: available VeNCrypt subtypes %v", ErrSecurity, offered)
	}
	if _, err := h.conn.Write(binary.BigEndian.AppendUint32(nil, method)); err != nil {
		return 0, err
	}
	if method == secNone || method == secVNC {
		return method, nil
	}
	if _, err := io.ReadFull(h.conn, ack[:]); err != nil {
		return 0, err
	}
	if ack[0] != 1 {
		return 0, fmt.Errorf("%w: VeNCrypt subtype %d rejected", ErrSecurity, method)
	}
	return method, h.startTLS()
}

func (h *handshake) startTLS() error {
	cfg := &tls.Config{}
	if h.cfg.TLS != nil {
		cfg = h.cfg.TLS.Clone()
	}
	if cfg.ServerName == "" {
		cfg.ServerName = h.host
	}
	if h.cfg.RequireTLS {
		cfg.InsecureSkipVerify = false
	}
	pin := h.cfg.CertificatePin
	if pin != nil {
		// An explicitly trusted leaf can stand in for PKI only outside strict mode.
		cfg.InsecureSkipVerify = !h.cfg.RequireTLS
		cfg.ClientSessionCache = nil
		expected := *pin
		verify := cfg.VerifyConnection
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || sha256.Sum256(state.PeerCertificates[0].Raw) != expected {
				return ErrCertificateChanged
			}
			if verify != nil {
				return verify(state)
			}
			return nil
		}
	}
	conn := tls.Client(h.conn, cfg)
	if err := conn.HandshakeContext(h.ctx); err != nil {
		// Normal verification runs before VerifyConnection in strict mode.
		var failure *tls.CertificateVerificationError
		if pin != nil && errors.As(err, &failure) && len(failure.UnverifiedCertificates) > 0 &&
			sha256.Sum256(failure.UnverifiedCertificates[0].Raw) != *pin {
			err = errors.Join(ErrCertificateChanged, err)
		}
		return fmt.Errorf("%w: %w", ErrTLS, err)
	}
	h.conn, h.secure = conn, true
	return nil
}

func (h *handshake) sendLogin() error {
	password, err := h.password()
	if err != nil {
		return err
	}
	login := binary.BigEndian.AppendUint32(nil, uint32(len(h.cfg.User)))
	login = binary.BigEndian.AppendUint32(login, uint32(len(password)))
	login = append(login, h.cfg.User...)
	login = append(login, password...)
	_, err = h.conn.Write(login)
	return err
}

func (h *handshake) vncAuth() error {
	var challenge [16]byte
	if _, err := io.ReadFull(h.conn, challenge[:]); err != nil {
		return err
	}
	password, err := h.password()
	if err != nil {
		return err
	}
	var key [des.BlockSize]byte
	copy(key[:], password)
	for i, b := range key {
		key[i] = bits.Reverse8(b)
	}
	block, err := des.NewCipher(key[:])
	if err != nil {
		return err
	}
	block.Encrypt(challenge[:8], challenge[:8])
	block.Encrypt(challenge[8:], challenge[8:])
	_, err = h.conn.Write(challenge[:])
	return err
}

// Apple Screen Sharing (rfbproto, Diffie-Hellman Authentication) encodes
// each integer in exactly keySize bytes, including leading zeroes.
func (h *handshake) appleAuth() error {
	var header [4]byte
	if _, err := io.ReadFull(h.conn, header[:]); err != nil {
		return err
	}
	g := big.NewInt(int64(binary.BigEndian.Uint16(header[:2])))
	n := int(binary.BigEndian.Uint16(header[2:]))
	if n < 64 || n > 512 {
		return invalid("invalid Apple DH key size %d", n)
	}
	params := make([]byte, 2*n)
	if _, err := io.ReadFull(h.conn, params); err != nil {
		return err
	}
	p := new(big.Int).SetBytes(params[:n])
	peer := new(big.Int).SetBytes(params[n:])
	one := big.NewInt(1)
	limit := new(big.Int).Sub(p, one)
	if p.BitLen() < 512 || g.Cmp(one) <= 0 || g.Cmp(limit) >= 0 ||
		peer.Cmp(one) <= 0 || peer.Cmp(limit) >= 0 || !p.ProbablyPrime(16) {
		return invalid("invalid Apple DH parameters")
	}
	password, err := h.password()
	if err != nil {
		return err
	}
	user := h.cfg.User
	if len(user) >= 64 || len(password) >= 64 || strings.ContainsRune(user, 0) || strings.ContainsRune(password, 0) {
		return fmt.Errorf("%w: Apple credentials must fit two NUL-terminated 64-byte fields", ErrAuth)
	}
	private, err := rand.Int(rand.Reader, new(big.Int).Sub(p, big.NewInt(3)))
	if err != nil {
		return err
	}
	private.Add(private, big.NewInt(2))
	secret := new(big.Int).Exp(peer, private, p).FillBytes(make([]byte, n))
	key := md5.Sum(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	reply := make([]byte, 128+n)
	if _, err := rand.Read(reply[:128]); err != nil {
		return err
	}
	reply[copy(reply[:64], user)] = 0
	reply[64+copy(reply[64:128], password)] = 0
	for i := 0; i < 128; i += aes.BlockSize {
		block.Encrypt(reply[i:], reply[i:])
	}
	new(big.Int).Exp(g, private, p).FillBytes(reply[128:])
	_, err = h.conn.Write(reply)
	return err
}
