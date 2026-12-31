package session

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

// Run the modern security list over a pipe. Unexpected extra dials
// (e.g. probing a generic 3.8 server for files) are test failures.
func modernSession(t *testing.T, opt Options, minor int, ultra bool, auxiliary func(testpeer.Peer)) (*Session, peer) {
	t.Helper()
	s, p, _ := modernSessionAtWidth(t, opt, minor, ultra, auxiliary, 2)
	return s, p
}

func modernSessionAtWidth(t *testing.T, opt Options, minor int, ultra bool, auxiliary func(testpeer.Peer), width uint16) (*Session, peer, []uint32) {
	t.Helper()
	makePipe := func() (net.Conn, testpeer.Peer) {
		c, server := net.Pipe()
		t.Cleanup(func() { c.Close(); server.Close() })
		server.SetDeadline(time.Now().Add(5 * time.Second))
		return c, testpeer.New(t, server)
	}
	client, p := makePipe()
	dials := []net.Conn{client}
	var aux testpeer.Peer
	if auxiliary != nil {
		var c net.Conn
		c, aux = makePipe()
		dials = append(dials, c)
	}
	opt.Dial = func(context.Context, string, string) (net.Conn, error) {
		if len(dials) == 0 {
			t.Error("unexpected second connection")
			return nil, errors.New("unexpected dial")
		}
		c := dials[0]
		dials = dials[1:]
		return c, nil
	}
	var s *Session
	done := make(chan error, 1)
	go func() {
		var err error
		s, err = Dial(t.Context(), "localhost:5900", opt)
		done <- err
	}()
	modernInit(t, p, minor, ultra, width)
	p.ReadN(20) // SetPixelFormat
	p.Want([]byte{2, 0})
	encodings := make([]uint32, binary.BigEndian.Uint16(p.ReadN(2)))
	if err := binary.Read(p, binary.BigEndian, encodings); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(encodings, 0xffff8005) != ultra {
		t.Fatalf("unexpected MonitorInfo negotiation for UltraVNC=%t: %x", ultra, encodings)
	}
	p.Want([]byte{3, 0, 0, 0, 0, 0, byte(width >> 8), byte(width), 0, 2})
	if auxiliary != nil {
		auxiliary(aux)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.WaitForDownloads(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, peer{p, t}, encodings
}

func modernInit(t *testing.T, p testpeer.Peer, minor int, ultra bool, width uint16) {
	t.Helper()
	p.Send(fmt.Appendf(nil, "RFB 003.%03d\n", minor))
	p.Want([]byte("RFB 003.008\n"))
	if ultra {
		p.Send([]byte{3, 17, 117, 1})
		p.Want([]byte{17})
		p.Send([]byte{255, 255, 255, 255})
	}
	p.Send([]byte{1, 1})
	p.Want([]byte{1})
	p.Send([]byte{0, 0, 0, 0})
	p.Want([]byte{1}) // ClientInit only once, after the final status
	init := append([]byte{byte(width >> 8), byte(width), 0, 2}, make([]byte, 16)...)
	init = binary.BigEndian.AppendUint32(init, uint32(len(testpeer.DesktopName)))
	p.Send(append(init, testpeer.DesktopName...))
}

func TestUltraFileNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		minor                          int
		ultra, enabled, viewOnly, want bool
	}{
		{"ordinary", 8, false, true, false, false},
		{"Apple", 889, false, true, false, false},
		{"disabled", 8, true, false, false, false},
		{"view-only", 8, true, true, true, false},
		{"WinVNC", 8, true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := modernSession(t, Options{Files: tc.enabled, ViewOnly: tc.viewOnly, SeparateDownloads: !tc.want}, tc.minor, tc.ultra, nil)
			if s.FilesAvailable() != tc.want || s.MayDelayClipboard() || s.conn.Negotiated().UltraVNC != tc.ultra {
				t.Fatalf("negotiated %+v, files %v", s.conn.Negotiated(), s.FilesAvailable())
			}
			p.frame(s) // No unsolicited file or clipboard traffic.
			if !tc.want {
				if _, err := s.List(t.Context(), "/"); err == nil {
					t.Fatal("list allowed")
				}
				return
			}
			if s.CheckFileName("中文") == nil || s.CheckFileName("a.txt") != nil ||
				s.CanDelete(uvft.Entry{Name: "docs", Dir: true}) || !s.CanDelete(uvft.Entry{Name: "a.txt"}) {
				t.Fatal("unexpected WinVNC file capabilities")
			}
			browse(t, s, p)
			done := make(chan error, 1)
			dst := filepath.Join(t.TempDir(), "missing")
			go func() { done <- s.Download(t.Context(), "/missing", dst, nil) }()
			p.Request(uvft.Request)
			p.FT(uvft.Header, 0, uvft.Failure, "C:\\missing")
			p.Send([]byte{255, 255, 255, 255}) // high word even on WinVNC failure
			p.frame(s)
			if err := <-done; err == nil || !s.FilesAvailable() {
				t.Fatal("failure disabled the desktop or file channel", err)
			}
		})
	}
}

