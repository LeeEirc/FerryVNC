package session

import (
	"os"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

// Run with -tags no_h264 against video-capable servers. A saved video
// preference must still allow a first frame on a client without FFmpeg.
func TestVideoDecoderUnavailableLab(t *testing.T) {
	if os.Getenv("FERRY_WEB_LAB") == "" || h264.Available() {
		t.Skip("requires a video lab and a client without H.264")
	}
	for _, tc := range []struct{ flag, transport, port string }{
		{"FERRY_WEB_RFB_H264", "wss", "18448"}, {"FERRY_WEB_H264", webvnc.KasmVNC, "18445"},
	} {
		t.Run(tc.transport, func(t *testing.T) {
			if os.Getenv(tc.flag) != "1" {
				t.Skip("video lab not selected")
			}
			prefs := display.Preferences{Encoding: "h264", MaxFPS: 24}
			s := webLabSession(t, "127.0.0.1:"+tc.port, tc.transport, prefs)
			status := s.VideoStatus()
			primary, _ := status.Encodings()
			t.Logf("requested H.264 without decoder, received %s", primary)
			if status.Preferred == "H.264" || primary == "" || primary == "H.264" || status.Interval != time.Second/24 {
				t.Fatal("expected a non-video first frame and the configured FPS cap")
			}
		})
	}
}

// The upstream LibVNCServer zippy example paints horizontal RGB bars
// on 'p' and clears them on 'b'. Use only the disposable test desktop.
func TestOpenH264Lab(t *testing.T) {
	if os.Getenv("FERRY_WEB_RFB_H264") != "1" {
		t.Skip("requires the dedicated Open H.264 lab")
	}
	if !h264.Available() {
		t.Fatal("FFmpeg shared libraries required")
	}
	for _, tc := range []struct{ name, transport, port string }{
		{"tcp", "", "18446"}, {"ws", "ws", "18447"}, {"wss", "wss", "18448"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefs := display.Preferences{Quality: display.Smooth, MaxFPS: 24, Encoding: "h264"}
			s := webLabSession(t, "127.0.0.1:"+tc.port, tc.transport, prefs)
			desktop := matrixDesktop{session: s}
			first := s.VideoStatus()
			if primary, _ := first.Encodings(); primary != "H.264" || first.Interval != time.Second/24 {
				t.Fatalf("got %s at interval %v", primary, first.Interval)
			}
			for i := range 12 {
				key := uint32("pb"[i%2])
				s.Key(key, true)
				s.Key(key, false)
				desktop.next(t, 0, false)
				if primary, _ := s.VideoStatus().Encodings(); primary != "H.264" {
					t.Fatalf("unexpected encoder on frame %d: %s", i, primary)
				}
				s.Frame(func(pix []byte, w, h int) {
					if w != 1280 || h != 720 {
						t.Fatalf("unexpected lab size %dx%d", w, h)
					}
					for band := range 3 {
						off := 4 * ((h*(2*band+1)/6)*w + w/4)
						for channel, value := range pix[off : off+3] {
							on := key == 'p' && channel == 2-band
							if on && value < 230 || !on && value > 25 {
								t.Fatalf("frame %d band %d BGR %v", i, band, pix[off:off+3])
							}
						}
					}
				})
			}
			last := s.VideoStatus()
			t.Logf("%d H.264 updates, %d bytes after first frame", last.Updates-first.Updates, last.Bytes-first.Bytes)
			for _, encoding := range []string{"zrle", "h264"} {
				prefs.Encoding = encoding
				s.SetVideoPolicy(prefs.InitialQuality(), false)
				desktop.next(t, 0, true)
				desktop.next(t, 0, true)
				status := s.VideoStatus()
				if primary, _ := status.Encodings(); primary != status.Preferred {
					t.Fatalf("after switching to %s, got %s", encoding, primary)
				}
			}
		})
	}
}
