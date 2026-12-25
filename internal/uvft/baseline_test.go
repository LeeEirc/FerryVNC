package uvft

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

type mockServer struct{ net.Conn }

func (s mockServer) send(data []byte) {
	if _, err := s.Write(data); err != nil {
		panic(err)
	}
}

func (s mockServer) read(n int) []byte {
	a := make([]byte, n)
	if _, err := io.ReadFull(s, a); err != nil {
		panic(err)
	}
	return a
}

func (s mockServer) expect(want []byte) {
	if data := s.read(len(want)); !bytes.Equal(data, want) {
		panic(fmt.Errorf("wire mismatch %x vs %x", data[:min(16, len(data))], want[:min(16, len(want))]))
	}
}

func (s mockServer) desktop() {
	s.send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 11, 22, 33, 0})
	if s.read(10)[0] != 3 {
		panic("no incremental request")
	}
}

func (s mockServer) setup(t *testing.T) {
	s.send([]byte("RFB 003.006\n"))
	version := s.read(12)
	t.Logf("server advertised 3.6, client returned %q", version)
	if string(version) != "RFB 003.003\n" {
		panic("unexpected client version")
	}
	s.send([]byte{0, 0, 0, 1})
	s.expect([]byte{1})
	s.send([]byte{0, 2, 0, 2, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 0})
	if s.read(20)[0] != 0 {
		panic("no format")
	}
	h := s.read(4)
	if h[0] != 2 {
		panic("no encodings")
	}
	s.read(int(binary.BigEndian.Uint16(h[2:])) * 4)
	if s.read(10)[0] != 3 {
		panic("no update request")
	}
	s.desktop()
}

func exercise(t *testing.T, cfg *rfb.Config, script func(s mockServer), viewer func(*rfb.Conn)) {
	a, b := net.Pipe()
	defer a.Close()
	done := make(chan error, 1)
	go func() {
		defer b.Close()
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("fixture: %v", p)
			}
		}()
		b.SetDeadline(time.Now().Add(5 * time.Second))
		s := mockServer{b}
		s.setup(t)
		script(s)
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := rfb.NewConn(ctx, a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.SetDeadline(time.Now().Add(5 * time.Second))
	checkUpdate(t, c)
	viewer(c)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func checkUpdate(t *testing.T, c *rfb.Conn) {
	e, err := c.Receive()
	if _, ok := e.(rfb.UpdateEvent); !ok || err != nil {
		t.Fatalf("missing update %T %v", e, err)
	}
	c.Frame(func(pix []byte, w, h int) {
		if w != 2 || h != 2 || !bytes.Equal(pix[:3], []byte{11, 22, 33}) {
			t.Fatal("wrong raw pixel")
		}
	})
}

// high adds the four bytes that are not included in the counted filename.
func packet(k, p byte, size uint32, data []byte, high bool) []byte {
	a := []byte{7, k, p, 0}
	a = binary.BigEndian.AppendUint32(a, size)
	a = binary.BigEndian.AppendUint32(a, uint32(len(data)))
	a = append(a, data...)
	if high {
		a = binary.BigEndian.AppendUint32(a, 0)
	}
	return a
}

func TestDefaultHandlerRejectsType7(t *testing.T) {
	exercise(t, nil, func(s mockServer) { s.send(packet(14, 0, 1, nil, false)) }, func(c *rfb.Conn) {
		_, err := c.Receive()
		t.Logf("RAW update OK, first file-transfer message: %v", err)
		if !errors.Is(err, rfb.ErrProtocol) {
			t.Fatal(err)
		}
	})
}
