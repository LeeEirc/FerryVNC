package control

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"slices"
	"testing"
)

func TestDisplayConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		count                  int
		initial, request, want image.Point
	}{
		{"single native", 1, image.Pt(2560, 1440), image.Point{}, image.Pt(2560, 1440)},
		{"dual bounded", 2, image.Pt(3840, 2160), image.Point{}, image.Pt(1920, 1080)},
		{"dual small", 2, image.Pt(128, 64), image.Point{}, image.Pt(128, 64)},
		{"explicit per screen", 2, image.Pt(3840, 1080), image.Pt(1600, 900), image.Pt(1600, 900)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{Width: tc.initial.X, Height: tc.initial.Y}
			b := c.displayConfig(tc.request.X, tc.request.Y, tc.count)
			if len(b) != 12+184*tc.count || b[0] != 0x1d || int(binary.BigEndian.Uint16(b[2:])) != len(b)-4 ||
				binary.BigEndian.Uint16(b[4:]) != 1 || int(binary.BigEndian.Uint16(b[6:])) != tc.count {
				t.Fatalf("invalid %d-display header", tc.count)
			}
			var lastName string
			for d := b[12:]; len(d) > 0; d = d[184:] {
				name := string(bytes.TrimRight(d[2:122], "\x00"))
				if name == "" || name == lastName || binary.BigEndian.Uint16(d) != 184 ||
					binary.BigEndian.Uint32(d[126:]) != 4 || binary.BigEndian.Uint32(d[146:]) != 0 ||
					binary.BigEndian.Uint16(d[154:]) != 1 || math.Float64frombits(binary.BigEndian.Uint64(d[172:])) != 60 {
					t.Fatalf("invalid virtual display %q", name)
				}
				lastName = name
				for _, off := range []int{138, 156, 164} {
					if int(binary.BigEndian.Uint32(d[off:])) != tc.want.X || int(binary.BigEndian.Uint32(d[off+4:])) != tc.want.Y {
						t.Fatalf("incorrect dimensions for %s at offset %d", name, off)
					}
				}
			}
		})
	}
	for _, count := range []int{-1, 3} {
		if _, err := OpenDisplays(nil, nil, 0, 0, false, count); err == nil {
			t.Fatalf("accepted %d virtual displays", count)
		}
	}
}

// Use different logical and backing bounds to catch coordinate mixups.
func layoutPayload(w, h int, screens ...Screen) []byte {
	b := make([]byte, 20)
	binary.BigEndian.PutUint16(b, 5)
	binary.BigEndian.PutUint16(b[2:], uint16(w/2))
	binary.BigEndian.PutUint16(b[4:], uint16(h/2))
	binary.BigEndian.PutUint16(b[6:], uint16(w))
	binary.BigEndian.PutUint16(b[8:], uint16(h))
	binary.BigEndian.PutUint16(b[18:], uint16(len(screens)))
	for _, s := range screens {
		b = binary.BigEndian.AppendUint64(b, math.Float64bits(2))
		b = binary.BigEndian.AppendUint64(b, math.Float64bits(1))
		b = binary.BigEndian.AppendUint32(b, s.ID)
		for _, scale := range []int{2, 1} {
			for _, edge := range []int{s.Rect.Min.Y, s.Rect.Min.X, s.Rect.Max.Y, s.Rect.Max.X} {
				b = binary.BigEndian.AppendUint16(b, uint16(edge/scale))
			}
		}
		b = binary.BigEndian.AppendUint32(b, s.Flags)
		b = append(b, make([]byte, 16)...)
	}
	return b
}

