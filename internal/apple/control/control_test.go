package control

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

type opened struct {
	client *Client
	err    error
}

type deadlineConn struct {
	net.Conn
	deadlines []time.Time
}

func (c *deadlineConn) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}

func (c *deadlineConn) Write(b []byte) (int, error) { return len(b), nil }

func TestStreamingWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := new(deadlineConn)
		block, err := aes.NewCipher(make([]byte, 16))
		if err != nil {
			t.Fatal(err)
		}
		c := new(Client)
		c.wire.conn = conn
		c.wire.tx = cipher.NewCBCEncrypter(block, make([]byte, 16))
		if err := c.arm(); err != nil || len(conn.deadlines) != 0 {
			t.Fatal("overrode handshake deadline", err, conn.deadlines)
		}
		c.StartStreaming()
		if _, err := c.Write([]byte{5, 0, 0, 1, 0, 2}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if err := c.arm(); err != nil {
			t.Fatal(err)
		}
		if len(conn.deadlines) != 2 || !conn.deadlines[0].Before(time.Now()) || !conn.deadlines[1].After(time.Now()) {
			t.Fatal("missing fresh write deadline after idle", conn.deadlines)
		}
	})
}

func start(t *testing.T, credentials func() (string, string, error)) (testpeer.Peer, <-chan opened) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	a.SetDeadline(time.Now().Add(5 * time.Second))
	b.SetDeadline(time.Now().Add(5 * time.Second))
	p := testpeer.New(t, b)
	done := make(chan opened, 1)
	go func() {
		c, err := Open(a, credentials, 1280, 720, false)
		done <- opened{c, err}
	}()
	p.Want([]byte("RFB 003.889\n"))
	return p, done
}

func TestNoCredentialPromptWithoutSRP(t *testing.T) {
	called := false
	p, done := start(t, func() (string, string, error) { called = true; return "", "", nil })
	p.Send([]byte{3, 1, 2, 30})
	if opened := <-done; called || !errors.Is(opened.err, ErrUnsupported) {
		t.Fatal("unexpected login", called, opened.err)
	}
}

func TestCanceledCredentials(t *testing.T) {
	canceled := errors.New("canceled")
	p, done := start(t, func() (string, string, error) { return "", "", canceled })
	p.Send([]byte{1, 36})
	if opened := <-done; opened.err != canceled {
		t.Fatal(opened.err)
	}
}

func TestAppleSessionSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"selection required", []byte{0, 74, 0, 1}, ErrUnsupported},
		{"malformed rekey", []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 4, 0x4f}, ErrAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			a.SetDeadline(time.Now().Add(time.Second))
			c := new(Client)
			c.wire.conn = a
			go b.Write(tc.data)
			if err := c.readInitialKey(); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestInvalidRecordLengths(t *testing.T) {
	for _, n := range []uint16{0, 16, 33, 65535} {
		a, b := net.Pipe()
		a.SetDeadline(time.Now().Add(time.Second))
		r := records{conn: a}
		go b.Write(binary.BigEndian.AppendUint16(nil, n))
		_, err := r.Read(make([]byte, 1))
		a.Close()
		b.Close()
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("record length %d: got %v", n, err)
		}
	}
}

