package display

import (
	"image"
	"testing"
	"time"
)

func TestFixedQuality(t *testing.T) {
	for mode, want := range map[Mode]Quality{
		HighDefinition: {Compression: 6, JPEG: -1},
		Smooth:         {Compression: 2, JPEG: 8, Fine: 90, Chroma: "4:4:4"},
		DataSaver:      {Compression: 8, JPEG: 4, Fine: 55, Chroma: "4:2:0"},
	} {
		q := NewQualityController(mode)
		if got := mode.Quality(); got != want {
			t.Fatalf("mode %q: got %+v, want %+v", mode, got, want)
		}
		now := time.Unix(0, 0)
		for range 70 {
			now = now.Add(100 * time.Millisecond)
			s := QualitySample{Work: 70 * time.Millisecond, RTT: time.Second, Bytes: 1 << 20, Pixels: 100, DesktopPixels: 100}
			if q.Observe(now, s) != want {
				t.Fatalf("pressure changed fixed mode %q", mode)
			}
		}
		if q.Idle(now.Add(time.Minute)) != want {
			t.Fatalf("idle changed fixed mode %q", mode)
		}
	}
}

func TestAutomaticQuality(t *testing.T) {
	lossless := HighDefinition.Quality()
	if Auto.Quality() != lossless {
		t.Fatal("automatic mode must start lossless")
	}
	now := time.Unix(0, 0)
	q := NewQualityController(Auto)
	full := QualitySample{Pixels: 2_000_000, DesktopPixels: 2_000_000, Bytes: 30 << 10}
	slow := full
	slow.Work = 60 * time.Millisecond
	if q.Observe(now, slow) != lossless {
		t.Fatal("slow first frame enabled JPEG")
	}
	second := func(s QualitySample) Quality {
		var got Quality
		for range 10 {
			now = now.Add(100 * time.Millisecond)
			got = q.Observe(now, s)
		}
		return got
	}
	// A single slow second followed by a quiet one must clear the trend.
	if second(slow) != lossless || second(full) != lossless || second(slow) != lossless {
		t.Fatal("isolated load changed the lossless preference")
	}
	if second(slow) != Smooth.Quality() || second(slow) != Smooth.Quality() {
		t.Fatal("expected high-quality JPEG before a second downgrade")
	}
	reduced := second(slow)
	if reduced.JPEG >= Smooth.Quality().JPEG || reduced.JPEG <= DataSaver.Quality().JPEG ||
		reduced.Compression <= Smooth.Quality().Compression {
		t.Fatalf("expected a smaller payload under sustained pressure, got %+v", reduced)
	}
	for range 2 {
		if second(full) != reduced {
			t.Fatal("quality recovered too quickly")
		}
	}
	if second(full) != Smooth.Quality() {
		t.Fatal("expected stepwise recovery")
	}
	neutral := full
	neutral.Work = 15 * time.Millisecond
	for range 4 {
		if second(neutral) != Smooth.Quality() {
			t.Fatal("quality changed within hysteresis band")
		}
	}
	for range 3 {
		second(full)
	}
	if q.Idle(now) != lossless {
		t.Fatal("healthy connection did not recover lossless quality")
	}
}

func TestQualityMotionAndNetwork(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sample   QualitySample
		wantJPEG bool
	}{
		{"latency", QualitySample{RTT: 80 * time.Millisecond}, true},
		{"throughput", QualitySample{Bytes: 1 << 20}, true},
		{"proxy", QualitySample{Work: 25 * time.Millisecond}, true},
		{"fast", QualitySample{RTT: 5 * time.Millisecond, Work: 2 * time.Millisecond, Bytes: 64 << 10}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := NewQualityController(Auto)
			now := time.Unix(0, 0)
			s := tc.sample
			s.DesktopPixels, s.Pixels = 1_000_000, 500_000
			for range 21 {
				q.Observe(now, s)
				now = now.Add(100 * time.Millisecond)
			}
			if got := q.Idle(now); (got.JPEG >= 0) != tc.wantJPEG {
				t.Fatalf("unexpected response to motion: %+v", got)
			}
			// Text and occasional full refreshes take priority even on a
			// busy connection with unrelated incoming file traffic.
			s.Bytes, s.RTT = 8<<20, time.Second
			for i := range 40 {
				s.Pixels = 100
				if i%10 == 0 {
					s.Pixels = s.DesktopPixels
				}
				q.Observe(now, s)
				now = now.Add(100 * time.Millisecond)
			}
			if q.Idle(now) != Auto.Quality() {
				t.Fatal("small changes should remain lossless despite other traffic")
			}
		})
	}
}

