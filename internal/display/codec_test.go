package display

import (
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

func TestMeasuredEncoding(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name                 string
		used, want           video.Codec
		receive, decode, rtt time.Duration
		bytes                uint64
	}{
		{"weak compression on fast LAN", video.Tight, video.Raw, 2 * ms, 10 * ms, 3 * ms, 3700000},
		{"unknown RTT", video.Tight, video.Default, 2 * ms, 10 * ms, 0, 3700000},
		{"good compression", video.Tight, video.Default, 2 * ms, 10 * ms, 3 * ms, 100000},
		{"limited throughput", video.Tight, video.Default, 8 * ms, 10 * ms, 3 * ms, 3700000},
		{"ZRLE decode", video.ZRLE, video.Tight, 1 * ms, 13 * ms, 3 * ms, 100000},
		{"Zlib decode", video.Zlib, video.Tight, 1 * ms, 13 * ms, 3 * ms, 100000},
		{"network bound raw", video.Raw, video.ZRLE, 25 * ms, 1 * ms, 15 * ms, 4000000},
		{"network bound Hextile", video.Hextile, video.ZRLE, 25 * ms, 1 * ms, 15 * ms, 2000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(0, 0)
			q := NewQualityController(Auto)
			s := QualitySample{Pixels: 1e6, DesktopPixels: 1e6, Bytes: tc.bytes, Updates: 1,
				Work: tc.receive + tc.decode, Receive: tc.receive, Decode: tc.decode, RTT: tc.rtt}
			s.Areas[tc.used] = 1e6
			q.Observe(now, s)
			second := func() (out Quality) {
				for range 10 {
					now = now.Add(time.Second / 10)
					out = q.Observe(now, s)
				}
				return
			}
			if out := second(); out.Preferred != video.Default || out.JPEG >= 0 {
				t.Fatalf("switched after one window: %+v", out)
			}
			out := second()
			if out.Preferred != tc.want {
				t.Fatalf("got %+v, want %s", out, tc.want)
			}
			if tc.want == video.Default {
				return
			}
			if out.JPEG >= 0 {
				t.Fatal("lossless trial also requested JPEG")
			}
			// Ignored preferences must back off. Restore the controller
			// afterwards and simulate a successful switch on the same data.
			saved := q
			for _, want := range []video.Codec{tc.want, video.Default, video.Default, video.Default} {
				if second().Preferred != want {
					t.Fatal("failed trial didn't cool down")
				}
			}
			q = saved
			now = q.last
			s.Areas = video.Areas{}
			s.Areas[tc.want] = 1e6
			if second().Preferred != tc.want || second().Preferred != video.Default {
				t.Fatal("kept an equally expensive codec")
			}
			q = saved
			now = q.last
			s.Receive, s.Decode, s.Work = ms, ms, 2*ms
			for range 4 {
				if second().Preferred != tc.want {
					t.Fatal("dropped a beneficial switch")
				}
			}
			if q.Idle(now.Add(QualityIdle)) != Auto.Quality() {
				t.Fatal("idle did not restore defaults")
			}
		})
	}
}
