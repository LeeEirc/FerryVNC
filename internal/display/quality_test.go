package display

import (
	"testing"
	"time"
)

func TestFixedQuality(t *testing.T) {
	for mode, want := range map[Mode]Quality{
		HighDefinition: {Compression: 6, JPEG: -1},
		Smooth:         {Compression: 2, JPEG: 8},
		DataSaver:      {Compression: 8, JPEG: 4},
	} {
		q := NewQualityController(mode)
		if got := mode.Quality(); got != want {
			t.Fatalf("mode %d: got %+v, want %+v", mode, got, want)
		}
		now := time.Unix(0, 0)
		for range 70 {
			now = now.Add(100 * time.Millisecond)
			s := QualitySample{Work: 70 * time.Millisecond, RTT: time.Second, Bytes: 1 << 20, Pixels: 100, DesktopPixels: 100}
			if q.Observe(now, s) != want {
				t.Fatalf("pressure changed fixed mode %d", mode)
			}
		}
		if q.Idle(now.Add(time.Minute)) != want {
			t.Fatalf("idle changed fixed mode %d", mode)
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
