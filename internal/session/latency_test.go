package session

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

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
