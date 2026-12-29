package session

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

func TestKasmLogin(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "demo" || pass != "test" || r.URL.Path != "/websockify" || r.Header.Get("Origin") != "https://"+r.Host {
			t.Error("incorrect Kasm handshake")
		}
		http.Error(w, "private body", http.StatusUnauthorized)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	opt := Options{Web: webvnc.Endpoint{Transport: webvnc.KasmVNC}, TLS: &tls.Config{RootCAs: roots},
		PromptUsername: func(context.Context) (string, error) { return "demo", nil },
		PromptPassword: func(context.Context, error) (string, error) { return "test", nil },
	}
	_, err := Dial(t.Context(), server.Listener.Addr().String(), opt)
	if !errors.Is(err, rfb.ErrAuth) || !errors.Is(err, webvnc.ErrLogin) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	opt.AcceptTLSVNC = true
	if _, err := Dial(t.Context(), server.Listener.Addr().String(), opt); !errors.Is(err, rfb.ErrSecurity) {
		t.Fatal(err)
	}
}

func kasmLab(t *testing.T) *Session {
	t.Helper()
	return kasmLabDisplay(t, "127.0.0.1:18444", display.Preferences{})
}

func kasmLabDisplay(t *testing.T, address string, prefs display.Preferences) *Session {
	t.Helper()
	return webLabSession(t, address, webvnc.KasmVNC, prefs)
}

func webLabSession(t *testing.T, address, transport string, prefs display.Preferences) *Session {
	t.Helper()
	dir := os.Getenv("FERRY_WEB_LAB")
	if dir == "" || os.Getenv("FERRY_WEB_INTERACTIVE") != "1" {
		t.Skip("requires disposable webvnc lab with interactive testing enabled")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	opt := Options{Display: prefs, Password: strings.TrimSpace(string(read("password")))}
	if transport != "" {
		opt.Web = webvnc.Endpoint{Transport: transport, Path: "/websockify"}
	}
	if transport == webvnc.KasmVNC {
		opt.User = "ferry"
	}
	if transport == webvnc.KasmVNC || transport == "wss" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(read("lab-ca.pem")) {
			t.Fatal("missing test CA")
		}
		opt.TLS = &tls.Config{RootCAs: roots}
	}
	s, err := Dial(t.Context(), address, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	desktop := matrixDesktop{session: s}
	desktop.next(t, 0, false)
	if s.Negotiated().KasmVNC != (transport == webvnc.KasmVNC) || s.FilesAvailable() || s.Transport() != transport {
		t.Fatal("unexpected lab session capabilities")
	}
	return s
}

func TestKasmH264Lab(t *testing.T) {
	if os.Getenv("FERRY_WEB_H264") != "1" {
		t.Skip("requires a dedicated KasmVNC video lab")
	}
	if !h264.Available() {
		t.Fatal("FFmpeg shared libraries required")
	}
	prefs := display.Preferences{Quality: display.Smooth, MaxFPS: 30, Encoding: "h264"}
	s := kasmLabDisplay(t, "127.0.0.1:18445", prefs)
	desktop := matrixDesktop{session: s}
	testKasmEcho(t, s)
	testKasmResize(t, s)
	// Exercise inter-frame references, not just full-screen refreshes.
	before := s.VideoStatus()
	for i := range 24 {
		s.TakeFrameUpdates()
		key := uint32('a' + i)
		if i%12 == 11 {
			key = 0xff0d
		}
		s.Key(key, true)
		s.Key(key, false)
		desktop.next(t, 0, false)
		if primary, _ := s.VideoStatus().Encodings(); primary != "H.264" {
			t.Fatalf("unexpected codec on delta update %d: %s", i, primary)
		}
	}
	after := s.VideoStatus()
	t.Logf("typing: %d decoded updates, %d bytes", after.Updates-before.Updates, after.Bytes-before.Bytes)
	for i := range 4 {
		if i > 0 {
			desktop.next(t, 0, true)
		}
		status := s.VideoStatus()
		primary, others := status.Encodings()
		t.Logf("update %d: %s, other encodings %v, %d bytes total, %v decode", i, primary, others, status.Bytes, status.Decode)
		if primary != "H.264" || status.Preferred != "H.264" || status.Interval != time.Second/30 {
			t.Fatal("missing AVC video or wrong frame policy")
		}
	}
	for _, p := range []display.Preferences{{Quality: display.HighDefinition}, prefs} {
		s.SetVideoPolicy(p.InitialQuality(), false)
		desktop.next(t, 0, true)
		desktop.next(t, 0, true)
		primary, _ := s.VideoStatus().Encodings()
		if (primary == "H.264") != (p.Encoding == "h264") {
			t.Fatalf("codec transition to %q yielded %s", p.Encoding, primary)
		}
	}
}

// The dedicated lab runs xterm -e cat on a synthetic X display.
func TestKasmInputLab(t *testing.T) {
	s := kasmLab(t)
	testKasmEcho(t, s)
}

func testKasmEcho(t *testing.T, s *Session) {
	t.Helper()
	desktop := matrixDesktop{session: s}
	s.Pointer(177, 165, 0)
	desktop.next(t, 0, true)
	var before []byte
	s.Frame(func(p []byte, _, _ int) { before = bytes.Clone(p) })
	for _, key := range []uint32{'f', 'e', 'r', 'r', 'y', 0xff0d} {
		s.Key(key, true)
		s.Key(key, false)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("no keyboard echo")
		case <-s.Done():
			t.Fatal(s.Err())
		case <-s.Frames():
			changed := false
			s.Frame(func(p []byte, _, _ int) { changed = !bytes.Equal(p, before) })
			if changed {
				return
			}
		}
	}
}

