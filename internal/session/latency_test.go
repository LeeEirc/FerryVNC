package session

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

// Hold one file packet inside Write, where it owns the RFB transmit lock.
type stalledUpload struct {
	net.Conn
	started, resume chan struct{}
	partial         bool
}

func (c *stalledUpload) Write(b []byte) (int, error) {
	if len(b) > 20 && b[0] == 7 && b[1] == uvft.Block {
		close(c.started)
		<-c.resume
		if c.partial {
			n, err := c.Conn.Write(b[:20])
			if err != nil {
				return n, err
			}
			return n, &net.OpError{Op: "write", Net: "tcp", Err: os.ErrDeadlineExceeded}
		}
	}
	return c.Conn.Write(b)
}

func TestDesktopDuringBlockedWrite(t *testing.T) {
	for _, mode := range []string{"resume", "partial"} {
		t.Run(mode, func(t *testing.T) {
			c := &stalledUpload{started: make(chan struct{}), resume: make(chan struct{}), partial: mode == "partial"}
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				var err error
				c.Conn, err = (&net.Dialer{}).DialContext(ctx, network, addr)
				return c, err
			}
			s, p := connectWith(t, Options{Files: true, Dial: dial}, 6)
			resume := sync.OnceFunc(func() { close(c.resume) })
			defer resume()
			browse(t, s, p)
			src := filepath.Join(t.TempDir(), "src")
			if err := os.WriteFile(src, make([]byte, uvft.BlockSize), 0600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- s.Upload(t.Context(), src, "/item", uvft.UploadHooks{}) }()
			p.Request(uvft.DirectoryRequest)
			p.FT(uvft.DirectoryEntry, 1, 0, "C:\\")
			p.FT(uvft.DirectoryEntry, 0, 0, "")
			p.Request(uvft.Offer)
			p.ReadN(4)
			p.FT(uvft.Accept, 0, 0, "")
			select {
			case <-c.started:
			case <-time.After(time.Second):
				t.Fatal("missing upload block")
			}
			s.Key('a', true)
			if c.partial {
				resume()
				p.ReadN(20)
				var buf [1]byte
				if n, err := p.Read(buf[:]); n != 0 || !errors.Is(err, io.EOF) {
					t.Fatalf("expected EOF before any key, abort or refresh, got %x %v", buf[:n], err)
				}
				select {
				case <-s.Done():
				case <-time.After(time.Second):
					t.Fatal("partial write left session active")
				}
			} else {
				s.TakeDamage()
				// A clipboard Notify needs a reply behind the stalled upload.
				p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
				p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 47, 22, 33, 0})
				waitForDamage(t, s, "blocked upload")
				s.Frame(func(pix []byte, _, _ int) {
					if pix[0] != 47 {
						t.Error("stale frame")
					}
				})
				resume()
				p.Request(uvft.Block)
				p.Close()
			}
			if err := <-done; err == nil {
				t.Fatal("interrupted upload succeeded")
			}
		})
	}
}

func TestQueuedResizeKeepsFullRefresh(t *testing.T) {
	s, p := connect(t, false, 6)
	defer p.Close()
	func() {
		// Collect a resize, a pixel update and a key in one writer batch.
		s.dispatch.Lock()
		defer s.dispatch.Unlock()
		s.TakeDamage()
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 3, 255, 255, 255, 33})
		waitForDamage(t, s, "resize")
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0})
		waitForDamage(t, s, "new pixel")
		s.Key('a', true)
	}()
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 3})
	s.Key('a', false)
	p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'a'})
}

// Stop reading mid-upload to fill the send queue. Then drain one 8 KiB
// packet every 8 ms and verify that key and mouse edges arrive in order.
// Log latency instead of asserting clock timings on shared CI runners.
func TestInputDuringCongestedUpload(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	if err := p.Conn.(*net.TCPConn).SetReadBuffer(64 << 10); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(src, 8<<20); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Upload(ctx, src, "/remote", uvft.UploadHooks{}) }()
	p.Request(uvft.DirectoryRequest)
	p.FT(uvft.DirectoryEntry, 1, 0, "C:\\")
	p.FT(uvft.DirectoryEntry, 0, 0, "")
	p.Request(uvft.Offer)
	p.ReadN(4)
	p.FT(uvft.Accept, 0, 0, "")
	p.Request(uvft.Block)
	time.Sleep(80 * time.Millisecond)

	start := time.Now()
	s.Key('z', true)
	s.Key('z', false)
	s.Pointer(0, 0, 1)
	s.Pointer(1, 1, 1)
	s.Pointer(1, 1, 0)
	var queued int
	for _, event := range [][]byte{
		{4, 1, 0, 0, 0, 0, 0, 'z'}, {4, 0, 0, 0, 0, 0, 0, 'z'},
		{5, 1, 0, 0, 0, 0}, {5, 1, 0, 1, 0, 1}, {5, 0, 0, 1, 0, 1},
	} {
		for {
			typ := p.ReadN(1)[0]
			if typ == event[0] {
				p.Want(event[1:])
				break
			}
			if typ != 7 {
				t.Fatalf("unexpected message %d", typ)
			}
			p.Want([]byte{uvft.Block, 0, 0, 0, 0, 0, 0, 0, 0, 32, 0})
			p.ReadN(uvft.BlockSize)
			queued += uvft.BlockSize
			time.Sleep(8 * time.Millisecond)
		}
	}
	t.Logf("queued=%d KiB, all five events received in %v", queued>>10, time.Since(start))
	cancel()
	p.Close()
	if err := <-done; err == nil {
		t.Fatal("interrupted upload succeeded")
	}
}

func TestDisconnectDuringBlockedInput(t *testing.T) {
	s, p := connect(t, true, 6)
	s.Key('a', true)
	s.Pointer(1, 1, 1)
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a', 5, 1, 0, 1, 0, 1})

	// The old canvas can still receive events while the writer is busy.
	func() {
		s.dispatch.Lock()
		defer s.dispatch.Unlock()
		s.Pointer(1, 1, 0)
		s.Key('a', false)
		s.queueUpdate(true)
		s.Disconnect()
		s.Pointer(0, 0, 0)
		s.Pointer(0, 0, 1)
		s.Pointer(0, 0, 0)
		s.Pointer(0, 0, 8)
		s.Pointer(0, 0, 0)
		s.Key('b', true)
		s.Key('b', false)
		if err := s.SetClipboard("late"); err == nil {
			t.Error("accepted text after disconnect")
		}
		s.Disconnect()
	}()
	p.Want([]byte{5, 0, 0, 1, 0, 1, 4, 0, 0, 0, 0, 0, 0, 'a'})
	if extra, err := io.ReadAll(p); err != nil || len(extra) != 0 {
		t.Fatalf("expected EOF after releases, got %x, %v", extra, err)
	}
	if !errors.Is(s.Err(), context.Canceled) {
		t.Fatalf("disconnect cause: %v", s.Err())
	}
}