// Use a generated exchange with an in-memory test account. Derive S
// independently from the server's b and verifier rather than the client's a.
func exchange(t *testing.T, invalidProof bool) (testpeer.Peer, <-chan opened, cipher.Block) {
	t.Helper()
	const password = "synthetic test account"
	p, done := start(t, func() (string, string, error) { return "test", password, nil })
	p.Send([]byte{2, 30, 36})
	p.Want([]byte{36, 0, 0, 0, 15, 0, 0, 0, 11, 0, 0, 0, 4, 't', 'e', 's', 't', 0, 0, 0})
	n, _ := new(big.Int).SetString(groupHex, 16)
	g, b := big.NewInt(5), big.NewInt(1234567)
	salt := bytes.Repeat([]byte{0x7d}, 32)
	pass, err := pbkdf2.Key(sha512.New, password, salt, 1000, 128)
	if err != nil {
		t.Fatal(err)
	}
	x := new(big.Int).SetBytes(digest(salt, digest([]byte{':'}, pass)))
	verifier := new(big.Int).Exp(g, x, n)
	k := new(big.Int).SetBytes(digest(n.Bytes(), padded(g)))
	B := new(big.Int).Mul(k, verifier)
	B.Add(B, new(big.Int).Exp(g, b, n)).Mod(B, n)
	challenge := append([]byte{0, 2, 0}, n.Bytes()...)
	challenge = append(challenge, 0, 1, 5, 32)
	challenge = append(challenge, salt...)
	challenge = append(challenge, 2, 0)
	challenge = append(challenge, padded(B)...)
	challenge = binary.BigEndian.AppendUint64(challenge, 1000)
	challenge = binary.BigEndian.AppendUint16(challenge, uint16(len(srpSuite)))
	if err := sendSRP(p, append(challenge, srpSuite...)); err != nil {
		t.Fatal(err)
	}
	reply, err := readSRP(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply) != 2+512+65+2+len(srpSuite)+17 || binary.BigEndian.Uint16(reply) != 512 || reply[514] != 64 {
		t.Fatal("invalid client proof envelope")
	}
	A := reply[2:514]
	u := new(big.Int).SetBytes(digest(A, padded(B)))
	shared := new(big.Int).Exp(verifier, u, n)
	shared.Mul(shared, new(big.Int).SetBytes(A))
	shared.Exp(shared, b, n)
	key := digest(padded(shared))
	mask := digest(n.Bytes())
	subtle.XORBytes(mask, mask, digest(padded(g)))
	proof := digest(mask, digest(), salt, A, padded(B), key)
	if !bytes.Equal(proof, reply[515:579]) {
		t.Fatal("client proof mismatch")
	}
	answer := append([]byte{64}, digest(A, proof, key)...)
	if invalidProof {
		answer[1] ^= 1
	}
	answer = append(answer, 16)
	if err := sendSRP(p, append(answer, make([]byte, 22)...)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(key)
	block, err := aes.NewCipher(sum[:16])
	if err != nil {
		t.Fatal(err)
	}
	return p, done, block
}

func TestRejectBadServerProof(t *testing.T) {
	_, done, _ := exchange(t, true)
	if opened := <-done; !errors.Is(opened.err, ErrAuth) || errors.Is(opened.err, ErrUnsupported) {
		t.Fatal(opened.err)
	}
}

func rekey(wrap cipher.Block, seed byte) []byte {
	packet := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4, 0x4f, 0, 0, 0, 1}
	for _, value := range []byte{seed, seed + 1} {
		var encrypted [16]byte
		wrap.Encrypt(encrypted[:], bytes.Repeat([]byte{value}, 16))
		packet = append(packet, encrypted[:]...)
	}
	return packet
}

