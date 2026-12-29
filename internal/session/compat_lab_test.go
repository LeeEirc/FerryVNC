package session

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

// Only use the SSH-forwarded disposable desktops. The regular matrix and
// its configurable external targets always remain view-only.
func TestVNCCompatDesktop(t *testing.T) {
	lab := testpeer.DesktopLab(t)
	for _, tc := range lab.Targets {
		t.Run(tc.Name, func(t *testing.T) {
			m := labServer(t, lab, tc)
			path := filepath.Join(lab.Dir, tc.Name+".sock")
			t.Run("Pattern", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
				defer cancel()
				m.measure(t, ctx, labScene(t, ctx, path))
			})
			if tc.Name == "x0vncserver" {
				t.Run("DefaultTLSVNC", func(t *testing.T) {
					if err := anontls.Check(); err != nil {
						t.Skip(anontls.UnavailableMessage(err))
					}
					ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
					defer cancel()
					checkTigerMixedTLS(t, ctx, labScene(t, ctx, path),
						filepath.Join(lab.Dir, "tlsvnc.sock"), filepath.Join(lab.Dir, "password"))
				})
			}
			if os.Getenv("FERRY_COMPAT_INPUT") == "1" {
				t.Run("Input", func(t *testing.T) { checkLabInput(t, m, path) })
			}
		})
	}
}

func labServer(t *testing.T, lab testpeer.CompatLab, tc testpeer.CompatTarget) matrixServer {
	t.Helper()
	version, err := os.ReadFile(filepath.Join(lab.Dir, tc.Name+".version"))
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{ViewOnly: true, User: tc.User, Password: lab.Password}
	if tc.CAFile != "" {
		opt.RequireTLS = true
		opt.TLS = matrixTLS(t, tc.CAFile)
	}
	if tc.RA2Key != [32]byte{} {
		opt.Auth = rfb.AuthRA2_256
		opt.VerifyRA2 = func(_ context.Context, id rfb.RA2Identity) error {
			if !id.FullEncryption() || id.Fingerprint != tc.RA2Key {
				return errors.New("unexpected RSA-AES server key or method")
			}
			return nil
		}
	}
	return matrixServer{name: tc.Name, addr: tc.Address, version: strings.TrimSpace(string(version)), wantAuth: tc.Auth, opt: opt}
}

func checkLabInput(t *testing.T, m matrixServer, path string) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	scene := labScene(t, ctx, path)
	m.opt.ViewOnly = false
	s := m.dial(t, ctx)
	desktop := matrixDesktop{session: s, scene: scene}
	desktop.next(t, 0, false) // Verify the lab pattern before any input.
	token := fmt.Sprintf("FerryVNC-%d-中文", time.Now().UnixNano())
	scene.Send([]byte("input " + token + "\n"))
	scene.Want([]byte("input\n"))
	s.Pointer(177, 165, 0)
	s.Pointer(177, 165, 1)
	s.Pointer(177, 165, 0)
	scene.Want([]byte("click\n"))
	s.Key('f', true)
	s.Key('f', false)
	scene.Want([]byte("key\n"))
	if err := s.SetClipboard(token); err != nil {
		t.Fatal(err)
	}
	if err := scene.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	scene.Want([]byte("copied\n"))
	timeout := time.After(5 * time.Second)
	for s.Clipboard() != "reply-"+token {
		select {
		case <-s.Done():
			t.Fatal(s.Err())
		case <-timeout:
			t.Fatal("no clipboard reply from lab")
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Log("click, key and two-way UTF-8 clipboard verified")
	checkLabResize(t, s, desktop, strings.HasPrefix(m.name, "wayvnc"))
}

func checkLabResize(t *testing.T, s *Session, desktop matrixDesktop, resizable bool) {
	original := image.Pt(s.Size())
	for _, size := range []image.Point{image.Pt(1024, 640), original} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := s.Resize(ctx, size)
		if err != nil {
			if resizable || ctx.Err() != nil || image.Pt(s.Size()) != original || size == original {
				t.Fatal(err)
			}
			// Krfb can deny resizing and Xvfb may have no matching mode.
			t.Logf("fixed desktop kept its original size: %v", err)
			break
		}
		// WayVNC can forward a request before announcing the actual mode.
		for image.Pt(s.Size()) != size {
			select {
			case <-s.LayoutChanges():
			case <-s.Done():
				t.Fatal(s.Err())
			case <-ctx.Done():
				t.Fatalf("desktop did not switch to %v", size)
			}
		}
		t.Logf("desktop now %v", size)
	}
	// Both rejection and restoration must leave the framebuffer usable.
	desktop.next(t, 0, true)
}

func labScene(t *testing.T, ctx context.Context, path string) testpeer.Peer {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	scene := testpeer.New(t, conn)
	scene.Want([]byte("ready\n"))
	return scene
}
