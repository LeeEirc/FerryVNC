package session

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func dialSeparate(t *testing.T, name string) (*Session, peer, testpeer.Peer, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	var s *Session
	done := make(chan struct{})
	go func() {
		s, err = Dial(ctx, ln.Addr().String(), Options{Files: true, SeparateDownloads: true})
		close(done)
	}()
	desktop := peer{testpeer.Accept(t, ln, 6), t}
	files := testpeer.AcceptInit(t, ln, 6, name)
	<-done
	if s != nil {
		t.Cleanup(s.Close)
		if err := s.WaitForDownloads(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return s, desktop, files, err
}

func wantClosed(t *testing.T, p testpeer.Peer) {
	t.Helper()
	if n, err := p.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("expected EOF, read %d bytes, err=%v", n, err)
	}
}

func TestDesktopDisconnectBeforeDownloadDial(t *testing.T) {
	// The main connection has a frame, but the second dial has not
	// reached the server. A normal EOF must still allow a desktop retry.
	started := make(chan struct{})
	first := true
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if first {
			first = false
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s, desktop := connectWith(t, Options{Files: true, SeparateDownloads: true, Dial: dial}, 6)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("missing auxiliary dial")
	}
	if !s.DownloadPending() {
		t.Fatal("auxiliary dial should still be pending")
	}
	desktop.Close()
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("desktop did not close")
	}
	if err := s.Err(); !errors.Is(err, io.EOF) || errors.Is(err, ErrSeparateDownloads) {
		t.Fatalf("ordinary disconnect attributed to another client: %v", err)
	}
}

func TestDesktopProtocolErrorDuringDownloadHandshake(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	first := true
	s, desktop := connectWith(t, Options{Files: true, SeparateDownloads: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if first {
				first = false
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			return client, nil
		}}, 6)
	aux := testpeer.New(t, server)
	aux.SetDeadline(time.Now().Add(3 * time.Second))
	aux.Send([]byte("RFB 003.006\n"))
	aux.Want([]byte("RFB 003.003\n"))
	// We have two connections, but a bad desktop message is still a
	// protocol error, not evidence that one client displaced the other.
	desktop.Send([]byte{99})
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("unexpected desktop message ignored")
	}
	if err := s.Err(); !errors.Is(err, rfb.ErrProtocol) || errors.Is(err, ErrSeparateDownloads) {
		t.Fatal(err)
	}
}

func TestSeparateDownloadDialFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	target := ln.Addr().String()
	denied := errors.New("dial denied")
	for _, failAt := range []int{1, 2} {
		calls := 0
		dial := func(ctx context.Context, network, address string) (net.Conn, error) {
			calls++
			if network != "tcp" || address != target {
				t.Errorf("dial %d got %s %s, want tcp %s", calls, network, address, target)
			}
			if calls >= failAt {
				return nil, denied
			}
			return (&net.Dialer{}).DialContext(ctx, network, target)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		done := make(chan error, 1)
		var live *Session
		var progress []string
		go func() {
			s, err := Dial(ctx, target, Options{
				Files: true, SeparateDownloads: true, Dial: dial,
				Progress: func(message string) { progress = append(progress, message) },
			})
			live = s
			done <- err
		}()
		if failAt == 2 {
			desktop := peer{testpeer.Accept(t, ln, 6), t}
			if err := <-done; err != nil || live == nil {
				t.Fatal("desktop dial failed", err)
			}
			if err := live.WaitForDownloads(ctx); err != nil || calls != 2 || !live.DownloadFallback() {
				t.Fatalf("expected fallback, calls=%d, err=%v", calls, err)
			}
			desktop.frame(live)
			browse(t, live, desktop)
			live.Close()
		} else if err := <-done; !errors.Is(err, denied) || calls != 1 || live != nil {
			t.Fatalf("failed first dial: got %d calls, err=%v", calls, err)
		}
		cancel()
		want := []string{"正在建立连接…"}
		if failAt == 2 {
			// A failed auxiliary dial must not restart desktop progress.
			want = append(want, "正在协商协议…", "正在进行身份认证…", "正在初始化桌面…")
		}
		if !slices.Equal(progress, want) {
			t.Fatalf("dial failure %d: progress %v, want %v", failAt, progress, want)
		}
	}
}

func TestSeparateDownloadWrongDesktop(t *testing.T) {
	s, desktop, files, err := dialSeparate(t, "another desktop")
	if err != nil || s == nil || !s.DownloadFallback() {
		t.Fatal("did not discard a different desktop", err)
	}
	desktop.frame(s)
	wantClosed(t, files)
}

