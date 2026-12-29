package display

import (
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

func TestPreferenceValidation(t *testing.T) {
	for _, p := range []Preferences{{}, {Quality: DataSaver, MaxFPS: 1, Encoding: "zrle"}, {Quality: Smooth, MaxFPS: 60, Encoding: "tight"}, {Quality: HighDefinition, Encoding: "raw"}} {
		if err := p.Validate(); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
	for _, p := range []Preferences{{Quality: "other"}, {Encoding: "other"}, {MaxFPS: -1}, {MaxFPS: 61}} {
		if p.Validate() == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if ParseFPS("") != 0 || ParseFPS("60") != 60 {
		t.Fatal("frame rate input")
	}
	for _, input := range []string{" 1", "0", "-1", "+20", "01", "3.5", "60 FPS"} {
		if ParseFPS(input) >= 0 {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestPreferenceAdaptiveCeiling(t *testing.T) {
	for _, limit := range []int{1, 12, 15, 16, 24, 37, 59, 60} {
		p := Preferences{MaxFPS: limit}
		r := p.FrameRate()
		if r.fps != limit || p.AllowPush(r.Interval()) != (limit == 60) {
			t.Fatalf("wrong initial policy for %d FPS", limit)
		}
		now := time.Unix(0, 0)
		for i := 0; i < 201; i++ {
			work := time.Millisecond
			if i <= 60 {
				work = time.Second
			}
			r.Observe(now, work, 0, false)
			if r.fps > limit || r.fps < min(15, limit) {
				t.Fatalf("cap %d escaped at %d FPS", limit, r.fps)
			}
			if i == 60 && r.fps != min(15, limit) {
				t.Fatalf("cap %d: did not back off under load", limit)
			}
			now = now.Add(time.Second / 10)
		}
		if r.fps != limit {
			t.Errorf("cap %d only recovered to %d", limit, r.fps)
		}
	}
	if !(Preferences{}).AllowPush(time.Second/30) || (Preferences{}).AllowPush(time.Second/10) {
		t.Fatal("uncapped active and inactive policy changed")
	}
}

func TestPreferenceQualityAndIdle(t *testing.T) {
	for name, codec := range map[string]video.Codec{"raw": video.Raw, "zrle": video.ZRLE, "tight": video.Tight, "h264": video.H264} {
		p := Preferences{Encoding: name}
		q := p.Controller()
		want := Auto.Quality()
		want.Preferred = codec
		if p.InitialQuality() != want {
			t.Errorf("wrong initial quality for %s", name)
		}
		now := time.Unix(0, 0)
		var got Quality
		for range 51 {
			got = q.Observe(now, QualitySample{Pixels: 500000, DesktopPixels: 500000, Work: 55 * time.Millisecond, Bytes: 1 << 20})
			if got.Preferred != codec {
				t.Errorf("automatic controller replaced %s", name)
			}
			now = now.Add(time.Second / 10)
		}
		if got.JPEG < 0 || q.Idle(now.Add(QualityIdle)) != want {
			t.Errorf("quality adaptation or idle reset broken for %s", name)
		}
	}
}
