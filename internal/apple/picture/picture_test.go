package picture

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"image"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/pion/rtp"
)

func packet(ssrc uint32, seq uint16, marker bool, data ...byte) *rtp.Packet {
	return &rtp.Packet{Header: rtp.Header{PayloadType: 100, SSRC: ssrc, SequenceNumber: seq, Marker: marker}, Payload: data}
}

func single(ssrc uint32, seq, don uint16, kind, value byte) *rtp.Packet {
	return packet(ssrc, seq, true, kind<<1, 1, byte(don>>8), byte(don), value)
}

func TestAppleNALs(t *testing.T) {
	var b band
	for _, p := range []*rtp.Packet{
		packet(1, 9, false, 64, 1, 0, 42, 0xa0),
		packet(1, 10, false, 96, 1, 0, 43, 0, 3, 66, 1, 0xa1, 0, 3, 68, 1, 0xa2),
		packet(1, 11, false, 99, 2, 0x80|19, 0xfe, 0xdc, 0xb0),
		packet(1, 12, false, 99, 2, 19, 0xfe, 0xdc, 0xb1),
		packet(1, 13, true, 99, 2, 0x40|19, 0xfe, 0xdc, 0xb2),
	} {
		if err := b.add(p); err != nil {
			t.Fatal(err)
		}
		clear(p.Payload) // transport can reuse the packet immediately
	}
	want := []byte{
		0, 0, 0, 1, 64, 1, 0xa0,
		0, 0, 0, 1, 66, 1, 0xa1,
		0, 0, 0, 1, 68, 1, 0xa2,
		0, 0, 0, 1, 39, 2, 0xb0, 0xb1, 0xb2,
	}
	if !bytes.Equal(want, b.data) || b.don != 0xfedc || b.fragment != 0 || !b.intra || !b.picture {
		t.Fatalf("reassembly: %+v", b)
	}
}

func TestRejectInvalidNALs(t *testing.T) {
	for _, payload := range [][]byte{
		nil, {2, 1, 0, 1}, {130, 1, 0, 1, 1}, {2, 0, 0, 1, 1}, {100, 1, 0, 1, 1},
		{96, 1, 0, 1, 0}, {96, 1, 0, 1, 0, 2, 2, 1}, {96, 1, 0, 1, 0, 4, 2, 1, 1},
		{96, 1, 0, 1, 0, 3, 2, 0, 1}, {96, 1, 0, 1, 0, 3, 96, 1, 1},
		{98, 1, 0x81, 0, 1}, {98, 1, 0xc1, 0, 1, 1}, {98, 1, 0x41, 0, 1, 1},
		{98, 1, 0x80 | 49, 0, 1, 1}, make([]byte, 65536),
	} {
		if err := new(band).add(packet(1, 1, false, payload...)); err != ErrLost {
			t.Errorf("accepted invalid RTP payload %x", payload[:min(len(payload), 12)])
		}
	}
	for _, suffix := range [][]byte{
		{98, 1, 0x41, 0, 2, 1}, // changed DON
		{98, 1, 0x42, 0, 1, 1}, // changed NAL type
		{98, 2, 0x41, 0, 1, 1}, // changed temporal id
		{98, 1, 0x81, 0, 1, 1}, // second start
		{98, 1, 1, 0, 1, 1},    // marker before FU end
		{2, 1, 0, 1, 1},        // interleaved single
	} {
		var b band
		if b.add(packet(1, 1, false, 98, 1, 0x81, 0, 1, 1)) != nil ||
			b.add(packet(1, 2, true, suffix...)) != ErrLost {
			t.Errorf("accepted invalid FU continuation %x", suffix)
		}
	}
}

// Record the decode order and paint each strip with its synthetic NAL value.
type paint struct {
	order  []byte
	closed bool
}

func (c *paint) Close() { c.closed = true }
func (c *paint) Decode(src, dst []byte) error {
	value := src[len(src)-1]
	c.order = append(c.order, value)
	for i := range dst {
		dst[i] = value
	}
	return nil
}

