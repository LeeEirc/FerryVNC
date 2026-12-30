package display

import (
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

func motionSample(codec video.Codec) QualitySample {
	s := QualitySample{
		CanH264: true, Pixels: 500_000, DesktopPixels: 1_000_000,
		Updates: 1, Bytes: 100_000, Receive: 5 * time.Millisecond, Decode: 2 * time.Millisecond,
	}
	s.Areas[codec] = uint64(s.Pixels)
	return s
}

func motionSecond(q *QualityController, now *time.Time, sample QualitySample, frames int) (out Quality) {
	sample.Work = (sample.Receive + sample.Decode) / time.Duration(sample.Updates)
	for range frames {
		*now = now.Add(time.Second / time.Duration(frames))
		out = q.Observe(*now, sample)
	}
	return out
}

func TestAutoVideoMotion(t *testing.T) {
	q := NewQualityController(Auto)
	now := time.Unix(1, 0)
	lossless := Auto.Quality()
	motion := motionSample(video.Tight)
	small := motion
	small.Pixels = 100
	videoFrame := motionSample(video.H264)
	videoFrame.Bytes /= 5
	if q.Observe(now, motion) != lossless || motionSecond(&q, &now, motion, 10) != lossless ||
		motionSecond(&q, &now, small, 10) != lossless || motionSecond(&q, &now, motion, 10) != lossless {
		t.Fatal("startup, a single burst or a caret enabled video")
	}
	want := Preferences{Encoding: "h264"}.InitialQuality()
	if got := motionSecond(&q, &now, motion, 10); got != want {
		t.Fatal("sustained motion did not request video", got)
	}
	// One in-flight Tight window, useful video, then another delayed
	// image window should not be interpreted as two consecutive misses.
	for _, sample := range []QualitySample{motion, videoFrame, motion, videoFrame, videoFrame} {
		if got := motionSecond(&q, &now, sample, 10); got != want {
			t.Fatal("dropped video during motion", got)
		}
	}
	backup := q
	if motionSecond(&q, &now, small, 10) != lossless {
		t.Fatal("typing kept video active")
	}
	if backup.Idle(backup.last.Add(QualityIdle-time.Nanosecond)) != want ||
		backup.Idle(backup.last.Add(QualityIdle)) != lossless {
		t.Fatal("idle did not end the trial at the expected time")
	}
}

func TestAutoVideoEligibility(t *testing.T) {
	motion := motionSample(video.Tight)
	for _, p := range []Preferences{
		{Encoding: "tight"}, {Encoding: "zrle"}, {Encoding: "raw"}, {Encoding: "h264"},
		{Quality: Smooth}, {Quality: DataSaver}, {Quality: HighDefinition},
	} {
		q, now := p.Controller(), time.Unix(1, 0)
		q.Observe(now, motion)
		for range 4 {
			if got := motionSecond(&q, &now, motion, 10); got != p.InitialQuality() {
				t.Fatalf("overrode explicit settings %+v with %+v", p, got)
			}
		}
	}
	for _, reason := range []string{"unavailable", "copy only", "sparse"} {
		t.Run(reason, func(t *testing.T) {
			q, now := NewQualityController(Auto), time.Unix(1, 0)
			s, frames := motion, 10
			switch reason {
			case "unavailable":
				s.CanH264 = false
			case "copy only":
				s.Areas = video.Areas{}
			case "sparse":
				frames = 2
			}
			q.Observe(now, s)
			for range 4 {
				if got := motionSecond(&q, &now, s, frames); got != Auto.Quality() {
					t.Fatal("unexpected trial", got)
				}
			}
		})
	}
}

func TestAutoVideoIgnored(t *testing.T) {
	q, now := NewQualityController(Auto), time.Unix(1, 0)
	s := motionSample(video.Tight)
	s.RTT = 60 * time.Millisecond
	q.Observe(now, s)
	for i, want := range []video.Codec{video.Default, video.H264, video.H264, video.Default, video.Default} {
		got := motionSecond(&q, &now, s, 10)
		if got.Preferred != want || (i == 4 && got.JPEG < 0) {
			t.Fatalf("window %d got %+v, want %s with adaptive image fallback", i+1, got, want)
		}
	}
	for _, reset := range []bool{false, true} {
		now = now.Add(time.Minute)
		if reset {
			q.Reset(Preferences{MaxFPS: 30})
		}
		q.Observe(now, s)
		for range 4 {
			if got := motionSecond(&q, &now, s, 10); got.Preferred == video.H264 {
				t.Fatal("retried an ignored H.264 request in this connection")
			}
		}
	}
}

func TestAutoVideoPerformance(t *testing.T) {
	for _, tc := range []struct {
		name                string
		frames              int
		receiveMS, decodeMS int
		bytes               uint64
		keep                bool
	}{
		{"less bandwidth", 10, 2, 4, 10000, true},
		{"source slowed", 5, 2, 4, 10000, true},
		{"slower and slightly larger", 8, 2, 4, 120000, false},
		{"no speed gain for extra bandwidth", 10, 2, 4, 160000, false},
		{"slower and larger", 5, 2, 4, 200000, false},
		{"decoder overload", 5, 2, 42, 10000, false},
		{"wire overload", 10, 45, 4, 200000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, now := NewQualityController(Auto), time.Unix(1, 0)
			s, v := motionSample(video.Tight), motionSample(video.H264)
			v.Receive = time.Duration(tc.receiveMS) * time.Millisecond
			v.Decode = time.Duration(tc.decodeMS) * time.Millisecond
			v.Bytes = tc.bytes
			q.Observe(now, s)
			for range 2 {
				motionSecond(&q, &now, s, 10)
			}
			if motionSecond(&q, &now, v, tc.frames).Preferred != video.H264 {
				t.Fatal("a single window ended video")
			}
			if got := motionSecond(&q, &now, v, tc.frames); (got.Preferred == video.H264) != tc.keep {
				t.Fatal("unexpected sustained video decision", got)
			}
			if tc.keep {
				return
			}
			now = now.Add(QualityIdle)
			q.Observe(now, s)
			for range 3 {
				if motionSecond(&q, &now, s, 10).Preferred == video.H264 {
					t.Fatal("idle cleared the performance cooldown")
				}
			}
			now = now.Add(15 * time.Second)
			q.Observe(now, s)
			motionSecond(&q, &now, s, 10)
			if motionSecond(&q, &now, s, 10).Preferred != video.H264 {
				t.Fatal("poor performance permanently disabled video")
			}
		})
	}
}

func TestAutoVideoTemporaryImageFallback(t *testing.T) {
	q, now := NewQualityController(Auto), time.Unix(1, 0)
	s := motionSample(video.Tight)
	q.Observe(now, s)
	for range 2 {
		motionSecond(&q, &now, s, 10)
	}
	if got := motionSecond(&q, &now, motionSample(video.H264), 10); got.Preferred != video.H264 {
		t.Fatal("did not use video", got)
	}
	for range 2 {
		motionSecond(&q, &now, s, 10)
	}
	if got := q.Idle(now); got != Auto.Quality() {
		t.Fatal("did not fall back on sustained image updates", got)
	}
	q.Reset(Preferences{})
	q.Observe(now, s)
	for range 3 {
		if motionSecond(&q, &now, s, 10).Preferred == video.H264 {
			t.Fatal("settings change cleared the cooldown")
		}
	}
	now = now.Add(15 * time.Second)
	q.Observe(now, s)
	motionSecond(&q, &now, s, 10)
	if motionSecond(&q, &now, s, 10).Preferred != video.H264 {
		t.Fatal("a server with decoded video was permanently excluded")
	}
}
