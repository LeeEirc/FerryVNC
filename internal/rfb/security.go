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
	secVeNCrypt = 19
	secApple    = 30

	subX509None  = 260
	subX509VNC   = 261
	subX509Plain = 262
)

// RFC 6143 §§7.1–7.2. Only the original None handshake skips
// SecurityResult in RFB 3.3 and 3.7.
func (h *handshake) authenticate() error {
	method, err := h.securityType()
	if err != nil {
		return err
	}
	switch method {
	case secNone:
		if h.version < 8 {
			return nil
		}
	case subX509None:
	case secVNC, subX509VNC:
		err = h.vncAuth()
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

	var status uint32
	if err := binary.Read(h.conn, binary.BigEndian, &status); err != nil {
		return err
	}
	if status == 0 {
		return nil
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
		if h.cfg.tlsOnly() || (method != secNone && method != secVNC) {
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

	var method byte
	if !h.cfg.tlsOnly() {
		switch {
		case h.cfg.User != "" && slices.Contains(offered, secApple):
			method = secApple
		case h.cfg.Password != nil && slices.Contains(offered, secVNC):
			method = secVNC
		case slices.Contains(offered, secNone):
			method = secNone
		case slices.Contains(offered, secVNC):
			method = secVNC
		}
	}
	if !h.retry && slices.Contains(offered, secVeNCrypt) {
		if _, err := h.conn.Write([]byte{secVeNCrypt}); err != nil {
			return 0, err
		}
		return h.veNCrypt(method != 0)
	}
	if method == 0 {
		if !h.cfg.tlsOnly() && slices.Contains(offered, secApple) {
			return 0, fmt.Errorf("%w: Apple screen sharing requires a username", ErrAuth)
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
		if slices.Contains(offered, candidate) {
			method = candidate
			break
		}
	}
	if method == 0 {
		if canRetry {
			return 0, errRetryPlain
		}
		if slices.Contains(offered, subX509Plain) {
			return 0, fmt.Errorf("%w: X509Plain requires a username", ErrAuth)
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