func TestControlMonitorLayout(t *testing.T) {
	a := Screen{ID: 0x10001, Rect: image.Rect(0, 120, 1920, 1200), Flags: 1}
	b := Screen{ID: 0x10002, Rect: image.Rect(1920, 0, 3000, 1200)}
	movedA, movedB := a, b
	movedA.Rect = image.Rect(1080, 0, 3000, 1080)
	movedB.Rect = image.Rect(0, 0, 1080, 1200)
	c := &Client{Width: 3000, Height: 1200, backing: [2]int{3000, 1200}}
	var layouts [][]Screen
	var sizes []image.Point
	c.OnResize = func(w, h int) error {
		sizes = append(sizes, image.Pt(w, h))
		return nil
	}
	c.OnLayout = func(w, h int, screens []Screen) error {
		if c.backing != [2]int{w, h} {
			t.Fatal("callback saw stale canvas")
		}
		layouts = append(layouts, slices.Clone(screens))
		clear(screens) // a consumer cannot mutate the layout cache
		return nil
	}
	// Exercise the rectangle dispatch using already verified record bodies.
	// A following media announcement detects under- or over-reading.
	update := func(data []byte, w, h int) {
		t.Helper()
		msg := []byte{0, 0, 0, 2, 0, 0, 0, 0}
		if data != nil {
			msg = append(msg, 0, 0, 0, 0, 0, 0, 4, 0x51)
			msg = binary.BigEndian.AppendUint16(msg, uint16(len(data)))
			msg = append(msg, data...)
		} else {
			msg = binary.BigEndian.AppendUint16(msg, uint16(w))
			msg = binary.BigEndian.AppendUint16(msg, uint16(h))
			msg = append(msg, 255, 255, 255, 33)
		}
		c.wire.pending = append(msg, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 3, 0xf2, 0, 1, 42)
		if got, err := c.ReadMedia(); err != nil || !bytes.Equal(got, []byte{42}) || len(c.wire.pending) != 0 {
			t.Fatal("misaligned monitor update", got, err)
		}
	}
	update(layoutPayload(3000, 1200, a, b), 0, 0)
	update(nil, 3000, 1200) // repeated DesktopSize must preserve screen mapping
	update(layoutPayload(3000, 1200, a, b), 0, 0)
	update(layoutPayload(3000, 1200, movedA, movedB), 0, 0)
	update(nil, 1080, 1200) // clear stale layout until the next 1105
	update(layoutPayload(1080, 1200, movedB), 0, 0)
	update(layoutPayload(1080, 1200, movedB)[:30], 0, 0) // truncated table
	want := [][]Screen{{a, b}, {movedA, movedB}, nil, {movedB}, nil}
	if !slices.EqualFunc(layouts, want, slices.Equal[[]Screen]) || !slices.Equal(sizes, []image.Point{image.Pt(1080, 1200)}) {
		t.Fatalf("layouts %v, resizes %v", layouts, sizes)
	}
}

func TestControlRejectsInvalidScreenBounds(t *testing.T) {
	a := Screen{ID: 11, Rect: image.Rect(0, 0, 100, 100)}
	b := Screen{ID: 12, Rect: image.Rect(100, 0, 200, 100)}
	for _, bad := range []Screen{
		{ID: 0, Rect: b.Rect}, {ID: math.MaxUint32, Rect: b.Rect}, {ID: a.ID, Rect: b.Rect},
		{ID: 12, Rect: image.Rect(100, 0, 201, 100)},
		{ID: 12, Rect: image.Rect(100, 0, 200, 101)},
		{ID: 12, Rect: image.Rect(100, 0, 100, 10)},
		{ID: 12, Rect: image.Rectangle{Min: image.Pt(190, 10), Max: image.Pt(130, 20)}},
		{ID: 12, Rect: image.Rect(90, 0, 200, 100)},
	} {
		if got := parseScreens(layoutPayload(200, 100, a, bad), 200, 100); got != nil {
			t.Fatalf("accepted invalid display %+v as %+v", bad, got)
		}
	}
	payload := layoutPayload(200, 100, a, b)
	for i := range len(payload) {
		if got := parseScreens(payload[:i], 200, 100); got != nil {
			t.Fatalf("exposed partial layout at length %d", i)
		}
	}
}
