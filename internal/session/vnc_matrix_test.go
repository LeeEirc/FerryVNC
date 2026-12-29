package session

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

func TestTigerVNCMixedTLS(t *testing.T) {
	if os.Getenv("FERRY_MATRIX_TLS_PROBE") != "1" {
		t.Skip("requires the isolated TigerVNC container")
	}
	if runtime.GOOS != "linux" || os.Getenv("FERRY_MATRIX_SERVER") != "tigervnc" || os.Getenv("DISPLAY") != ":2" {
		t.Fatal("unexpected TigerVNC probe environment")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	checkTigerMixedTLS(t, ctx, matrixScene(t, ctx), "/home/ubuntu/tlsvnc.sock", "/home/ubuntu/client")
}

// Only confirm TLSVNC over the private Unix sockets of disposable TigerVNC
// displays. Never use this callback with configurable matrix addresses.
func checkTigerMixedTLS(t *testing.T, ctx context.Context, scene io.Writer, socket, passwordFile string) {
	t.Helper()
	const vncAuth, tlsVNC = 2, 258
	var confirmed rfb.Negotiation
	var diag rfb.Diagnostics
	s, err := Dial(ctx, socket, Options{
		ViewOnly: true, Auth: rfb.AuthAuto,
		Dial: func(ctx context.Context, _, path string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
		ConfirmUnverified: func(_ context.Context, n rfb.Negotiation) error {
			if !n.AnonymousTLS() || n.SecurityType != tlsVNC {
				return fmt.Errorf("expected TLSVNC, got %v", n)
			}
			confirmed = n
			return nil
		},
		SavedPassword: func(n rfb.Negotiation) (string, error) {
			if !n.AnonymousTLS() || n != confirmed {
				return "", fmt.Errorf("password requested without TLSVNC confirmation: %v", n)
			}
			b, err := os.ReadFile(passwordFile)
			return strings.TrimRight(string(b), "\r\n"), err
		},
		Report: func(d rfb.Diagnostics) { diag = d },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Negotiated() != confirmed || !s.TemporaryTrust() ||
		(!slices.Contains(diag.Offered, vncAuth) && !slices.Contains(diag.VeNCrypt, vncAuth)) {
		t.Fatalf("expected confirmed TLSVNC with VncAuth also offered: %+v", diag)
	}
	desktop := matrixDesktop{session: s, scene: scene}
	desktop.next(t, 0, false)
}

// TestVNCServerMatrix is opt-in. One invocation opens one shared, view-only
// session. Only the disposable Linux containers have a pattern source.
func TestVNCServerMatrix(t *testing.T) {
	addr, name := os.Getenv("FERRY_MATRIX_ADDR"), os.Getenv("FERRY_MATRIX_SERVER")
	if addr == "" {
		if name != "" || os.Getenv("FERRY_MATRIX_PASSWORD_FILE") != "" {
			t.Fatal("missing FERRY_MATRIX_ADDR")
		}
		t.Skip("no isolated VNC server configured (see docs/VNC-MATRIX.md)")
	}
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Port() == 0 {
		t.Fatal("FERRY_MATRIX_ADDR must be a numeric loopback IP:port")
	}
	if name == "" {
		name = "external"
	}
	opt := Options{ViewOnly: true, User: os.Getenv("FERRY_MATRIX_USER"), Auth: rfb.AuthMode(os.Getenv("FERRY_MATRIX_AUTH"))}
	opt.Web.Transport = os.Getenv("FERRY_MATRIX_TRANSPORT")
	opt.Web.Path = os.Getenv("FERRY_MATRIX_WEB_PATH")
	if path := os.Getenv("FERRY_MATRIX_CA_FILE"); path != "" {
		opt.TLS = matrixTLS(t, path)
		opt.RequireTLS = opt.Web.Transport == ""
	}
	if path := os.Getenv("FERRY_MATRIX_PASSWORD_FILE"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		opt.Password = strings.TrimRight(string(b), "\r\n")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var scene io.Writer
	if os.Getenv("FERRY_MATRIX_SCENE") == "1" {
		scene = matrixScene(t, ctx)
	}
	server := matrixServer{name: name, version: os.Getenv("FERRY_MATRIX_VERSION"), addr: addr, opt: opt}
	server.measure(t, ctx, scene)
}

func matrixTLS(t *testing.T, path string) *tls.Config {
	t.Helper()
	pem, err := os.ReadFile(path)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		t.Fatal("cannot load test CA")
	}
	return &tls.Config{RootCAs: roots}
}

type matrixServer struct {
	name, version, addr, wantAuth string
	opt                           Options
}

func (m matrixServer) dial(t *testing.T, ctx context.Context) *Session {
	t.Helper()
	s, err := Dial(ctx, m.addr, m.opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	n := s.Negotiated()
	if want := m.wantAuth; want != "" && n.Authentication() != want {
		t.Fatalf("negotiated %s, want %s", n.Authentication(), want)
	}
	if m.opt.Password != "" && !n.UsesPassword() {
		t.Fatal("server did not require the supplied test password")
	}
	return s
}

func (m matrixServer) measure(t *testing.T, ctx context.Context, scene io.Writer) {
	var err error
	count := 30
	if v := os.Getenv("FERRY_MATRIX_SAMPLES"); v != "" {
		if count, err = strconv.Atoi(v); err != nil || count < 1 || count > 1000 {
			t.Fatal("FERRY_MATRIX_SAMPLES must be between 1 and 1000")
		}
	}
	var limit time.Duration
	if v := os.Getenv("FERRY_MATRIX_MAX_P95"); v != "" {
		if limit, err = time.ParseDuration(v); err != nil || limit <= 0 {
			t.Fatal("FERRY_MATRIX_MAX_P95 must be a positive duration")
		}
	}
	mode := "refresh"
	if scene != nil {
		mode = "pattern"
	}
	start := time.Now()
	s := m.dial(t, ctx)
	handshake := time.Since(start)
	n := s.Negotiated()
	desktop := matrixDesktop{session: s, scene: scene}
	desktop.next(t, 0, false)
	first := time.Since(start)
	w, h := s.Size()
	hello := s.VideoStatus()
	initial, _ := hello.Encodings()
	if initial == "" || w <= 0 || h <= 0 {
		t.Fatal("invalid initial frame")
	}
	// Switch in place, force one complete refresh, then exercise normal
	// incremental requests / ContinuousUpdates without extra full requests.
	s.SetVideoPolicy(display.Smooth.Quality(), true)
	desktop.next(t, 0, true)

	warmup := time.Now()
	desktop.next(t, 1, scene == nil)
	firstChange := time.Since(warmup)
	desktop.total = UpdateCost{}
	rx, tx := s.Traffic()
	latencies := make([]time.Duration, count)
	start = time.Now()
	for i := 1; i <= count; i++ {
		tick := time.Now()
		desktop.next(t, i+1, scene == nil)
		latencies[i-1] = time.Since(tick)
	}
	elapsed := time.Since(start)
	after, total := s.VideoStatus(), desktop.total
	received, sent := s.Traffic()
	primary, others := after.Encodings()
	if total.Updates < uint64(count) || total.Bytes == 0 || primary == "" {
		t.Fatal("no decoded pixel traffic")
	}
	// Do not include these probes in the timed samples. Peers can legally
	// ignore a preference. An unreadable or missing frame still fails.
	step := count + 1
	probe := func(quality video.Quality) string {
		t.Helper()
		s.SetVideoPolicy(quality, false)
		desktop.next(t, step, true)
		// A JPEG repair or extra full update may have crossed the
		// SetEncodings change. UltraVNC can reply with the old codec
		// once, so sample a second refresh on static targets.
		if scene == nil {
			desktop.next(t, step, true)
		} else {
			step++
			desktop.next(t, step, false)
		}
		status := s.VideoStatus()
		actual, _ := status.Encodings()
		if actual == "" || status.Requested != quality {
			t.Fatalf("switch to %+v failed", quality)
		}
		return actual
	}

	codecs := []video.Codec{video.Tight, video.ZRLE, video.Zlib, video.Hextile}
	var jpeg map[video.Chroma]string
	if scene != nil {
		// Only the isolated moving texture reliably prompts JPEG encoding.
		jpeg = map[video.Chroma]string{video.Full: primary}
		jpeg[video.Half] = probe(video.Quality{Compression: 6, JPEG: 6, Fine: 75, Chroma: video.Half})
		jpeg[video.Quarter] = probe(display.DataSaver.Quality())
		codecs = append(codecs, video.Raw)
	}
	switches := make(map[string]string)
	for _, codec := range codecs {
		quality := display.HighDefinition.Quality()
		quality.Preferred = codec
		switches[codec.String()] = probe(quality)
	}

	var region map[string]string
	if scene != nil && m.name == "turbovnc" {
		region = map[string]string{"pull": desktop.monitor(t, step, false)}
		if after.SupportsContinuous {
			s.SetVideoPolicy(display.HighDefinition.Quality(), true)
			region["push"] = desktop.monitor(t, step+3, true)
		}
	}
	slices.Sort(latencies)
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	percentile := func(p int) time.Duration { return latencies[(count*p-1)/100] }
	result, err := json.Marshal(map[string]any{
		"server": m.name, "version": m.version, "platform": runtime.GOOS + "/" + runtime.GOARCH,
		"mode": mode, "samples": count, "region_probe": region, "width": w, "height": h,
		"banner": fmt.Sprintf("%d.%d", n.AdvertisedMajor, n.AdvertisedMinor),
		"rfb":    fmt.Sprintf("3.%d", n.Minor), "auth": n.Authentication(),
		"tight_security": n.Tight, "ultra": n.UltraVNC, "vencrypt": n.VeNCrypt,
		"handshake_ms": ms(handshake), "first_pixel_ms": ms(first), "first_change_ms": ms(firstChange),
		"initial_preference": hello.Preferred, "initial_encoding": initial, "encoding": primary,
		"other_encodings": others, "lossless_probes": switches, "jpeg_probes": jpeg,
		"jpeg_decoder": after.JPEGDecoder, "continuous": after.Continuous, "fence": after.SupportsFence,
		"duration_ms": ms(elapsed), "cycles_per_second": float64(count) / elapsed.Seconds(),
		"p50_ms": ms(percentile(50)), "p95_ms": ms(percentile(95)), "p99_ms": ms(percentile(99)),
		"pixel_updates": total.Updates, "pixel_bytes": total.Bytes, "receive_ms": ms(total.Receive), "decode_ms": ms(total.Decode),
		"rx_bytes": received - rx, "tx_bytes": sent - tx,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("VNC_MATRIX %s", result)
	if p95 := percentile(95); limit > 0 && p95 > limit {
		t.Fatalf("p95 %s exceeds %s", p95, limit)
	}
}

type matrixDesktop struct {
	session *Session
	scene   io.Writer
	total   UpdateCost
	region  image.Rectangle
	outside bool
}

// Check the two virtual outputs of the isolated TurboVNC server after
// timing. Switching back must repair the half that was not subscribed.
func (m *matrixDesktop) monitor(t *testing.T, step int, push bool) string {
	t.Helper()
	s := m.session
	screens := s.Screens()
	if len(screens) != 2 {
		t.Fatalf("expected two virtual outputs, got %v", screens)
	}
	m.region = image.Rect(640, 0, 1280, 720)
	s.SetVideoRegion(m.region)
	m.next(t, step, true)
	if info := s.VideoStatus(); info.Region != m.region || info.RegionFallback || info.Continuous != push {
		t.Fatalf("right monitor request failed: region %v, continuous %t", info.Region, info.Continuous)
	}
	// Flush any full-desktop incremental request still in flight.
	m.next(t, step+1, false)
	m.outside = false
	m.next(t, step+2, false)
	m.next(t, step+3, false)
	status := "right"
	if m.outside {
		status = "full"
	}
	m.region = image.Rectangle{}
	s.SetVideoRegion(m.region)
	m.next(t, step+3, true)
	if info := s.VideoStatus(); !info.Region.Empty() || info.RegionFallback || info.Continuous != push {
		t.Fatal("failed to restore all monitors")
	}
	return status
}

// Don't consume an earlier refresh, cursor or partial repaint as the
// response. RFB has no request IDs, so refresh-only servers must be idle.
func (m *matrixDesktop) next(t *testing.T, step int, refresh bool) {
	t.Helper()
	s := m.session
	var started uint64
	if refresh {
		s.TakeFrameUpdates()
		started = s.VideoStatus().Started
		if err := s.Refresh(); err != nil {
			t.Fatal(err)
		}
	} else if step > 0 {
		if _, err := fmt.Fprintln(m.scene, step); err != nil {
			t.Fatal(err)
		}
	}
	var covered uint16
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-s.Done():
			t.Fatalf("sample %d: %v", step, s.Err())
		case <-timer.C:
			t.Fatalf("sample %d: timeout waiting for pixels (refresh=%t coverage=%x)", step, refresh, covered)
		case <-s.Frames():
			dirty, cost := s.TakeFrameUpdates()
			if cost.Updates == 0 || len(dirty) == 0 || (refresh && s.VideoStatus().Updates <= started) {
				continue // cursor, resize and layout are not pixel updates
			}
			if !m.region.Empty() {
				for _, r := range dirty {
					if !r.In(m.region) {
						m.outside = true
					}
				}
			}
			m.total.Updates += cost.Updates
			m.total.Bytes += cost.Bytes
			m.total.Decode += cost.Decode
			m.total.Receive += cost.Receive
			if refresh {
				w, h := s.Size()
				area := m.region
				if area.Empty() {
					area = image.Rect(0, 0, w, h)
				}
				for _, r := range dirty {
					for i := range 9 {
						if image.Pt((i%3)*(area.Dx()-1)/2, (i/3)*(area.Dy()-1)/2).Add(area.Min).In(r) {
							covered |= 1 << i
						}
					}
				}
				if covered != (1<<9)-1 {
					continue
				}
			}
			if m.scene == nil || matrixPattern(s, step, m.region) {
				return
			}
		}
	}
}

// Only present inside the matrix container. No VNC input events, file
// transfers, clipboard writes or changes to a host desktop are needed.
func matrixScene(t *testing.T, ctx context.Context) io.Writer {
	t.Helper()
	cmd := exec.CommandContext(ctx, "python3", "/matrix/scene.py")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("pattern source did not start: %v", err)
	}
	return in
}

// Check separated markers to reject stale frames and partial repaints.
// Allow small JPEG rounding differences. The framebuffer is BGRX.
func matrixPattern(s *Session, step int, region image.Rectangle) bool {
	ok := false
	s.Frame(func(frame []byte, w, h int) {
		if w != 1280 || h != 720 || len(frame) != 4*w*h {
			return
		}
		matches := func(x, y int, want [3]int) bool {
			for c, v := range want {
				if d := int(frame[(y*w+x)*4+c]) - v; d < -12 || d > 12 {
					return false
				}
			}
			return true
		}
		marker := [][3]int{{196, 96, 32}, {32, 144, 224}}[step%2]
		for _, y := range []int{24, h - 24} {
			for _, x := range []int{24, w - 24} {
				if !region.Empty() && !image.Pt(x, y).In(region) {
					continue
				}
				if !matches(x, y, marker) {
					return
				}
			}
		}
		// Also check the moving texture away from the four solid markers.
		x := 320
		if !region.Empty() {
			x += 512 // The gradient repeats every 256 pixels.
		}
		// Use the mean of a complete JPEG block on the ramp. Chroma
		// subsampling can shift an individual edge pixel by more than 12.
		var sum [3]int
		for y := 240; y < 248; y++ {
			for dx := range 8 {
				for c := range sum {
					sum[c] += int(frame[4*(y*w+x+dx)+c])
				}
			}
		}
		want := [][3]int{{200, 165, 55}, {101, 206, 154}}[step%2]
		for c, v := range want {
			if d := sum[c] - 64*v; d < -12*64 || d > 12*64 {
				return
			}
		}
		ok = true
	})
	return ok
}
