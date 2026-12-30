package control

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1" // Apple Screen Sharing record trailer.
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	recordLimit = 65535 &^ (aes.BlockSize - 1)
	bodyLimit   = recordLimit - 2 - sha1.Size
)

func writeAll(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

// One reader, one serialized writer. CBC chaining is independent in the
// two directions. A new key replaces both IVs but preserves the sequence.
type records struct {
	conn      net.Conn
	wrap      cipher.Block
	rx        cipher.BlockMode
	rxSeq     uint32
	pending   []byte
	txMu      sync.Mutex
	tx        cipher.BlockMode
	txSeq     uint32
	txErr     error
	streaming bool
}

func (r *records) rotate(payload []byte) error {
	// The first four bytes identify the generation. The next two blocks
	// hold the content key and IV, wrapped independently by the old key.
	if len(payload) != 36 || len(r.pending) != 0 {
		return ErrAuth
	}
	var key, iv [16]byte
	r.wrap.Decrypt(key[:], payload[4:20])
	r.wrap.Decrypt(iv[:], payload[20:])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	r.txMu.Lock()
	defer r.txMu.Unlock()
	r.wrap = block
	r.rx = cipher.NewCBCDecrypter(block, iv[:])
	r.tx = cipher.NewCBCEncrypter(block, iv[:])
	return nil
}

func trailer(seq uint32, p []byte) []byte {
	h := sha1.New()
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], seq)
	h.Write(b[:])
	h.Write(p)
	return h.Sum(nil)
}

func recordSize(body int) int {
	return (2 + body + sha1.Size + aes.BlockSize - 1) &^ (aes.BlockSize - 1)
}

func (r *records) send(data []byte) (int, error) {
	r.txMu.Lock()
	defer r.txMu.Unlock()
	if r.txErr != nil {
		return 0, r.txErr
	}
	// Both input and automatic layout subscriptions use this writer.
	// A long idle interval must not leave either with an expired deadline.
	if r.streaming {
		if err := r.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return 0, err
		}
	}
	sent := 0
	for len(data) > 0 {
		n := min(len(data), bodyLimit)
		size := recordSize(n)
		packet := make([]byte, 2+size)
		binary.BigEndian.PutUint16(packet, uint16(size))
		plain := packet[2:]
		binary.BigEndian.PutUint16(plain, uint16(n))
		copy(plain[2:], data[:n])
		end := size - sha1.Size
		rand.Read(plain[2+n : end])
		copy(plain[end:], trailer(r.txSeq, plain[:end]))
		r.tx.CryptBlocks(plain, plain)
		if err := writeAll(r.conn, packet); err != nil {
			r.txErr = err
			return sent, err
		}
		r.txSeq++
		sent += n
		data = data[n:]
	}
	return sent, nil
}

func (r *records) invalid() error {
	r.conn.Close()
	return fmt.Errorf("%w: invalid Apple record", ErrAuth)
}

// Read exposes an authenticated stream. A single large rectangle may
// span records, and one framebuffer update may contain several rectangles.
func (r *records) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		var header [2]byte
		if _, err := io.ReadFull(r.conn, header[:]); err != nil {
			return 0, err
		}
		n := int(binary.BigEndian.Uint16(header[:]))
		if n < recordSize(0) || n%aes.BlockSize != 0 {
			return 0, r.invalid()
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(r.conn, p); err != nil {
			return 0, err
		}
		r.rx.CryptBlocks(p, p)
		end := n - sha1.Size
		if subtle.ConstantTimeCompare(trailer(r.rxSeq, p[:end]), p[end:]) != 1 {
			return 0, r.invalid()
		}
		length := int(binary.BigEndian.Uint16(p))
		if length == 0 || recordSize(length) != n {
			return 0, r.invalid()
		}
		r.pending = p[2 : 2+length]
		r.rxSeq++
	}
	count := copy(dst, r.pending)
	r.pending = r.pending[count:]
	return count, nil
}