func TestControlLoopback(t *testing.T) {
	p, done, wrap := exchange(t, false)
	p.Send([]byte{0, 0, 0, 0})
	p.Want([]byte{0xc1})
	init := make([]byte, 24+22)
	binary.BigEndian.PutUint16(init, 1024)
	binary.BigEndian.PutUint16(init[2:], 768)
	init[4] = 32
	init[23], init[29], init[33] = 25, 0x32, 8
	p.Send(append(init, "Mac"...))
	p.Want([]byte{0x21, 0, 0, 62, 0, 1})
	p.ReadN(60)
	p.Want([]byte{0x12, 0, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1, 0x0a, 0, 0, 1})
	p.Want([]byte{2, 0})
	encodings := p.ReadN(4 * int(binary.BigEndian.Uint16(p.ReadN(2))))
	ports := make([]byte, 36)
	ports[1], ports[3], ports[8], ports[14] = 1, 1, 5, 6
	peer := records{conn: p, wrap: wrap}
	rotate := func(first bool) {
		t.Helper()
		msg := rekey(peer.wrap, byte(2+peer.txSeq))
		if first {
			p.Send([]byte{0x14, 0, 0, 4, 0, 1, 0, 11})
			p.Send([]byte{0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3, 0xf2, 0, 36})
			p.Send(ports)
			p.Send(msg[4:])
			p.Send([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3, 0xf3, 0, 1, 0})
			p.Want([]byte{0x12, 0, 0, 2, 0, 1, 0, 0})
		} else if _, err := peer.send(msg); err != nil {
			t.Fatal(err)
		}
		if err := peer.rotate(msg[16:]); err != nil {
			t.Fatal(err)
		}
	}
	rotate(true)
	receive := func(n int) []byte {
		t.Helper()
		b := make([]byte, n)
		if _, err := io.ReadFull(&peer, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	config := receive(196)
	if config[0] != 0x1d || binary.BigEndian.Uint16(config[2:]) != 192 || binary.BigEndian.Uint32(config[168:]) != 1280 || binary.BigEndian.Uint32(config[172:]) != 720 {
		t.Fatal("wrong display configuration")
	}
	list := receive(4)
	if list[0] != 2 || binary.BigEndian.Uint32(encodings) != 1010 || !bytes.Equal(receive(4*int(binary.BigEndian.Uint16(list[2:]))), encodings) {
		t.Fatal("missing media encoding")
	}
	wantPoll := func() {
		t.Helper()
		if !bytes.Equal(receive(10), []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1}) {
			t.Fatal("expected one-pixel control request")
		}
	}
	wantPoll()
	result := <-done
	c := result.client
	if result.err != nil || c.Name != "Mac" || c.Width != 1024 || c.Height != 768 {
		t.Fatal(result.err)
	}
	var sizes [][2]int
	c.OnResize = func(w, h int) error {
		sizes = append(sizes, [2]int{w, h})
		return nil
	}
	if got, err := c.ReadMedia(); err != nil || !bytes.Equal(got, ports) {
		t.Fatal("lost prelude announcement", err)
	}
	written := make(chan error, 1)
	offer := []byte{0x1c, 0, 0, 2, 0, 3}
	go func() { _, err := c.Write(offer); written <- err }()
	if !bytes.Equal(receive(len(offer)), offer) {
		t.Fatal("expected media offer, not a full-screen subscription")
	}
	wantPoll()
	if err := <-written; err != nil {
		t.Fatal(err)
	}

	// Status, layout and multiple announcements. Fragment the first
	// announcement between records, then rotate both CBC directions.
	reads := make(chan error, 1)
	go func() {
		for _, want := range []string{"one", "two", "three"} {
			data, err := c.ReadMedia()
			if err != nil {
				reads <- err
				return
			}
			if string(data) != want {
				reads <- errors.New("wrong media payload")
				return
			}
		}
		_, err := c.ReadMedia()
		reads <- err
	}()
	send := func(data []byte) {
		t.Helper()
		if _, err := peer.send(data); err != nil {
			t.Fatal(err)
		}
	}
	send([]byte{0x14, 0, 0, 4, 0, 1, 0, 12})
	// A one-pixel Raw reply, then an unchanged layout and a doubling of
	// backing pixels without a change to the logical desktop.
	send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 11, 22, 33, 0})
	layout := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4, 0x51, 0, 10, 0, 5, 4, 0, 3, 0, 4, 0, 3, 0}
	send(layout)
	layout[24], layout[26] = 8, 6
	send(layout)
	send(layout)
	// Duplicate DesktopSize followed by a distinct one and two invalid
	// transitions. Neither invalid transition should trigger an offer.
	for _, size := range [][2]byte{{8, 6}, {5, 3}, {0, 3}, {255, 255}, {5, 3}} {
		send([]byte{0, 0, 0, 1, 0, 0, 0, 0, size[0], 0, size[1], 0, 255, 255, 255, 33})
	}
	send([]byte{0, 0, 0, 2})
	header := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3, 0xf2, 0, 3}
	send(append(header, 'o'))
	send(append(append([]byte{'n', 'e'}, header...), "two"...))
	rotate(false)
	send(append([]byte{0x1c, 0, 0, 5}, "three"...))
	input := []byte{5, 4, 0, 1, 0, 2}
	go func() { _, err := c.Write(input); written <- err }()
	if !bytes.Equal(receive(6), []byte{5, 2, 0, 1, 0, 2}) {
		t.Fatal("incorrect Apple button order")
	}
	if err := <-written; err != nil || input[1] != 4 {
		t.Fatal(err)
	}
	peer.txSeq++ // The next record's integrity trailer must be rejected.
	send([]byte{0x1c, 0, 0, 1, 0})
	if err := <-reads; !errors.Is(err, ErrAuth) {
		t.Fatal(err)
	}
	if !slices.Equal(sizes, [][2]int{{2048, 1536}, {1280, 768}}) {
		t.Fatal("wrong backing size changes", sizes)
	}
}