func beginDownload(t *testing.T, p testpeer.Peer, size uint32) {
	t.Helper()
	// The first bytes after ServerInit must be the UVFT permission probe.
	p.Want([]byte{7, uvft.Abort, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	p.FT(uvft.Access, 0, 1, "")
	if got := p.Request(uvft.Request); got != "C:\\a" {
		t.Fatal(got)
	}
	p.FT(uvft.Header, 0, size, "C:\\a")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(uvft.Header)
}

func TestSeparateDownloads(t *testing.T) {
	s, desktop, files, err := dialSeparate(t, testpeer.DesktopName)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "a")
	done := make(chan error, 1)
	// Stall the disk consumer and send more blocks than fit in the UVFT inbox.
	blocked, resume := make(chan struct{}), make(chan struct{})
	go func() {
		done <- s.Download(t.Context(), "/a", dst, func(n, _ int64) {
			if n == 1 {
				close(blocked)
				select {
				case <-resume:
				case <-s.Done():
				}
			}
		})
	}()
	// No prior directory listing. Both channels must confirm access.
	desktop.Want([]byte{7, uvft.Abort, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	desktop.FT(uvft.Access, 0, 1, "")
	beginDownload(t, files, 32)
	for range 32 {
		files.FT(uvft.Block, 0, 0, "x")
	}
	files.FT(uvft.End, 0, 0, "")
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("download stalled before first block")
	}
	// Queue one batch so the incremental request must follow all four edges.
	s.dispatch.Lock()
	s.Key('z', true)
	s.Key('z', false)
	s.Pointer(1, 1, 1)
	s.Pointer(1, 1, 0)
	s.dispatch.Unlock()
	desktop.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z', 4, 0, 0, 0, 0, 0, 0, 'z'})
	desktop.Want([]byte{5, 1, 0, 1, 0, 1, 5, 0, 0, 1, 0, 1})
	desktop.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	desktop.frame(s)
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != strings.Repeat("x", 32) {
		t.Fatal("download mismatch", b, err)
	}

	// Reuse the authorized file connection. A rejected request is recoverable.
	go func() { done <- s.Download(t.Context(), "/b", dst+"b", nil) }()
	if got := files.Request(uvft.Request); got != "C:\\b" {
		t.Fatal(got)
	}
	files.FT(uvft.Header, 0, uvft.Failure, "C:\\b")
	if err := <-done; err == nil || !s.FilesAvailable() {
		t.Fatal("download rejection", err)
	}
	go func() { done <- s.Mkdir(t.Context(), "/", "dir") }()
	desktop.Request(uvft.Command)
	desktop.FT(uvft.CommandReturn, 4, 0, "C:\\dir")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	go func() { done <- s.Upload(t.Context(), dst, "/upload", uvft.UploadHooks{}) }()
	desktop.Request(uvft.DirectoryRequest)
	desktop.FT(uvft.DirectoryEntry, 1, 0, "C:\\")
	desktop.FT(uvft.DirectoryEntry, 0, 0, "")
	desktop.Request(uvft.Offer)
	desktop.ReadN(4)
	desktop.FT(uvft.Accept, 0, uvft.Failure, "")
	if err := <-done; err == nil || !s.FilesAvailable() {
		t.Fatal("upload rejection", err)
	}
	s.Close()
	wantClosed(t, desktop.Peer)
	wantClosed(t, files)
}

func TestSeparateDownloadInterrupted(t *testing.T) {
	for _, action := range []string{"cancel", "disconnect", "unsolicited frame", "close"} {
		t.Run(action, func(t *testing.T) {
			s, desktop, files, err := dialSeparate(t, testpeer.DesktopName)
			if err != nil {
				t.Fatal(err)
			}
			browse(t, s, desktop)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			done := make(chan error, 1)
			go func() { done <- s.Download(ctx, "/a", filepath.Join(dir, "a"), nil) }()
			beginDownload(t, files, 2)
			files.FT(uvft.Block, 0, 0, "x")
			switch action {
			case "cancel":
				cancel()
				files.Request(uvft.Abort)
			case "disconnect":
				files.Close()
			case "unsolicited frame":
				files.Send([]byte{0, 0, 0, 0})
			case "close":
				s.Close()
			}
			if err := <-done; err == nil || action == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("unexpected download result", err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("incomplete download left behind", entries, err)
			}
			if action != "close" {
				if !s.FilesAvailable() || !s.DownloadFallback() {
					t.Fatal("healthy desktop channel not available")
				}
				desktop.frame(s)
				go func() { done <- s.Download(t.Context(), "/b", filepath.Join(dir, "b"), nil) }()
				if got := desktop.Request(uvft.Request); got != "C:\\b" {
					t.Fatal(got)
				}
				desktop.FT(uvft.Header, 0, 0, "C:\\b")
				desktop.Send([]byte{0, 0, 0, 0})
				desktop.Request(uvft.Header)
				desktop.FT(uvft.End, 0, 0, "")
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDownloadRateProbe(t *testing.T) {
	s, desktop, files, err := dialSeparate(t, testpeer.DesktopName)
	if err != nil {
		t.Fatal(err)
	}
	browse(t, s, desktop)
	dst := filepath.Join(t.TempDir(), "a")
	done := make(chan error, 1)
	go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
	beginDownload(t, files, 2)
	s.Key('z', true)
	desktop.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z'})
	desktop.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
	files.FT(uvft.Block, 0, 0, "x")
	files.Want([]byte{0, 0, 0, 0, 8, 8, 0, 1, 0, 7, 0, 7, 0, 3, 5, 2, 0, 0, 0, 0})
	files.Want([]byte{2, 0, 0, 2, 0, 0, 0, 16, 0, 0, 0, 0})
	files.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
	// Eight responses, then a file block and no further screen requests.
	for i := range 8 {
		files.Send([]byte{0, 0, 0, 2,
			0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 0xff,
			0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 16, 0, 0, 0, 2, 1, 2})
		if i < 7 {
			files.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		}
	}
	files.FT(uvft.Block, 0, 0, "y")
	files.FT(uvft.End, 0, 0, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); string(b) != "xy" || err != nil {
		t.Fatal(b, err)
	}
	select {
	case <-s.Frames():
		t.Fatal("auxiliary pixels leaked into desktop")
	default:
	}
	desktop.frame(s)
	s.Close()
	wantClosed(t, files)
}

func TestTrafficIncludesSeparateDownload(t *testing.T) {
	s, desktop, files, err := dialSeparate(t, testpeer.DesktopName)
	if err != nil {
		t.Fatal(err)
	}
	if rx, tx := s.Traffic(); rx != 0 || tx != 0 {
		t.Fatal("counted handshake or initial setup")
	}
	desktop.frame(s)
	browse(t, s, desktop)
	beforeRX, beforeTX := s.Traffic()
	if beforeRX < 20 || beforeTX < 10 {
		t.Fatal("missing desktop traffic")
	}
	main, aux := s.TrafficByChannel()
	if main.Received != beforeRX || main.Sent != beforeTX || aux != (ChannelTraffic{}) {
		t.Fatalf("desktop traffic counted on the wrong connection: %v %v", main, aux)
	}
	done := make(chan error, 1)
	dst := filepath.Join(t.TempDir(), "a")
	go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
	beginDownload(t, files, 2048)
	files.FT(uvft.Block, 0, 0, strings.Repeat("x", 2048))
	files.FT(uvft.End, 0, 0, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The desktop channel was idle throughout the transfer.
	after, aux := s.TrafficByChannel()
	if after != main || aux.Received < 2048 || aux.Sent == 0 {
		t.Fatalf("incorrect separate transfer counters: %v %v", after, aux)
	}
	if rx, tx := s.Traffic(); rx != main.Received+aux.Received || tx != main.Sent+aux.Sent {
		t.Fatalf("incorrect total traffic: received %d, sent %d", rx, tx)
	}
}

func TestDownloadDuringAuxiliaryLogin(t *testing.T) {
	for _, action := range []string{"ready", "fallback", "close"} {
		t.Run(action, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			deadline := time.Now().Add(4 * time.Second)
			ln.(*net.TCPListener).SetDeadline(deadline)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			live := make(chan *Session, 1)
			go func() {
				s, err := Dial(ctx, ln.Addr().String(), Options{Files: true, SeparateDownloads: true})
				if err != nil {
					t.Error(err)
				}
				live <- s
			}()
			desktop := peer{testpeer.Accept(t, ln, 6), t}
			s := <-live
			if s == nil {
				t.FailNow()
			}
			defer s.Close()
			if !s.DownloadPending() || s.DownloadFallback() {
				t.Fatal("missing pending state")
			}
			browse(t, s, desktop)
			dst := filepath.Join(t.TempDir(), "a")
			// An abandoned task cannot disable either connection or create a file.
			canceled, stop := context.WithCancel(ctx)
			stop()
			if err := s.Download(canceled, "/a", dst, nil); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- s.Download(ctx, "/a", dst, nil) }()
			desktop.frame(s)
			var p testpeer.Peer
			switch action {
			case "ready":
				p = testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
				beginDownload(t, p, 1)
			case "fallback":
				wrong := testpeer.AcceptInit(t, ln, 6, "different desktop")
				wantClosed(t, wrong)
				p = desktop.Peer
				if got := p.Request(uvft.Request); got != "C:\\a" {
					t.Fatal(got)
				}
				p.FT(uvft.Header, 0, 1, "C:\\a")
				p.Send(make([]byte, 4))
				p.Request(uvft.Header)
			case "close":
				conn, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				conn.SetDeadline(deadline)
				s.Close()
				wantClosed(t, testpeer.New(t, conn))
				if err := <-done; !errors.Is(err, context.Canceled) && !errors.Is(err, uvft.ErrDisabled) {
					t.Fatal(err)
				}
				if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("cancelled download created a file")
				}
				return
			}
			p.FT(uvft.Block, 0, 0, "x")
			p.FT(uvft.End, 0, 0, "")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if s.DownloadPending() || s.DownloadFallback() != (action == "fallback") {
				t.Fatal("incorrect final route")
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != "x" {
				t.Fatal(got, err)
			}
			desktop.frame(s)
		})
	}
}