func TestUltraFilePermissionDenied(t *testing.T) {
	s, p := modernSession(t, Options{Files: true}, 8, true, nil)
	done := make(chan error, 1)
	go func() { _, err := s.List(t.Context(), "/"); done <- err }()
	p.Want([]byte{7, 7, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	p.FT(uvft.Access, 0, uvft.Failure, "")
	if err := <-done; !errors.Is(err, uvft.ErrDisabled) || s.FilesAvailable() {
		t.Fatal("file permission denial", err)
	}
	p.frame(s)
}

func TestUltraUnicodeDownloadUsesConfirmedChannel(t *testing.T) {
	s, p := modernSession(t, Options{Files: true, SeparateDownloads: true}, 8, true, func(aux testpeer.Peer) {
		modernInit(t, aux, 8, true, 2)
	})
	done := make(chan error, 1)
	go func() { _, err := s.List(t.Context(), "/"); done <- err }()
	p.Request(uvft.Abort)
	p.FT(uvft.Access, 0, 1, "")
	p.Want([]byte{7, 1, 1, 128, 0, 0, 0, 0, 0, 0, 0, 3, 'C', ':', '\\'})
	p.Send([]byte{7, 2, 1, 128, 0, 0, 0, 0, 0, 0, 0, 3, 'C', ':', '\\'})
	p.FT(uvft.DirectoryEntry, 0, 0, "")
	if err := <-done; err != nil || s.DownloadFallback() || s.CheckFileName("文") != nil {
		t.Fatal("Unicode directory negotiation failed", err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	go func() { done <- s.Download(t.Context(), "/文", dst, nil) }()
	if name := p.Request(uvft.Request); name != "C:\\文" {
		t.Fatal(name)
	}
	p.FT(uvft.Header, 0, 2, "C:\\文")
	p.Send(make([]byte, 4))
	p.Request(uvft.Header)
	p.FT(uvft.Block, 0, 0, "ok")
	p.FT(uvft.End, 0, 0, "")
	if err := <-done; err != nil || s.DownloadFallback() {
		t.Fatal("Unicode download interrupted auxiliary channel", err)
	}
	p.frame(s)
}

func TestUltraAuxiliaryConnection(t *testing.T) {
	for _, match := range []bool{true, false} {
		t.Run(fmt.Sprint(match), func(t *testing.T) {
			var files testpeer.Peer
			s, p := modernSession(t, Options{Files: true, SeparateDownloads: true}, 8, true, func(aux testpeer.Peer) {
				files = aux
				if !match {
					// An ordinary 3.8 connection with the same final method
					// lacks the desktop's negotiated UltraVNC capability.
					aux.Send([]byte("RFB 003.008\n"))
					aux.Want([]byte("RFB 003.008\n"))
					aux.Send([]byte{1, 1})
					aux.Want([]byte{1})
					wantClosed(t, aux)
					return
				}
				modernInit(t, aux, 8, true, 2)
			})
			if s.DownloadFallback() == match {
				t.Fatal("unexpected file channel selection")
			}
			browse(t, s, p)
			if !match {
				files = p.Peer
			}
			dst := filepath.Join(t.TempDir(), "a")
			done := make(chan error, 1)
			go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
			if match {
				beginDownload(t, files, 2)
			} else {
				files.Request(uvft.Request)
				files.FT(uvft.Header, 0, 2, "C:\\a")
				files.Send([]byte{0, 0, 0, 0})
				files.Request(uvft.Header)
			}
			files.FT(uvft.Block, 0, 0, "ok")
			files.FT(uvft.End, 0, 0, "")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			p.frame(s)
		})
	}
}