func TestKasmResizeLab(t *testing.T) {
	s := kasmLab(t)
	testKasmResize(t, s)
}

func testKasmResize(t *testing.T, s *Session) {
	t.Helper()
	w, h := s.Size()
	start := image.Pt(w, h)
	desktop := matrixDesktop{session: s}
	t.Logf("desktop %v, layout %v", start, s.Screens())
	for _, size := range []image.Point{image.Pt(1088, 800), start} {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		err := s.Resize(ctx, size)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		desktop.next(t, 0, true)
		w, h = s.Size()
		if image.Pt(w, h) != size {
			t.Fatal("wrong resized desktop", w, h)
		}
	}
}

func TestKasmClipboardLab(t *testing.T) {
	if os.Getenv("FERRY_WEB_CLIP") != "1" {
		t.Skip("requires clipboard responder in the isolated lab")
	}
	s := kasmLab(t)
	if !s.UTF8Clipboard() {
		t.Fatal("no UTF-8 support")
	}
	if err := s.SetClipboard("FerryVNC 测试\n中文"); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(12 * time.Second)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timeout:
			t.Fatal("no test clipboard response")
		case <-s.Done():
			t.Fatal(s.Err())
		case <-tick.C:
			if s.Clipboard() == "回传 FerryVNC\n二" {
				return
			}
		}
	}
}

func TestKasmSharedLab(t *testing.T) {
	first := kasmLab(t)
	desktop := matrixDesktop{session: first}
	t.Run("second", func(t *testing.T) {
		kasmLab(t)
		desktop.next(t, 0, true)
	})
	desktop.next(t, 0, true)
}

// The optional pattern window is drawn by scripts/webvnc-lab/pattern.c.
func TestKasmColorsLab(t *testing.T) {
	if os.Getenv("FERRY_WEB_PATTERN") != "1" {
		t.Skip("requires the test pattern on the isolated desktop")
	}
	address := "127.0.0.1:18444"
	hd := display.Preferences{Quality: display.HighDefinition}
	policies := []display.Preferences{hd, {Quality: display.Smooth}, hd}
	if os.Getenv("FERRY_WEB_H264") == "1" {
		address = "127.0.0.1:18445"
		policies = []display.Preferences{{Encoding: "h264", MaxFPS: 30}}
	}
	s := kasmLabDisplay(t, address, policies[0])
	desktop := matrixDesktop{session: s}
	const width, height = 400, 336
	for _, prefs := range policies {
		s.SetVideoPolicy(prefs.InitialQuality(), false)
		// An update using the previous settings may already be in flight.
		desktop.next(t, 0, true)
		desktop.next(t, 0, true)
		primary, others := s.VideoStatus().Encodings()
		lossless := prefs == hd
		if prefs.Encoding == "h264" && primary != "H.264" ||
			lossless && primary != "Tight QOI" ||
			prefs.Quality == display.Smooth && primary != "Tight WebP" && !slices.Contains(others, "Tight WebP") {
			t.Fatalf("unexpected codecs for %v: %s, %v", prefs, primary, others)
		}
		var sum int
		s.Frame(func(p []byte, w, h int) {
			if w != 1024 || h != 768 {
				t.Fatalf("expected 1024x768 test desktop, got %dx%d", w, h)
			}
			for y := range height {
				for x := range width {
					dx, dy := x-width/2, y-height/2
					bgr := [3]int{(dx*dx + dy*dy) / 71 & 255, y * 255 / height, x * 255 / width}
					offset := ((h-height-16+y)*w + w - width - 16 + x) * 4
					for channel, want := range bgr {
						got := int(p[offset+channel])
						if lossless && got != want {
							t.Fatalf("QOI pixel (%d,%d), channel %d: got %d, want %d", x, y, channel, got, want)
						}
						sum += max(got-want, want-got)
					}
				}
			}
		})
		mean := float64(sum) / (width * height * 3)
		t.Logf("%s, other codecs %v, mean absolute channel error %.3f", primary, others, mean)
		if mean > 12 {
			t.Fatal("excessive color error on the lab pattern")
		}
	}
}
