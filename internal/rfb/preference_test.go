package rfb

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

func TestTightEncodingPreference(t *testing.T) {
	for _, tc := range []struct {
		offers []string
		want   video.Codec
	}{
		{nil, video.Default},
		{[]string{"\x00\x00\x00\x10TRDVZRLE____"}, video.ZRLE},
		{[]string{"\x00\x00\x00\x06TRDVZLIB____", "\x00\x00\x00\x07TGHTTIGHT___"}, video.Tight},
		{[]string{"\x00\x00\x00\x07BAD!TIGHT___", "\x00\x00\x00\x05STDVHEXTILE_"}, video.Hextile},
	} {
		// A matching code/signature in the message list is not an encoding.
		b := []byte{0, 0, 0, 1, 0, byte(len(tc.offers)), 0, 0}
		b = append(b, "\x00\x00\x00\x07TGHTTIGHT___"...)
		for _, rec := range tc.offers {
			b = append(b, rec...)
		}
		choice, err := readTightCapabilities(bytes.NewReader(b))
		if err != nil || choice != tc.want {
			t.Fatalf("%q: choice %s, err %v", tc.offers, choice, err)
		}
	}
}

func TestEncodingPreferenceList(t *testing.T) {
	c := new(Conn)
	list := func(q EncodingQuality) []int32 {
		b := c.appendEncodings(nil, q, false)
		ids := make([]int32, binary.BigEndian.Uint16(b[2:]))
		if err := binary.Read(bytes.NewReader(b[4:]), binary.BigEndian, ids); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	q := EncodingQuality{Compression: 6, JPEG: -1}
	base := list(q)
	c.negotiated.AdvertisedMinor = 889
	if list(q)[0] != 7 {
		t.Fatal("ambiguous banner changed encoding")
	}
	c.negotiated.SecurityType = secApple
	if list(q)[0] != 16 {
		t.Fatal("Apple login did not prefer ZRLE")
	}
	c.negotiated = Negotiation{}
	c.name = "QEMU (guest)"
	if list(q)[0] != 16 {
		t.Fatal("QEMU guest did not prefer ZRLE")
	}
	c.preferred = video.Zlib
	if list(q)[0] != 6 {
		t.Fatal("did not honor advertised compression")
	}
	for _, codec := range []video.Codec{video.Tight, video.ZRLE, video.Raw, video.Hextile, video.Zlib, video.RRE} {
		q.Preferred = codec
		got := list(q)
		if got[0] != pixelCodes[codec] || len(got) != len(base) {
			t.Fatalf("%s: %v", codec, got)
		}
		for _, id := range base {
			if !slices.Contains(got, id) {
				t.Fatalf("lost %d", id)
			}
		}
	}
	for _, tc := range []struct {
		fine   int
		chroma video.Chroma
		wire   int32
	}{
		{1, video.Half, -766}, {100, video.Full, -768}, {55, video.Quarter, -767},
	} {
		got := list(EncodingQuality{Compression: 2, JPEG: 6, Fine: tc.fine, Chroma: tc.chroma})
		if got[0] != 7 || !slices.Equal(got[len(got)-3:], []int32{-26, int32(-512 + tc.fine), tc.wire}) {
			t.Fatal(got)
		}
	}
}

func TestEncodingAreas(t *testing.T) {
	var stats FrameStats
	stats.latest.add(7, tightJPEG, 50)
	stats.latest.add(7, tightWebP, 40)
	stats.latest.add(7, tightQOI, 30)
	stats.latest.add(7, 0, 80)
	stats.latest.add(1, 0, 100000)
	stats.latest.add(16, 0, 190)
	var a video.Areas
	stats.AddAreas(&a)
	stats.AddAreas(&a)
	if c, n := a.Summary(); c != video.Tight || n != 780 {
		t.Fatalf("got %s, %d", c, n)
	}
}
