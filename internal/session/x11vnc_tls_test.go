package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestX11VNCFileSelection(t *testing.T) {
	// Neither the login nor the TLS wrapper implies file support.
	for _, code := range []uint32{1, 2, 5, 6, 30, 113, 118, 119, 129, 130, 257, 258, 259, 260, 261, 262} {
		t.Run(rfb.SecurityName(code), func(t *testing.T) {
			n := rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, VeNCrypt: code >= 257, SecurityType: code}
			if x11vncFiles(n, false) || !x11vncFiles(n, true) {
				t.Fatalf("login changed the file dialect for %+v", n)
			}
			n.UltraVNC = true
			if x11vncFiles(n, true) {
				t.Fatal("overrode negotiated WinVNC dialect")
			}
		})
	}
	for _, tc := range []struct {
		name         string
		n            rfb.Negotiation
		auto, manual bool
	}{
		{"3.3", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 3, Minor: 3}, false, true},
		{"3.6", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 6, Minor: 3, UltraVNC: true}, true, true},
		{"3.7", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 7, Minor: 7}, false, true},
		{"Tight", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, Tight: true}, false, true},
		{"Apple", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 889, Minor: 8}, false, false},
		{"KasmVNC", rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, KasmVNC: true}, false, false},
		{"4.0", rfb.Negotiation{AdvertisedMajor: 4, AdvertisedMinor: 0, Minor: 8}, false, false},
	} {
		if x11vncFiles(tc.n, false) != tc.auto || x11vncFiles(tc.n, true) != tc.manual {
			t.Errorf("%s: wrong file selection", tc.name)
		}
	}
}

