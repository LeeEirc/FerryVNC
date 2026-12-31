package h264

import (
	"bytes"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type recordingDecoder struct {
	name   string
	closed bool
	writes [][]byte
	failAt int
}

func (d *recordingDecoder) backendName() string { return d.name }
func (d *recordingDecoder) Close()              { d.closed = true }
func (d *recordingDecoder) Decode(src, dst []byte) error {
	if d.closed || len(d.writes)+1 == d.failAt {
		return errFrame
	}
	d.writes = append(d.writes, bytes.Clone(src))
	dst[0] = src[len(src)-1]
	return nil
}

var pictures = []struct {
	name       string
	avc        bool
	key, inter []byte
}{
	{"HEVC", false, []byte{0, 0, 1, 64, 1, 0, 0, 1, 66, 1, 0, 0, 1, 68, 1, 0, 0, 0, 1, 38, 1}, []byte{0, 0, 1, 2, 1}},
	{"H264", true, []byte{0, 0, 0, 1, 103, 0, 0, 1, 104, 0, 0, 1, 101}, []byte{0, 0, 1, 65}},
}

func TestFallbackReferenceHistory(t *testing.T) {
	for _, tc := range pictures {
		t.Run(tc.name, func(t *testing.T) {
			if !independent(tc.key, tc.avc) || independent(append(bytes.Clone(tc.inter), tc.key...), tc.avc) || independent(tc.key[5:], tc.avc) {
				t.Fatal("incorrect random access detection")
			}
			hw, sw := &recordingDecoder{name: "gpu", failAt: 4}, &recordingDecoder{name: "software"}
			d := &accelerated{current: hw, gpu: true, preference: &Preference{}, software: func() (Decoder, error) { return sw, nil }, pixels: 128, avc: tc.avc}
			dst := make([]byte, d.pixels*4)
			var want [][]byte
			for i, src := range [][]byte{tc.key, tc.key, tc.inter, tc.inter, tc.inter} {
				b := append(bytes.Clone(src), byte(i))
				want = append(want, bytes.Clone(b))
				if err := d.Decode(b, dst); err != nil || dst[0] != byte(i) {
					t.Fatal(i, err)
				}
				clear(b)
			}
			if !slices.EqualFunc(sw.writes, want[1:], bytes.Equal) || !hw.closed || Backend(d) != "software" || len(d.history) != 0 {
				t.Fatal(sw.writes, hw.closed, Backend(d))
			}
			d.Close()
			if !sw.closed || d.Decode(tc.key, dst) == nil {
				t.Fatal("did not close")
			}
		})
	}
}

func TestSwitchAtIndependentPicture(t *testing.T) {
	for _, tc := range pictures {
		t.Run(tc.name, func(t *testing.T) {
			var p Preference
			first, sw, next := &recordingDecoder{name: "first"}, &recordingDecoder{name: "sw"}, &recordingDecoder{name: "next"}
			d := &accelerated{
				current: first, gpu: true, preference: &p, avc: tc.avc, pixels: 128,
				software: func() (Decoder, error) { return sw, nil },
				hardware: func() (Decoder, error) { return next, nil },
			}
			defer d.Close()
			dst := make([]byte, d.pixels*4)
			decode := func(src []byte, want string) {
				t.Helper()
				if err := d.Decode(src, dst); err != nil || Backend(d) != want {
					t.Fatalf("want %s, got %s, error %v", want, Backend(d), err)
				}
			}
			decode(tc.key, "first")
			p.SetSoftware(true)
			decode(tc.inter, "first")
			decode(tc.key[5:], "first") // IDR without all parameter sets
			decode(tc.key, "sw")
			if !first.closed || len(sw.writes) != 1 || len(d.history) != 0 {
				t.Fatal("software switch retained previous references")
			}
			p.SetSoftware(false)
			decode(tc.inter, "sw")
			decode(tc.key, "next")
			if !sw.closed || len(next.writes) != 1 || len(d.history) != 1 {
				t.Fatal("automatic switch did not start a fresh history")
			}
		})
	}
}

func TestRetryAfterHardwareFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p, other Preference
		var attempts int
		sw := &recordingDecoder{name: "sw"}
		d := &accelerated{
			current: &recordingDecoder{failAt: 1}, gpu: true, preference: &p, pixels: 128,
			software: func() (Decoder, error) { return sw, nil },
			hardware: func() (Decoder, error) {
				attempts++
				if attempts == 1 {
					return nil, ErrUnavailable
				}
				return &recordingDecoder{name: "gpu"}, nil
			},
		}
		defer d.Close()
		dst := make([]byte, d.pixels*4)
		decode := func(src []byte) {
			t.Helper()
			if err := d.Decode(src, dst); err != nil {
				t.Fatal(err)
			}
		}
		key, inter := pictures[0].key, pictures[0].inter
		decode(key)
		if p.canTry(false) || !p.canTry(true) || !other.canTry(false) {
			t.Fatal("a failed HEVC stream must only block new HEVC sessions on this connection")
		}
		time.Sleep(hardwareCooldown - time.Nanosecond)
		decode(key)
		time.Sleep(time.Nanosecond)
		decode(inter)
		if attempts != 0 || Backend(d) != "sw" {
			t.Fatal("retried during cooldown or switched on an inter frame")
		}
		decode(key)
		decode(key)
		if attempts != 1 || sw.closed || Backend(d) != "sw" {
			t.Fatal("device error interrupted the live software decoder")
		}
		time.Sleep(hardwareCooldown)
		decode(key)
		if attempts != 2 || !sw.closed || Backend(d) != "gpu" {
			t.Fatal("hardware did not recover on a later keyframe")
		}
	})
}

func TestBoundedReplay(t *testing.T) {
	d := &accelerated{current: &recordingDecoder{}, gpu: true, preference: &Preference{}, software: func() (Decoder, error) { return nil, ErrUnavailable }, pixels: 1024, avc: true}
	defer d.Close()
	dst := make([]byte, d.pixels*4)
	key := []byte{0, 0, 1, 103, 0, 0, 1, 104, 0, 0, 1, 101}
	decode := func(src []byte) {
		t.Helper()
		if err := d.Decode(src, dst); err != nil {
			t.Fatal(err)
		}
	}
	decode(key)
	for range 100 {
		decode([]byte{0, 0, 1, 65})
	}
	if len(d.history) != 0 {
		t.Fatal("unbounded GOP")
	}
	decode(key)
	if len(d.history) != 1 {
		t.Fatal("did not resume at IDR")
	}
	decode(make([]byte, len(dst)))
	if len(d.history) != 0 {
		t.Fatal("history exceeded pixel budget")
	}
}

func TestAVCDeviceLossAfterHistoryEviction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pixels int
		frames int
	}{
		{"long GOP", 1024, 91},
		{"oversized GOP", 4, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hw := &recordingDecoder{failAt: tc.frames + 1}
			d := &accelerated{
				current: hw, gpu: true, preference: &Preference{}, pixels: tc.pixels, avc: true,
				software: func() (Decoder, error) {
					t.Fatal("cannot replay a dependent picture without the preceding GOP")
					return nil, nil
				},
			}
			defer d.Close()
			dst := make([]byte, 4*d.pixels)
			for i := range tc.frames {
				src := pictures[1].inter
				if i == 0 {
					src = pictures[1].key
				}
				if err := d.Decode(src, dst); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.Decode(pictures[1].inter, dst); err != ErrUnavailable || !hw.closed {
				t.Fatal("expected recoverable device loss", err, hw.closed)
			}
		})
	}
}
