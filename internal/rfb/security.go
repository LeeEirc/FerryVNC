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

	"github.com/LeeEirc/FerryVNC/internal/anontls"
)

const (
	secNone          = 1
	secVNC           = 2
	secRA2           = 5
	secRA2ne         = 6
	secTight         = 16
	secUltra         = 17
	secVeNCrypt      = 19
	secApple         = 30
	secAppleSRP      = 36
	secMSLogonII     = 113
	secMSLogonIII    = 118
	secMSLogonIV     = 119
	secMSLogonLegacy = 0xfffffffa
	secRA2_256       = 129
	secRA2ne256      = 130

	authContinue = 0xffffffff

	subTLSNone   = 257
	subTLSVNC    = 258
	subTLSPlain  = 259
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
	switch id.SecurityType {
	case secRA2:
		return "RA2"
	case secRA2_256:
		return "RA2_256"
	case secRA2ne:
		return "RA2ne"
	case secRA2ne256:
		return "RA2ne_256"
	}
	return ""
}

// FullEncryption reports whether RSA-AES also protects the desktop stream.
func (id RA2Identity) FullEncryption() bool {
	return id.SecurityType == secRA2 || id.SecurityType == secRA2_256
}

func (h *handshake) verifyRA2(method uint32, serverKeyWire []byte) error {
	if h.cfg.VerifyRA2 == nil {
		return fmt.Errorf("%w: RA2 requires server key verification", ErrSecurity)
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
	h.negotiated = Negotiation{KasmVNC: h.cfg.KasmVNC, AdvertisedMajor: h.major, AdvertisedMinor: h.minor, Minor: h.version, UltraVNC: h.major == 3 && h.minor == 6}
	h.diag.Stage = "认证方式协商"
	method, err := h.securityType()
	if err != nil {
		return err
	}
	// The KasmVNC web client signs in at the HTTPS layer. Never reuse
	// its Basic password for a second, unrelated RFB login.
	if h.cfg.KasmVNC && (h.version != 8 || method != secVNC || h.cfg.tlsOnly()) {
		return ErrSecurity
	}
	if method == secTight {
		h.negotiated.Tight = true
		h.diag.Stage = "Tight"
		method, err = h.tightAuth()
		if err != nil {
			return err
		}
	}
	h.negotiated.SecurityType = method
	h.diag.Stage = "登录认证"
	if h.cfg.Match != nil {
		expected := *h.cfg.Match
		if isRA2(method) {
			// The server sends its login subtype after the key exchange.
			expected.RA2Subtype = 0
		}
		if expected != h.negotiated {
			return fmt.Errorf("%w: auxiliary connection negotiated different security or protocol", ErrSecurity)
		}
	}
	if h.negotiated.MSLogon() || h.negotiated.AnonymousTLS() {
		if (h.negotiated.MSLogon() || method == subTLSPlain) && strings.TrimSpace(h.cfg.User) == "" && !h.cfg.canPromptUsername() {
			return ErrUsernameRequired
		}
		if h.cfg.ConfirmUnverified == nil {
			return fmt.Errorf("%w: unverified login requires confirmation", ErrSecurity)
		}
		h.diag.Stage = "确认服务器身份"
		if err := h.cfg.ConfirmUnverified(h.ctx, h.negotiated); err != nil {
			return err
		}
		if err := h.deadline(); err != nil {
			return err
		}
	}
	h.diag.Stage = "登录认证"
	switch method {
	case secNone:
		if h.version < 8 {
			return nil
		}
	case subX509None, subTLSNone:
	case secVNC, subX509VNC, subTLSVNC:
		err = h.vncAuth()
	case secMSLogonII, secMSLogonIII, secMSLogonIV, secMSLogonLegacy:
		err = h.msLogon(method)
	case secRA2, secRA2_256, secRA2ne, secRA2ne256:
		err = h.ra2Auth(method)
	case secApple:
		err = h.appleAuth()
	case subX509Plain, subTLSPlain:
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

func (h *handshake) readSecurityTypes() ([]byte, error) {
	var count [1]byte
	if _, err := io.ReadFull(h.conn, count[:]); err != nil {
		return nil, err
	}
	if count[0] == 0 {
		return nil, fmt.Errorf("%w: %s", ErrSecurity, h.reason())
	}
	offered := make([]byte, count[0])
	if _, err := io.ReadFull(h.conn, offered); err != nil {
		return nil, err
	}
	list := make([]uint32, len(offered))
	for i, id := range offered {
		list[i] = uint32(id)
	}
	if h.negotiated.UltraVNC {
		h.diag.Continue = list
	} else {
		h.diag.Offered = list
	}
	return offered, nil
}

// The 3.889 greeting is shared with Apple Screen Sharing. Inspect the
// original offer, independent of the user's login mode or TLS policy.
func (h *handshake) offersType17(offered []byte) bool {
	if h.version != 8 || !slices.Contains(offered, secUltra) {
		return false
	}
	if h.minor != 889 {
		return true
	}
	return !slices.Contains(offered, secApple) && slices.ContainsFunc(offered, func(id byte) bool {
		return id == secVeNCrypt || isRA2(uint32(id)) || isMSLogon(uint32(id))
	})
}

// Type 17 is a viewer declaration, not a login or fallback. Send it at most
// once and rank only the fresh list that follows AuthContinue.
func (h *handshake) loginTypes() ([]byte, error) {
	offered, err := h.readSecurityTypes()
	if err != nil || h.cfg.KasmVNC {
		return offered, err
	}
	ultra := h.offersType17(offered)
	if h.retry.method != 0 && h.retry.type17 != ultra {
		return nil, fmt.Errorf("%w: Type 17 changed on VeNCrypt retry", ErrSecurity)
	}
	if !ultra {
		return offered, nil
	}
	h.diag.Stage = "UltraVNC AuthContinue"
	if _, err := h.conn.Write([]byte{secUltra}); err != nil {
		return nil, err
	}
	if err := h.securityResult(authContinue); err != nil {
		return nil, err
	}
	h.negotiated.UltraVNC = true
	h.diag.Stage = "认证方式协商"
	return h.readSecurityTypes()
}

func (h *handshake) securityType() (uint32, error) {
	allows := func(method uint32) bool {
		return h.cfg.Auth.allows(method) && (h.retry.method == 0 || h.retry.method == method)
	}
	if h.version == 3 {
		var method uint32
		if err := binary.Read(h.conn, binary.BigEndian, &method); err != nil {
			return 0, err
		}
		if method == 0 {
			return 0, fmt.Errorf("%w: %s", ErrSecurity, h.reason())
		}
		h.diag.Offered = []uint32{method}
		if h.retry.type17 || h.cfg.tlsOnly() || !allows(method) || (method != secNone && method != secVNC && method != secMSLogonLegacy) {
			return 0, fmt.Errorf("%w: server requires security type %d", ErrSecurity, method)
		}
		return method, nil
	}

	offered, err := h.loginTypes()
	if err != nil {
		return 0, err
	}
	if h.cfg.KasmVNC {
		if h.version != 8 || !slices.Contains(offered, secVNC) {
			return 0, ErrSecurity
		}
		_, err := h.conn.Write([]byte{secVNC})
		return secVNC, err
	}
	// A username supplied on the desktop can change the ranking of the
	// same offers. Prefer the desktop's outer method on the file channel,
	// after any required Type 17 marker. Normal policy and Match still apply.
	match := h.cfg.Match
	if match != nil && match.UltraVNC == h.negotiated.UltraVNC {
		want := match.SecurityType
		if match.VeNCrypt {
			want = secVeNCrypt
		} else if match.Tight {
			want = secTight
		}
		if want <= 255 && slices.Contains(offered, byte(want)) {
			offered = []byte{byte(want)}
		}
	}
	has := func(method byte) bool {
		return allows(uint32(method)) && slices.Contains(offered, method)
	}
	var ra2 byte
	for _, candidate := range ra2Preference {
		if has(byte(candidate)) {
			ra2 = byte(candidate)
			break
		}
	}
	var ms byte
	for _, candidate := range []byte{secMSLogonIV, secMSLogonIII, secMSLogonII} {
		if has(candidate) {
			ms = candidate
			break
		}
	}
	var method byte
	if !h.cfg.tlsOnly() {
		hasUser := strings.TrimSpace(h.cfg.User) != ""
		switch {
		case h.minor == 889 && hasUser && has(secApple):
			method = secApple
		case ra2 != 0:
			method = ra2
		case hasUser && has(secApple):
			method = secApple
		case ms != 0 && hasUser:
			method = ms
		case h.cfg.Password != nil && has(secVNC):
			method = secVNC
		case has(secTight):
			method = secTight
		case has(secNone):
			method = secNone
		case has(secVNC):
			method = secVNC
		}
	}
	// Keep username-only offers behind all methods usable without prompting,
	// including those inside VeNCrypt.
	missingUser := method == 0 && !h.cfg.tlsOnly() && (ms != 0 || has(secApple))
	if missingUser && h.cfg.canPromptUsername() {
		method = ms
		if has(secApple) {
			method = secApple
		}
	}
	if h.retry.method == 0 && has(secVeNCrypt) {
		if _, err := h.conn.Write([]byte{secVeNCrypt}); err != nil {
			return 0, err
		}
		h.negotiated.VeNCrypt = true
		h.diag.Stage = "VeNCrypt"
		subtype, err := h.veNCrypt(uint32(method), missingUser)
		if err == errRetryPlain {
			h.retry = loginRetry{method: uint32(method), type17: h.negotiated.UltraVNC}
		}
		return subtype, err
	}
	if method == 0 {
		if missingUser {
			return 0, ErrUsernameRequired
		}
		return 0, fmt.Errorf("%w: available security types %v", ErrSecurity, offered)
	}
	_, err = h.conn.Write([]byte{method})
	return uint32(method), err
}

// Prefer full encryption to login-only protection, then the larger key.
var ra2Preference = []uint32{secRA2_256, secRA2, secRA2ne256, secRA2ne}

func isRA2(method uint32) bool { return slices.Contains(ra2Preference, method) }

// VeNCrypt 0.2 accepts a version with 0 and a TLS subtype with 1. TigerVNC
// may include ordinary RFB security types, which start immediately.
func (h *handshake) veNCrypt(fallback uint32, missingUser bool) (uint32, error) {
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
	h.diag.VeNCrypt = offered
	method, err := h.selectVeNCrypt(offered, fallback, missingUser, anontls.Check)
	if err != nil {
		return 0, err
	}
	h.negotiated.SecurityType = method
	if _, err := h.conn.Write(binary.BigEndian.AppendUint32(nil, method)); err != nil {
		return 0, err
	}
	if method == secNone || method == secVNC || isRA2(method) {
		return method, nil
	}
	if _, err := io.ReadFull(h.conn, ack[:]); err != nil {
		return 0, err
	}
	if ack[0] != 1 {
		return 0, fmt.Errorf("%w: VeNCrypt subtype %d rejected", ErrSecurity, method)
	}
	h.diag.Stage = "TLS 握手"
	if h.negotiated.AnonymousTLS() {
		conn, err := anontls.Client(h.conn)
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrTLS, err)
		}
		h.conn = conn
		return method, nil
	}
	return method, h.startTLS()
}

// Only an unavailable subtype can cause a retry. Once the client has
// selected one, any rejection or failed handshake ends the connection.
func (h *handshake) selectVeNCrypt(offered []uint32, fallback uint32, missingUser bool, checkTLS func() error) (uint32, error) {
	if match := h.cfg.Match; match != nil && match.VeNCrypt {
		if !slices.Contains(offered, match.SecurityType) {
			return 0, fmt.Errorf("%w: missing desktop VeNCrypt subtype", ErrSecurity)
		}
		offered = []uint32{match.SecurityType}
	}
	// A redial skips VeNCrypt and cannot provide a required TLS subtype.
	switch h.cfg.Auth {
	case AuthTLSNone, AuthTLSVNC, AuthTLSPlain:
		fallback = 0
	}
	canRetry := fallback != 0 && !h.cfg.tlsOnly()
	// A direct login that itself needs a username is the last resort.
	if missingUser {
		fallback = 0
	}
	candidates := []uint32{subX509Plain, subX509VNC, subX509None}
	if !h.cfg.tlsOnly() {
		candidates = append(candidates, ra2Preference...)
		candidates = append(candidates, subTLSVNC, subTLSPlain, secVNC, subTLSNone, secNone)
	}
	var tlsErr error
	anonymousAvailable := func() bool {
		if tlsErr == nil {
			tlsErr = checkTLS()
		}
		if tlsErr != nil {
			h.diag.MissingAnonymousTLS = true
		}
		return tlsErr == nil
	}
	var promptMethod uint32
	for _, candidate := range candidates {
		if h.cfg.Auth.allows(candidate) && slices.Contains(offered, candidate) {
			if (candidate == subX509Plain || candidate == subTLSPlain) && strings.TrimSpace(h.cfg.User) == "" {
				if !h.cfg.canPromptUsername() {
					missingUser = true
				} else if promptMethod == 0 && (candidate == subX509Plain || h.cfg.ConfirmUnverified != nil) {
					promptMethod = candidate
				}
				continue
			}
			// Mirror direct VNC and Tight: prefer an available password
			// login to None, but do not assume a password is available.
			if candidate == secNone && h.cfg.Password != nil && (Negotiation{SecurityType: fallback}).UsesPassword() {
				return 0, errRetryPlain
			}
			if candidate >= subTLSNone && candidate <= subTLSPlain {
				if h.cfg.ConfirmUnverified == nil {
					continue
				}
				if candidate == subTLSNone && fallback != 0 && fallback != secNone {
					return 0, errRetryPlain
				}
				if !anonymousAvailable() {
					continue
				}
			}
			return candidate, nil
		}
		// A stronger direct RSA-AES offer takes precedence over a weaker
		// VeNCrypt subtype. Retry before exchanging keys or credentials.
		if candidate == fallback && isRA2(candidate) {
			return 0, errRetryPlain
		}
	}
	// Prefer the current handshake when no direct login is ready.
	if fallback == 0 {
		if promptMethod == subX509Plain || (promptMethod == subTLSPlain && anonymousAvailable()) {
			return promptMethod, nil
		}
	}
	if canRetry {
		return 0, errRetryPlain
	}
	if tlsErr != nil {
		return 0, tlsErr
	}
	if missingUser {
		return 0, ErrUsernameRequired
	}
	return 0, fmt.Errorf("%w: available VeNCrypt subtypes %v", ErrSecurity, offered)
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

func (h *handshake) username() (string, error) {
	if strings.TrimSpace(h.cfg.User) != "" {
		return h.cfg.User, nil
	}
	if !h.cfg.canPromptUsername() {
		return "", ErrUsernameRequired
	}
	user, err := h.cfg.PromptUsername(h.ctx)
	if err != nil {
		return "", err
	}
	if err := h.deadline(); err != nil {
		return "", err
	}
	if strings.TrimSpace(user) == "" {
		return "", ErrUsernameRequired
	}
	return user, nil
}

func (h *handshake) sendLogin() error {
	user, err := h.username()
	if err != nil {
		return err
	}
	password, err := h.password()
	if err != nil {
		return err
	}
	login := binary.BigEndian.AppendUint32(nil, uint32(len(user)))
	login = binary.BigEndian.AppendUint32(login, uint32(len(password)))
	login = append(login, user...)
	login = append(login, password...)
	defer clear(login)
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
	user, err := h.username()
	if err != nil {
		return err
	}
	password, err := h.password()
	if err != nil {
		return err
	}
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