func TestX11VNCFilePermissionAfterLogin(t *testing.T) {
	for _, op := range []string{"upload", "download"} {
		t.Run(op, func(t *testing.T) {
			s, p := modernSession(t, Options{Files: true, X11VNCFiles: true}, 8, false, nil)
			p.frame(s) // Authentication and the first frame do not ask for file access.
			if !s.X11VNCFiles() || s.Negotiated().UltraVNC || s.Negotiated().UsesPassword() {
				t.Fatal("unexpected negotiation", s.Negotiated())
			}
			local := filepath.Join(t.TempDir(), "file")
			done := make(chan error, 1)
			go func() {
				if op == "upload" {
					done <- s.Upload(t.Context(), local, "/file", uvft.UploadHooks{})
				} else {
					done <- s.Download(t.Context(), "/file", local, nil)
				}
			}()
			p.Want([]byte{7, uvft.Abort, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
			p.FT(uvft.Access, 0, uvft.Failure, "")
			if err := <-done; !errors.Is(err, uvft.ErrAccessDenied) || s.FilesAvailable() {
				t.Fatal("expected file access rejection", err)
			}
			p.frame(s) // A denial disables only file transfer.
		})
	}
}

// scripts/test-x11vnc.sh runs this test with a disposable Xvfb display,
// temporary credentials and a private certificate on a loopback listener.
func TestX11VNCNativeTLS(t *testing.T) {
	lab := os.Getenv("FERRY_TEST_X11VNC_TLS")
	if lab == "" {
		t.Skip("requires scripts/test-x11vnc.sh")
	}
	addr, err := netip.ParseAddrPort(os.Getenv("FERRY_TEST_ADDR"))
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("expected a local x11vnc test server")
	}
	password, err := os.ReadFile(filepath.Join(lab, "client"))
	if err != nil {
		t.Fatal(err)
	}
	const tlsNone, tlsVNC, x509None, x509VNC = 257, 258, 260, 261
	type testCase struct {
		name      string
		opt       Options
		auth      uint32
		wantFiles bool
	}
	cases := []testCase{
		{"auto", Options{Files: true}, x509VNC, false},
		{"disabled", Options{X11VNCFiles: true}, x509VNC, false},
		{"view-only", Options{Files: true, X11VNCFiles: true, ViewOnly: true}, x509VNC, false},
		{"X509VNC", Options{Files: true, X11VNCFiles: true}, x509VNC, true},
		{"TLSVNC", Options{Files: true, X11VNCFiles: true, Auth: rfb.AuthTLSVNC}, tlsVNC, true},
	}
	if os.Getenv("FERRY_TEST_X11VNC_NOPW") == "1" {
		password = nil
		cases = []testCase{
			{"X509None", Options{Files: true, X11VNCFiles: true}, x509None, true},
			{"TLSNone", Options{Files: true, X11VNCFiles: true, Auth: rfb.AuthTLSNone}, tlsNone, true},
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			opt := tc.opt
			opt.Password = strings.TrimSpace(string(password))
			opt.SeparateDownloads = true
			anonymous := tc.auth == tlsVNC || tc.auth == tlsNone
			if anonymous {
				opt.ConfirmUnverified = func(_ context.Context, n rfb.Negotiation) error {
					if !n.AnonymousTLS() || n.SecurityType != tc.auth {
						return fmt.Errorf("unexpected security type %d", n.SecurityType)
					}
					return nil
				}
			} else {
				opt.RequireTLS = true
				opt.TLS = matrixTLS(t, filepath.Join(lab, "cert"))
			}
			s, err := Dial(ctx, addr.String(), opt)
			// Ubuntu 24.04's x11vnc 0.9.16 advertises anonymous TLS even when
			// OpenSSL cannot negotiate any anonymous cipher on the server.
			if anonymous && errors.Is(err, rfb.ErrTLS) {
				// The server may log the cipher error just after closing the socket.
				for attempt := range 21 {
					log, _ := os.ReadFile(filepath.Join(lab, "log"))
					if !strings.Contains(string(log), "x11vnc version: 0.9.16 ") {
						break
					}
					if strings.Contains(string(log), "no shared cipher") {
						t.Skip("x11vnc 0.9.16: no shared cipher for anonymous TLS")
					}
					if attempt < 20 {
						time.Sleep(25 * time.Millisecond)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.WaitForDownloads(ctx); err != nil {
				t.Fatal(err)
			}
			n := s.Negotiated()
			if n.AdvertisedMinor != 8 || n.UltraVNC || !n.EncryptsDesktop() || n.SecurityType != tc.auth {
				t.Fatalf("unexpected handshake: %+v", n)
			}
			waitForDamage(t, s, "connect")
			if s.X11VNCFiles() != tc.wantFiles || s.FilesAvailable() != tc.wantFiles {
				t.Fatalf("expected files=%t, got %t", tc.wantFiles, s.FilesAvailable())
			}
			if !tc.wantFiles {
				if _, err := s.List(ctx, "/"); err == nil || s.downloadReady != nil {
					t.Fatal("file access enabled without opt-in")
				}
				return
			}
			if s.DownloadFallback() != anonymous || s.TemporaryTrust() != anonymous {
				t.Fatal("unexpected auxiliary connection or trust state")
			}
			checkNativeFileRoundTrip(t, ctx, s, anonymous)
		})
	}
}

func checkNativeFileRoundTrip(t *testing.T, ctx context.Context, s *Session, anonymous bool) {
	t.Helper()
	dir := t.TempDir()
	if _, err := s.List(ctx, dir); err != nil {
		t.Fatal(err)
	}
	local, remote := t.TempDir(), filepath.Join(dir, "中文.bin")
	src, dst := filepath.Join(local, "send"), filepath.Join(local, "receive")
	// LibVNCServer omits the high word on failure. Treating this as a
	// WinVNC reply would desynchronize the stream before the next file.
	if err := s.Download(ctx, remote, dst, nil); err == nil || !s.FilesAvailable() {
		t.Fatal("missing file did not produce a recoverable failure", err)
	}
	data := make([]byte, 2*uvft.BlockSize+1)
	rand.Read(data)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Upload(ctx, src, remote, uvft.UploadHooks{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Download(ctx, remote, dst, nil); err != nil {
		t.Fatal(err)
	}
	if hash := hashFile(t, src); hash != hashFile(t, remote) || hash != hashFile(t, dst) {
		t.Fatal("transfer SHA-256 mismatch")
	}
	_, download := s.TrafficByChannel()
	if anonymous && download != (ChannelTraffic{}) || !anonymous && download.Received < uint64(len(data)) {
		t.Fatalf("wrong download channel: %+v", download)
	}
	checkDesktop(t, s, "native TLS file transfer")
}
