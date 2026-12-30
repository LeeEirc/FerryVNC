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
	// An ordinary RFB 3.8 server may use message 7 for another extension.
	for _, tc := range []struct {
		name    string
		subtype uint32
		want    bool
	}{
		{"TLSVNC", 258, true},
		{"X509VNC", 261, true},
		{"TLSNone", 257, false},
		{"TLSPlain", 259, false},
		{"X509None", 260, false},
		{"X509Plain", 262, false},
		{"VncAuth", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, VeNCrypt: true, SecurityType: tc.subtype}
			if x11vncFiles(n, false) || x11vncFiles(n, true) != tc.want {
				t.Fatalf("wrong file dialect for %+v", n)
			}
			n.UltraVNC = true
			if x11vncFiles(n, true) {
				t.Fatal("overrode negotiated WinVNC dialect")
			}
		})
	}
	n := rfb.Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 889, Minor: 8, VeNCrypt: true, SecurityType: 261}
	if x11vncFiles(n, true) {
		t.Fatal("Apple greeting cannot select x11vnc")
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
	const tlsVNC, x509VNC = 258, 261
	for _, tc := range []struct {
		name      string
		opt       Options
		auth      uint32
		wantFiles bool
	}{
		{"auto", Options{Files: true}, x509VNC, false},
		{"disabled", Options{X11VNCFiles: true}, x509VNC, false},
		{"view-only", Options{Files: true, X11VNCFiles: true, ViewOnly: true}, x509VNC, false},
		{"X509VNC", Options{Files: true, X11VNCFiles: true}, x509VNC, true},
		{"TLSVNC", Options{Files: true, X11VNCFiles: true, Auth: rfb.AuthTLSVNC}, tlsVNC, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			opt := tc.opt
			opt.Password = strings.TrimSpace(string(password))
			opt.SeparateDownloads = true
			anonymous := tc.auth == tlsVNC
			if anonymous {
				opt.ConfirmUnverified = func(_ context.Context, n rfb.Negotiation) error {
					if !n.TLSVNC() {
						return fmt.Errorf("unexpected security type %d", n.SecurityType)
					}
					return nil
				}
			} else {
				opt.RequireTLS = true
				opt.TLS = matrixTLS(t, filepath.Join(lab, "cert"))
			}
			s, err := Dial(ctx, addr.String(), opt)
			// Ubuntu 24.04's x11vnc 0.9.16 advertises TLSVNC even when
			// OpenSSL cannot negotiate any anonymous cipher on the server.
			if anonymous && errors.Is(err, rfb.ErrTLS) {
				log, _ := os.ReadFile(filepath.Join(lab, "log"))
				if strings.Contains(string(log), "x11vnc version: 0.9.16 ") && strings.Contains(string(log), "no shared cipher") {
					t.Skip("x11vnc 0.9.16: no shared cipher for TLSVNC")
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
