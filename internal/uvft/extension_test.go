package uvft

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

// Deliberately split each 12-byte header across several writes.
func (s mockServer) split(a []byte) {
	for _, n := range []int{1, 2, 5, 3} {
		s.send(a[:n])
		a = a[n:]
	}
	s.send(a)
}

func get(t *testing.T, c *rfb.Conn, kind byte, size uint32) []byte {
	t.Helper()
	ev, err := c.Receive()
	e, ok := ev.(Message)
	if !ok || err != nil || kind != e.Kind || size != e.Size {
		t.Fatalf("event expected k=%d size=%d, got %T %d %d %v", kind, size, ev, e.Kind, e.Size, err)
	}
	return e.Data
}

func put(t *testing.T, c *rfb.Conn, m Message) {
	t.Helper()
	if err := m.Send(c); err != nil {
		t.Fatal(err)
	}
}

// Interleave a desktop update with both directions, then send an error
// header without a high word and check that the next update is intact.
func TestExtension(t *testing.T) {
	for _, length := range []int{0, 1, 8192, 8193, 1048576} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			data := make([]byte, length)
			for i := range data {
				data[i] = byte(i * 113)
			}
			path := []byte("C:\\tmp\\中文,测试.bin")
			timed := append(bytes.Clone(path), ',')
			n := uint32(length)
			exercise(t, &rfb.Config{ReadExtension: ReadServer}, func(s mockServer) {
				s.expect([]byte{7, 7, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
				s.split([]byte{7, 14, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0})
				s.expect(packet(8, 0, n, timed, true))
				s.split(packet(9, 0, 0, path, false))
				for offset := 0; offset < length; offset += 8192 {
					s.expect(packet(5, 0, 0, data[offset:min(length, offset+8192)], false))
					if offset == 0 {
						s.desktop()
					}
				}
				s.expect(packet(6, 0, 0, nil, false))
				s.expect(packet(3, 0, 0, path, false))
				s.split(packet(4, 0, n, timed, true))
				s.expect(packet(4, 0, n, nil, false))
				for offset := 0; offset < length; offset += 8192 {
					s.split(packet(5, 0, 0, data[offset:min(length, offset+8192)], false))
					if offset == 0 {
						s.desktop()
					}
				}
				s.split(packet(6, 0, 0, nil, false))
				s.expect(packet(3, 0, 0, []byte("C:\\nothing"), false))
				s.split(packet(4, 0, 0xffffffff, []byte("C:\\nothing"), false))
				s.desktop()
			}, func(c *rfb.Conn) {
				if c.AdvertisedMinor() != 6 {
					t.Fatal("lost original banner")
				}

				put(t, c, Message{Kind: Abort, Param: 3})
				get(t, c, 14, 1)
				put(t, c, Message{Kind: Offer, Size: n, Data: timed})
				get(t, c, 9, 0)
				for offset := 0; offset < length; offset += 8192 {
					put(t, c, Message{Kind: Block, Data: data[offset:min(length, offset+BlockSize)]})
					if offset == 0 {
						checkUpdate(t, c)
					}
				}
				put(t, c, Message{Kind: End})
				put(t, c, Message{Kind: Request, Data: path})
				if !bytes.Equal(get(t, c, 4, n), timed) {
					t.Fatal("wrong path")
				}
				put(t, c, Message{Kind: Header, Size: n})
				var b bytes.Buffer
				for offset := 0; offset < length; offset += 8192 {
					b.Write(get(t, c, 5, 0))
					if offset == 0 {
						checkUpdate(t, c)
					}
				}
				get(t, c, 6, 0)
				if !bytes.Equal(b.Bytes(), data) {
					t.Fatal("data mismatch")
				}
				put(t, c, Message{Kind: Request, Data: []byte("C:\\nothing")})
				get(t, c, 4, 0xffffffff)
				checkUpdate(t, c)
			})
		})
	}
}

// The sender must yield before every block, including a short final block.
// Verify wire order and that the previous contents of the buffer do not leak.
func TestInteractiveInputBeforeBlock(t *testing.T) {
	full := bytes.Repeat([]byte{0xab}, BlockSize)
	short := []byte{1}
	exercise(t, &rfb.Config{ReadExtension: ReadServer}, func(s mockServer) {
		s.expect([]byte{4, 1, 0, 0, 0, 0, 0, 'z'})
		s.expect(packet(Block, 0, 0, full, false))
		s.expect([]byte{4, 0, 0, 0, 0, 0, 0, 'z'})
		s.expect(packet(Block, 0, 0, short, false))
		s.expect(packet(End, 0, 0, nil, false))
	}, func(conn *rfb.Conn) {
		down := false
		c := NewClient(t.Context(), conn, new(Limits), func() error {
			down = !down
			return conn.Key('z', down)
		})
		for _, m := range []Message{{Kind: Block, Data: full}, {Kind: Block, Data: short}, {Kind: End}} {
			if err := c.write(t.Context(), m); err != nil {
				t.Fatal(err)
			}
		}
	})
}
