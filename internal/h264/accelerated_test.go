package h264

import (
	"bytes"
	"slices"
	"testing"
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
func TestFallbackReferenceHistory(t *testing.T) {
	for _, tc := range []struct {
		name       string
		avc        bool
		key, inter []byte
	}{
		{"HEVC", false, []byte{0, 0, 1, 64, 1, 0, 0, 1, 66, 1, 0, 0, 1, 68, 1, 0, 0, 0, 1, 38, 1}, []byte{0, 0, 1, 2, 1}},
		{"H264", true, []byte{0, 0, 0, 1, 103, 0, 0, 1, 104, 0, 0, 1, 101}, []byte{0, 0, 1, 65}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !independent(tc.key, tc.avc) || independent(append(bytes.Clone(tc.inter), tc.key...), tc.avc) || independent(tc.key[5:], tc.avc) {
				t.Fatal("incorrect random access detection")
			}
			hw, sw := &recordingDecoder{name: "gpu", failAt: 4}, &recordingDecoder{name: "software"}
			d := &accelerated{current: hw, software: func() (Decoder, error) { return sw, nil }, pixels: 128, avc: tc.avc}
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

func TestBoundedReplay(t *testing.T) {
	d := &accelerated{current: &recordingDecoder{}, software: func() (Decoder, error) { return nil, ErrUnavailable }, pixels: 1024, avc: true}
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