func synthetic(t *testing.T, n, height int) (*Decoder, *paint) {
	t.Helper()
	c := &paint{}
	d, err := newDecoder(1, height, n, 100, func(w, h int) (h264.Decoder, error) {
		if w != 1 || h != (height+n-1)/n {
			t.Fatalf("unexpected codec size %dx%d", w, h)
		}
		return c, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, c
}

func push(t *testing.T, d *Decoder, p *rtp.Packet) []byte {
	t.Helper()
	out, err := d.Push(p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSharedDecoder(t *testing.T) {
	d, codec := synthetic(t, 4, 7)
	// DON wraps between the second and third strip. The third complete
	// picture arrives before the IDR; each strip has its own RTP sequence.
	for _, p := range []*rtp.Packet{
		single(102, 8, 0, 1, 30),
		single(100, 0xffff, 0xfffe, 19, 10),
		single(103, 2, 1, 1, 40),
	} {
		if push(t, d, p) != nil {
			t.Fatal("reported a partial screen")
		}
	}
	got := push(t, d, single(101, 12, 0xffff, 1, 20))
	if !bytes.Equal(codec.order, []byte{10, 20, 30, 40}) || len(got) != 28 || cap(got) != len(got) {
		t.Fatalf("decode order %v, screen %v", codec.order, got)
	}
	for i, v := range got {
		if want := byte(10 * (1 + i/8)); v != want {
			t.Fatalf("screen[%d] = %d, want %d", i, v, want)
		}
	}
	if got := push(t, d, single(100, 0, 2, 1, 11)); got[0] != 11 || got[8] != 20 {
		t.Fatalf("sequence wrap: %v", got)
	}
}

func TestSingleBandSource(t *testing.T) {
	var opened []*paint
	d, err := newDecoder(1, 1, 1, 100, func(_, _ int) (h264.Decoder, error) {
		c := &paint{}
		opened = append(opened, c)
		return c, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	other := single(100, 0, 0, 19, 0)
	other.PayloadType = 101
	push(t, d, other)
	push(t, d, single(42, 1, 1, 19, 1))
	push(t, d, single(43, 2, 2, 1, 2)) // no random access point
	push(t, d, single(42, 2, 2, 1, 3))
	if len(opened) != 1 || !bytes.Equal(opened[0].order, []byte{1, 3}) {
		t.Fatal("first authenticated video stream was not used exclusively")
	}
	push(t, d, packet(43, 8, true, 96, 1, 0, 9, 0, 3, 64, 1, 4))
	push(t, d, single(43, 9, 10, 19, 5))
	push(t, d, single(44, 1, 1, 19, 6))
	if len(opened) != 3 || !opened[0].closed || !opened[1].closed || opened[2].closed ||
		!bytes.Equal(opened[1].order, []byte{5}) || !bytes.Equal(opened[2].order, []byte{6}) {
		t.Fatal("SSRC switch reused references or leaked a decoder")
	}
}

func TestLossAndRecovery(t *testing.T) {
	d, codec := synthetic(t, 1, 1)
	push(t, d, single(100, 1, 9, 19, 1))
	push(t, d, packet(100, 2, false, 98, 1, 0x81, 0, 10, 2))
	if _, err := d.Push(packet(100, 4, true, 98, 1, 0x41, 0, 10, 4)); err != ErrLost {
		t.Fatal("lost FU fragment did not request recovery")
	}
	if push(t, d, single(100, 5, 11, 1, 5)) != nil {
		t.Fatal("inter frame decoded with damaged reference history")
	}
	// Do not discard an IDR merely because the preceding packet was lost.
	if out := push(t, d, single(100, 7, 13, 19, 7)); !bytes.Equal(out, []byte{7, 7, 7, 7}) {
		t.Fatalf("recovery: %v", out)
	}
	push(t, d, single(100, 6, 12, 1, 6)) // late retransmit
	push(t, d, packet(100, 8, false, 2, 1, 0, 14, 8))
	p := single(100, 9, 15, 1, 9)
	p.Timestamp = 1
	if _, err := d.Push(p); err != ErrLost || !bytes.Equal(codec.order, []byte{1, 7}) {
		t.Fatalf("mixed timestamps: %v, %v", codec.order, err)
	}
}

func TestReorderLimits(t *testing.T) {
	for _, don := range []uint16{1, 3, 10} { // stale, duplicate pending, beyond window
		d, codec := synthetic(t, 2, 2)
		push(t, d, single(100, 1, 1, 19, 1))
		push(t, d, single(101, 2, 3, 1, 3))
		if _, err := d.Push(single(101, 3, don, 1, 4)); err != ErrLost {
			t.Fatalf("accepted DON %d", don)
		}
		if d.synced || len(d.pending) != 0 || len(codec.order) != 1 {
			t.Fatal("damaged pictures retained")
		}
	}
}

// Four synthetic 128x64 yuv444p strips, Y=48+32*N, Cb=Cr=128, encoded
// together by libx265 (zerolatency, info=0:scenecut=0:qp=16:bframes=0).
// Only the first strip is an IDR. The others use inter-picture prediction.
//
//go:embed testdata/strips.hevc
var strips []byte

func TestHEVC(t *testing.T) {
	if !h264.HEVCAvailable() {
		t.Skip("no local HEVC decoder")
	}
	var preference h264.Preference
	d, err := NewWithPreference(128, 256, 4, 100, &preference)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	nals := bytes.Split(strips, []byte{0, 0, 1})[1:]
	if len(nals) != 7 {
		t.Fatal("expected VPS/SPS/PPS and four picture NALs")
	}
	for i := range nals {
		nals[i] = bytes.TrimSuffix(nals[i], []byte{0})
	}
	ap := []byte{96, 1, 0, 1}
	for _, n := range nals[:3] {
		ap = binary.BigEndian.AppendUint16(ap, uint16(len(n)))
		ap = append(ap, n...)
	}
	push(t, d, packet(100, 1, true, ap...))
	v := nals[3]
	start := append([]byte{98, 1, 128 | v[0]>>1, 0, 2}, v[2:5]...)
	end := append([]byte{98, 1, 64 | v[0]>>1, 0, 2}, v[5:]...)
	inter := func(i int) *rtp.Packet {
		n := nals[3+i]
		payload := append([]byte{n[0], n[1], 0, byte(2 + i)}, n[2:]...)
		return packet(uint32(100+i), 1, true, payload...)
	}
	push(t, d, packet(100, 2, false, start...))
	push(t, d, inter(3))
	push(t, d, packet(100, 3, true, end...))
	first := d.Backend()
	preference.SetSoftware(true)
	push(t, d, inter(1))
	got := push(t, d, inter(2))
	if d.Backend() != first {
		t.Fatal("decoder changed between dependent strips")
	}
	if len(got) != 128*256*4 {
		t.Fatalf("decoded size: %d", len(got))
	}
	for i := 0; i < len(got); i += 4 {
		strip := i / (128 * 64 * 4)
		want := []int{37, 75, 112, 149}[strip]
		for _, component := range got[i : i+3] {
			if diff := int(component) - want; diff < -3 || diff > 3 {
				t.Fatalf("strip %d: unexpected BGR %v", strip, got[i:i+3])
			}
		}
	}
	// Start another independent picture with the same parameter sets.
	push(t, d, packet(100, 4, true, ap...))
	push(t, d, packet(100, 5, false, start...))
	push(t, d, packet(100, 6, true, end...))
	if d.Backend() != "FFmpeg" {
		t.Fatal("software preference not applied at the next base IDR", d.Backend())
	}
}

func TestPublishSwap(t *testing.T) {
	d, _ := synthetic(t, 1, 4)
	raw := push(t, d, single(100, 1, 0, 19, 42))
	first, changed := d.Publish(nil)
	if &first[0] != &raw[0] || changed != image.Rect(0, 0, 1, 4) {
		t.Fatal("copied single band", changed)
	}
	push(t, d, single(100, 2, 1, 1, 25))
	if first[0] != 42 {
		t.Fatal("mutated visible buffer")
	}
	second, _ := d.Publish(first)
	if second[0] != 25 || &d.screen[0] != &first[0] {
		t.Fatal("expected buffer reuse")
	}
}
func TestPublishStrips(t *testing.T) {
	d, _ := synthetic(t, 2, 3)
	push(t, d, single(100, 1, 0, 19, 10))
	push(t, d, single(101, 1, 1, 1, 20))
	dst, changed := d.Publish(nil)
	if len(dst) != 12 || dst[0] != 10 || dst[11] != 20 || changed != image.Rect(0, 0, 1, 3) {
		t.Fatal(dst, changed)
	}
	dst[0] = 99
	push(t, d, single(101, 2, 2, 1, 30))
	next, changed := d.Publish(dst)
	if &next[0] != &dst[0] || next[0] != 99 || next[11] != 30 || changed != image.Rect(0, 2, 1, 3) {
		t.Fatal(next, changed)
	}
}
