package control

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"strings"

	"golang.org/x/crypto/cryptobyte"
)

// Type 36 uses SRP-6a with the 4096-bit group from RFC 5054 Appendix A.
// Pin the group before doing password-dependent work.
const groupHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74" +
	"020BBEA63B139B22514A08798E3404DDEF9519B3CD3A431B302B0A6DF25F1437" +
	"4FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3DC2007CB8A163BF05" +
	"98DA48361C55D39A69163FA8FD24CF5F83655D23DCA3AD961C62F356208552BB" +
	"9ED529077096966D670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B" +
	"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9DE2BCBF695581718" +
	"3995497CEA956AE515D2261898FA051015728E5A8AAAC42DAD33170D04507A33" +
	"A85521ABDF1CBA64ECFB850458DBEF0A8AEA71575D060C7DB3970F85A6E1E4C7" +
	"ABF5AE8CDB0933D71E8C94E04A25619DCEE3D2261AD2EE6BF12FFA06D98A0864" +
	"D87602733EC86A64521F2B18177B200CBBE117577A615D6C770988C0BAD946E2" +
	"08E24FA074E5AB3143DB5BFCE0FD108E4B82D120A92108011A723C12A787E6D7" +
	"88719A10BDBA5B2699C327186AF4E23C1A946834B6150BDA2583E9CA2AD44CE8" +
	"DBBBC2DB04DE8EF92E8EFC141FBECAA6287C59474E6BC05D99B2964FA090C3A2" +
	"233BA186515BE7ED1F612970CEE2D7AFB81BDD762170481CD0069127D5B05AA9" +
	"93B4EA988D8FDDC186FFB7DC90A6C08F4DF435C934063199FFFFFFFFFFFFFFFF"

const (
	groupSize = len(groupHex) / 2
	srpSuite  = "mda=SHA-512,replay_detection,conf+int=ChaCha20-Poly1305,kdf=SALTED-SHA512-PBKDF2"
)

func digest(fields ...[]byte) []byte {
	h := sha512.New()
	for _, field := range fields {
		h.Write(field)
	}
	return h.Sum(nil)
}

func padded(n *big.Int) []byte { return n.FillBytes(make([]byte, groupSize)) }

// The outer RFB length includes the four-byte SASL length field.
func sendSRP(w io.Writer, data []byte) error {
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(data)+4))
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(data)))
	return writeAll(w, append(buf, data...))
}

func readSRP(r io.Reader) (cryptobyte.String, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size < 4 || size > 65536 || binary.BigEndian.Uint32(header[4:]) != size-4 {
		return nil, ErrAuth
	}
	b := make([]byte, size-4)
	_, err := io.ReadFull(r, b)
	return b, err
}

func signIn(conn io.ReadWriter, user, password string) ([16]byte, error) {
	var wrap [16]byte
	if user == "" || len(user) > 65524 || strings.ContainsRune(user, 0) {
		return wrap, ErrAuth
	}
	identity := binary.BigEndian.AppendUint32(nil, uint32(len(user)))
	identity = append(identity, user...)
	identity = append(identity, 0, 0, 0) // empty authorization identity and session ID
	if err := sendSRP(conn, identity); err != nil {
		return wrap, err
	}

	challenge, err := readSRP(conn)
	if err != nil {
		return wrap, err
	}
	var control uint8
	var modulus, generator, salt, server, options cryptobyte.String
	var iterations uint64
	if !challenge.ReadUint8(&control) || control != 0 ||
		!challenge.ReadUint16LengthPrefixed(&modulus) ||
		!challenge.ReadUint16LengthPrefixed(&generator) ||
		!challenge.ReadUint8LengthPrefixed(&salt) ||
		!challenge.ReadUint16LengthPrefixed(&server) ||
		!challenge.ReadUint64(&iterations) ||
		!challenge.ReadUint16LengthPrefixed(&options) || !challenge.Empty() {
		return wrap, fmt.Errorf("%w: malformed SRP challenge", ErrAuth)
	}
	n, _ := new(big.Int).SetString(groupHex, 16)
	g := big.NewInt(5)
	if !bytes.Equal(modulus, n.Bytes()) || !bytes.Equal(generator, g.Bytes()) ||
		len(salt) == 0 || iterations == 0 || iterations > 2_000_000 || string(options) != srpSuite {
		return wrap, fmt.Errorf("%w: incompatible SRP parameters", ErrAuth)
	}
	B := new(big.Int).SetBytes(server)
	if len(server) > groupSize || B.Sign() == 0 || B.Cmp(n) >= 0 {
		return wrap, ErrAuth
	}

	// The user name selects an account. Apple's SRP verifier uses the
	// empty SASL identity with the 128-byte PBKDF2 output as password.
	secret, err := pbkdf2.Key(sha512.New, password, salt, int(iterations), 128)
	if err != nil {
		return wrap, err
	}
	x := new(big.Int).SetBytes(digest(salt, digest([]byte(":"), secret)))
	clear(secret)
	var private [64]byte
	rand.Read(private[:])
	a := new(big.Int).SetBytes(private[:])
	clear(private[:])
	A := padded(new(big.Int).Exp(g, a, n))
	paddedB := padded(B)
	u := new(big.Int).SetBytes(digest(A, paddedB))
	if a.Sign() == 0 || u.Sign() == 0 {
		return wrap, ErrAuth
	}
	k := new(big.Int).SetBytes(digest(modulus, padded(g)))
	// S = (B - k * g^x) ^ (a + u*x) mod N.
	base := new(big.Int).Exp(g, x, n)
	base.Mul(base, k).Sub(B, base).Mod(base, n)
	if base.Sign() == 0 {
		return wrap, ErrAuth
	}
	exponent := new(big.Int).Mul(u, x)
	exponent.Add(exponent, a)
	sessionKey := digest(padded(new(big.Int).Exp(base, exponent, n)))
	defer clear(sessionKey)
	mask := digest(modulus)
	subtle.XORBytes(mask, mask, digest(padded(g)))
	m1 := digest(mask, digest(), salt, A, paddedB, sessionKey)
	m2 := digest(A, m1, sessionKey)

	answer := binary.BigEndian.AppendUint16(nil, uint16(len(A)))
	answer = append(answer, A...)
	answer = append(answer, byte(len(m1)))
	answer = append(answer, m1...)
	answer = binary.BigEndian.AppendUint16(answer, uint16(len(options)))
	answer = append(answer, options...)
	var nonce [16]byte
	rand.Read(nonce[:])
	answer = append(answer, byte(len(nonce)))
	if err := sendSRP(conn, append(answer, nonce[:]...)); err != nil {
		return wrap, err
	}
	proof, err := readSRP(conn)
	if err != nil {
		return wrap, err
	}
	var received, serverNonce, sessionID cryptobyte.String
	var lifetime uint32
	if !proof.ReadUint8LengthPrefixed(&received) || !proof.ReadUint8LengthPrefixed(&serverNonce) ||
		len(serverNonce) != 16 || !proof.ReadUint16LengthPrefixed(&sessionID) || !proof.ReadUint32(&lifetime) ||
		!proof.Empty() || subtle.ConstantTimeCompare(m2, received) != 1 {
		return wrap, ErrAuth
	}
	var result [4]byte
	if _, err := io.ReadFull(conn, result[:]); err != nil {
		return wrap, err
	}
	if binary.BigEndian.Uint32(result[:]) != 0 {
		return wrap, ErrAuth
	}
	material := sha256.Sum256(sessionKey)
	copy(wrap[:], material[:])
	return wrap, nil
}
