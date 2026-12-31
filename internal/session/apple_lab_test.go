package session_test

import (
	"context"
	"errors"
	"image"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/apple/sound"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Only the isolated peer from scripts/apple-lab may receive synthetic input.
func TestAppleScreenSharingLab(t *testing.T) {
	addr := os.Getenv("FERRY_LAB_ADDR")
	if addr == "" {
		t.Skip("requires scripts/apple-lab")
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsLoopback() {
		t.Fatal("expected a loopback peer")
	}
	p := app.Profile{Host: ap.Addr().String(), Port: strconv.Itoa(int(ap.Port())), User: "viewer", AppleHighPerformance: true}
	mode := os.Getenv("FERRY_LAB_MODE")
	if mode == "dual" {
		p.AppleDisplays = 2
	}
	addr, opt, err := p.Connection(os.Getenv("FERRY_LAB_PASSWORD"), "")
	if err != nil {
		t.Fatal(err)
	}
	var lookups []uint32
	if mode == "timeout" {
		// Ensure the saved SRP password isn't reused as a Type 30 credential.
		opt.Password = ""
		opt.SavedPassword = func(n rfb.Negotiation) (string, error) {
			lookups = append(lookups, n.SecurityType)
			if n.AppleHighPerformance() {
				return os.Getenv("FERRY_LAB_PASSWORD"), nil
			}
			return "legacy-test-only", nil
		}
	}
	var reports []rfb.Diagnostics
	opt.Report = func(d rfb.Diagnostics) {
		t.Log(d.Stage, d.Failure, d.Negotiated.Authentication())
		reports = append(reports, d)
	}
	limit, frames := 12*time.Second, uint64(45)
	if strings.HasPrefix(mode, "resize") {
		limit = 22 * time.Second // includes two logins and the reconnect delay
	}
	if mode == "impaired" {
		limit, frames = 24*time.Second, 315
	}
	if mode == "motion" {
		frames = 120
	}
	if os.Getenv("FERRY_LAB_LONG") == "1" && mode == "audio" {
		limit, frames = 55*time.Second, 1100
	}
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	started := time.Now()
	s, err := app.Dial(ctx, addr, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n := s.Negotiated()
	if mode == "timeout" {
		elapsed := time.Since(started)
		if len(lookups) != 2 || lookups[0] != 36 || lookups[1] != 30 {
			t.Fatalf("credential scopes %v", lookups)
		}
		if len(reports) != 2 || !reports[0].Negotiated.AppleHighPerformance() || reports[0].Failure == "" ||
			n.Minor != 8 || n.SecurityType != 30 || !s.VideoStatus().AppleFallback || elapsed < 4*time.Second || elapsed > 10*time.Second {
			t.Fatalf("unexpected fallback after %v: %+v", elapsed, reports)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-s.Done():
			t.Fatal(s.Err())
		case <-s.Frames():
			s.Frame(func(b []byte, w, h int) {
				if w != 1 || h != 1 || b[0] != 12 || b[1] != 34 || b[2] != 56 {
					t.Fatal("wrong fallback pixel")
				}
			})
		}
		t.Logf("verified standard RFB 3.8 type 30 pixel after %s", elapsed)
		return
	}
	if !n.AppleHighPerformance() || !n.EncryptsDesktop() || s.VideoStatus().AppleFallback || n.SecurityType != 36 {
		t.Fatal(n)
	}
	if strings.HasPrefix(mode, "resize") {
		if mode == "resize" && sound.Available() && !s.VideoStatus().Media.AudioNegotiated {
			t.Fatal("missing initial audio track")
		}
		s.Frame(func(b []byte, w, h int) {
			if w != 128 || h != 64 || len(b) != 4*w*h || b[2] < 230 {
				t.Fatal("expected the initial red picture")
			}
		})
	}
	trigger := time.Now()
	s.Key('t', true)
	s.Key('t', false)
	if mode == "dual" {
		s.Pointer(192, 32, 0)
	} else {
		s.Pointer(11, 12, 0)
	}
	if mode != "loss" { // Recovery must be driven entirely by automatic feedback.
		if err := s.Refresh(); err != nil {
			t.Fatal(err)
		}
	}
	switch mode {
	case "clipboard":
		caps := s.ClipboardCapabilities()
		if !caps.Send || !caps.Receive || !caps.Auto || !caps.Pull || !s.UTF8Clipboard() {
			t.Fatalf("clipboard capabilities %+v", caps)
		}
		if err := s.SetClipboard("本地🌊"); err != nil {
			t.Fatal(err)
		}
		if got, err := s.FetchClipboard(ctx); err != nil || got != "远端回复🌊" {
			t.Fatalf("manual clipboard returned %q, %v", got, err)
		}
		if err := s.SetClipboardMonitoring(true); err != nil {
			t.Fatal(err)
		}
		for {
			if got, _ := s.ClipboardSnapshot(); got == "自动更新🌊" {
				break
			}
			select {
			case <-s.Done():
				t.Fatal(s.Err())
			case <-ctx.Done():
				t.Fatal("automatic clipboard update timed out")
			case <-time.After(10 * time.Millisecond):
			}
		}
		if err := s.SetClipboardMonitoring(false); err != nil {
			t.Fatal(err)
		}
		if got, err := s.FetchClipboard(ctx); err != nil || got != "远端回复🌊" {
			t.Fatalf("manual clipboard after unsubscribe returned %q, %v", got, err)
		}
		t.Log("verified Unicode send, pull, change notification and unsubscribe")
	case "resize-timeout", "resize-no-frame":
		select {
		case <-ctx.Done():
			t.Fatal("media renegotiation did not time out")
		case <-s.Done():
		}
		elapsed := time.Since(trigger)
		retry := app.Retry(0).AfterDisconnect(s.Err(), elapsed)
		if !errors.Is(s.Err(), context.DeadlineExceeded) || retry != 1 || elapsed < 4*time.Second || elapsed > 10*time.Second || len(reports) != 1 {
			t.Fatalf("unexpected disconnect after %v: %v (%d, %d)", elapsed, s.Err(), retry, len(reports))
		}
		requests := s.VideoStatus().Media.Network.VideoKeyframes
		if mode == "resize-no-frame" && requests < 3 {
			t.Fatalf("only %d keyframe requests", requests)
		}
		if _, ok := p.ReconnectOptions(s, opt); ok {
			t.Fatal("reconnect without opt-in")
		}
		p.AutoReconnect = true
		next, ok := p.ReconnectOptions(s, opt)
		if !ok {
			t.Fatal("cannot reconnect")
		}
		if err := retry.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		recovered, err := app.Dial(ctx, addr, next, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer recovered.Close()
		if !recovered.Negotiated().AppleHighPerformance() || recovered.VideoStatus().AppleFallback {
			t.Fatal("lost high performance on reconnect")
		}
		recovered.Frame(func(b []byte, w, h int) {
			if w != 128 || h != 64 || len(b) != 4*w*h || b[2] < 230 {
				t.Fatal("missing picture on reconnect")
			}
		})
		t.Logf("%s after %v, %d keyframe requests, reconnected with encrypted HEVC", s.Err(), elapsed, requests)
		return
	case "resize":
		for {
			select {
			case <-s.Done():
				t.Fatal(s.Err())
			case <-ctx.Done():
				t.Fatal("no resized picture")
			case <-s.Frames():
				s.TakeFrameUpdates()
			}
			if w, h := s.Size(); w == 96 && h == 64 {
				break
			}
		}
		s.Frame(func(b []byte, w, h int) {
			if len(b) != 4*w*h || b[0] < 230 || b[2] > 20 {
				t.Fatal("expected blue resized picture")
			}
		})
		// A quiet desktop after a successful resize has no media deadline.
		if s.VideoStatus().Media.AudioNegotiated {
			t.Fatal("stale audio track after resize")
		}
		select {
		case <-s.Done():
			t.Fatal(s.Err())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5500 * time.Millisecond):
		}
		t.Log("verified 128x64 red to 96x64 blue, idle desktop remains connected")
		return
	}
	var degraded, locked, switched, restored bool
	var peak time.Duration
	var red, blue int
	var first time.Time
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-s.Done():
			t.Fatal(s.Err())
		case <-s.Frames():
			s.TakeFrameUpdates()
			st := s.VideoStatus()
			if mode == "impaired" {
				n := st.Media.Network
				peak = max(peak, n.RepairWindow)
				locked = locked || st.Media.Sync.SenderClock
				if n.Degraded && !degraded {
					degraded = true
					t.Logf("degraded at %d updates, window=%v", st.Updates, n.RepairWindow)
				}
				if !switched && st.Updates >= 35 {
					s.SetPlayback(video.Playback{Muted: true, Attenuation: 50, SoftwareOnly: true})
					switched = true
				}
				if !restored && st.Updates >= 90 {
					if st.VideoDecoder != "FFmpeg" || !st.Media.Playback.Muted || st.Media.Playback.Volume() != 50 {
						t.Fatal("session preferences did not apply", st.Media, st.VideoDecoder)
					}
					s.SetPlayback(video.Playback{})
					restored = true
				}
				if st.Updates >= frames {
					t.Logf("network=%+v peak=%v senderClock=%t lateAudio=%d", n, peak, locked, st.Media.AudioDropped)
					if !degraded || n.Degraded || n.VideoLost < 6 || n.VideoNACKs < 6 || n.VideoRecovered == 0 || n.VideoLate == 0 || n.RepairWindow >= peak || !restored || st.Media.Playback != (video.Playback{}) {
						t.Fatal("missing loss recovery or preference reset")
					}
					if sound.Available() && !locked {
						t.Fatal("no shared sender clock")
					}
				}
			}
			if mode == "motion" {
				if first.IsZero() {
					first = time.Now()
				}
				s.Frame(func(b []byte, w, h int) {
					if w != 1920 || h != 1080 {
						t.Fatalf("expected Full HD, got %dx%d", w, h)
					}
					i := 4 * ((h/2)*w + w/2)
					switch {
					case b[i+2] > 210 && b[i] < 40:
						red++
					case b[i] > 210 && b[i+2] < 40:
						blue++
					default:
						t.Fatalf("unexpected centre pixel %v", b[i:i+3])
					}
				})
			}
			if st.Updates < frames {
				continue
			}
			if mode == "loss" {
				// The sender ignores the first request after the gap. By now
				// another report interval has elapsed since recovery.
				n := st.Media.Network
				if n.VideoLost != 1 || n.VideoNACKs != 1 || n.VideoKeyframes != 3 {
					t.Fatalf("expected startup, loss and retry requests, then silence: %+v", n)
				}
				t.Logf("automatic recovery after a lost P picture and ignored request: %+v", n)
			}
			codec, _ := st.Encodings()
			if codec != "HEVC" || st.Preferred != "HEVC" {
				t.Fatal(codec)
			}
			// An idle PulseAudio sink can take about two seconds to start
			// consuming. Count successful device submissions, not queue input.
			if (mode == "audio" || mode == "dual") && sound.Available() && os.Getenv("FERRY_TEST_NO_AUDIO_DEVICE") != "1" &&
				st.AudioPackets < frames/2 && time.Since(started) < 4*time.Second {
				continue
			}
			t.Logf("decoder=%s audioUnavailable=%t", st.VideoDecoder, st.AudioUnavailable)
			if want := os.Getenv("FERRY_LAB_DECODER"); want != "" && st.VideoDecoder != want {
				t.Fatalf("decoder %s, want %s", st.VideoDecoder, want)
			}
			audio := sound.Available() && (mode == "audio" || mode == "motion" || mode == "dual" || mode == "impaired")
			if audio && os.Getenv("FERRY_TEST_NO_AUDIO_DEVICE") == "1" {
				if !st.AudioUnavailable {
					t.Fatal("missing output device not reported")
				}
				audio = false
			}
			if audio && st.AudioUnavailable {
				t.Fatal("audio output failed")
			}
			if (audio && st.AudioPackets < frames/2) || (!audio && st.AudioPackets != 0) {
				t.Fatalf("expected audio %t, received %d", audio, st.AudioPackets)
			}
			if mode == "motion" {
				if red < 20 || blue < 20 {
					t.Fatalf("too few colour changes, red=%d blue=%d", red, blue)
				}
				t.Logf("1080p HEVC frames=%d red=%d blue=%d audio=%d elapsed since first=%s", st.Updates, red, blue, st.AudioPackets, time.Since(first))
				return
			}
			if mode == "dual" {
				screens := s.Screens()
				if len(screens) != 2 || screens[0].ID != 1 || screens[1].ID != 2 || screens[0].Rect != image.Rect(0, 0, 128, 64) || screens[1].Rect != image.Rect(128, 0, 256, 64) {
					t.Fatalf("unexpected dual layout: %+v", screens)
				}
				s.Frame(func(b []byte, w, h int) {
					if w != 256 || h != 64 {
						t.Fatalf("dual desktop %dx%d", w, h)
					}
					for y := range h {
						for x := range w {
							i := 4 * (y*w + x)
							red, blue := b[i+2], b[i]
							if x >= 128 {
								red, blue = blue, red
							}
							if red < 230 || b[i+1] > 25 || blue > 25 {
								t.Fatalf("unexpected colour %d,%d: %v", x, y, b[i:i+3])
							}
						}
					}
				})
				t.Logf("verified HEVC left red, right blue on %v; frames=%d audio=%d", screens, st.Updates, st.AudioPackets)
				return
			}
			s.Frame(func(b []byte, w, h int) {
				if w != 128 || h != 64 || len(b) != 4*w*h {
					t.Fatalf("bad dimensions %dx%d", w, h)
				}
				for i := 0; i < len(b); i += 4 {
					if b[i] > 15 || b[i+1] > 15 || b[i+2] < 240 {
						t.Fatalf("BGR at %d: %v", i, b[i:i+3])
					}
				}
			})
			t.Logf("%s %s frames=%d audio=%d verified red pixels=%d", time.Since(started), codec, st.Updates, st.AudioPackets, 128*64)
			return
		}
	}
}