func TestQualityIdle(t *testing.T) {
	q := NewQualityController(Auto)
	now := time.Unix(0, 0)
	s := QualitySample{Pixels: 100, DesktopPixels: 100, RTT: time.Second}
	q.Observe(now, s)
	for range 2 {
		for range 20 {
			now = now.Add(100 * time.Millisecond)
			q.Observe(now, s)
		}
		if q.Idle(now.Add(QualityIdle-time.Nanosecond)).JPEG < 0 {
			t.Fatal("early idle timer interrupted motion")
		}
		now = now.Add(QualityIdle)
		if q.Idle(now) != Auto.Quality() || q.Observe(now, s) != Auto.Quality() {
			t.Fatal("idle did not reset quality and history")
		}
	}
	for range 12 {
		now = now.Add(500 * time.Millisecond)
		if q.Observe(now, s) != Auto.Quality() {
			t.Fatal("sparse updates enabled JPEG")
		}
	}
}

func TestViewportMotion(t *testing.T) {
	size := image.Pt(7680, 2160)
	view := Viewport{Width: 1280, Height: 720, Region: image.Rect(3840, 0, 7680, 2160)}
	a := image.Rect(3840, 0, 4800, 540)
	b := image.Rect(6720, 1620, 7680, 2160)
	off := image.Rect(0, 0, 3840, 2160)
	duplicates := []image.Rectangle{a, b, off}
	for range 100 {
		duplicates = append(duplicates, a)
	}
	if pixels, area := view.Motion(size, duplicates); pixels != 2*960*540 || area != 3840*2160 {
		t.Fatalf("overlap or hidden monitor counted: %d / %d", pixels, area)
	}
	view.Original = true
	view.ScrollX = 2560
	view.ScrollY = 1440
	if pixels, area := view.Motion(size, []image.Rectangle{a, off}); pixels != 0 || area != 1280*720 {
		t.Fatalf("offscreen damage: %d / %d", pixels, area)
	}
	if pixels, _ := view.Motion(size, []image.Rectangle{b}); pixels != 960*540 {
		t.Fatal("lost visible motion", pixels)
	}
}

func TestLocalMotionQuality(t *testing.T) {
	for _, tc := range []struct {
		name         string
		area         int
		step, work   time.Duration
		behind, jpeg bool
	}{
		{"720p on 4K", 1280 * 720, 50 * time.Millisecond, 25 * time.Millisecond, false, true},
		{"slow wire", 1280 * 720, 500 * time.Millisecond, 300 * time.Millisecond, false, true},
		{"sparse", 1280 * 720, 500 * time.Millisecond, 2 * time.Millisecond, false, false},
		{"reader backlog", 800 * 600, 50 * time.Millisecond, 10 * time.Millisecond, true, true},
		{"UI delay", 800 * 600, 50 * time.Millisecond, 2 * time.Millisecond, false, false},
		{"caret", 160 * 20, 50 * time.Millisecond, 30 * time.Millisecond, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := NewQualityController(Auto)
			s := QualitySample{Pixels: tc.area, DesktopPixels: 3840 * 2160, Work: tc.work, Behind: tc.behind, Bytes: 150 << 10}
			var got Quality
			for d := time.Duration(0); d <= 2*time.Second; d += tc.step {
				got = q.Observe(time.Unix(0, int64(d)), s)
			}
			if (got.JPEG >= 0) != tc.jpeg {
				t.Fatalf("got %+v, expected JPEG %t", got, tc.jpeg)
			}
		})
	}
}
