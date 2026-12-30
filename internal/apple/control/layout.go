package control

import (
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"slices"
)

// Screen describes a server-identified display in backing pixel coordinates.
type Screen struct {
	ID    uint32
	Rect  image.Rectangle
	Flags uint32
}

// SetDisplayConfiguration describes requested modes only. The host decides
// which displays exist and where they appear in the shared framebuffer.
func (c *Client) displayConfig(width, height, displays int) []byte {
	if width <= 0 || height <= 0 {
		width, height = c.Width, c.Height
		if displays == 2 {
			width, height = min(width, 1920), min(height, 1080)
		}
	}
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 || width > (64<<20)/height/displays {
		return nil
	}
	const descriptor = 156 + 28 // fixed fields plus one SDR mode
	b := make([]byte, 12+displays*descriptor)
	b[0] = 0x1d
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)-4))
	binary.BigEndian.PutUint16(b[4:], 1)
	binary.BigEndian.PutUint16(b[6:], uint16(displays))
	for index := range displays {
		start := 12 + index*descriptor
		d := b[start : start+descriptor]
		binary.BigEndian.PutUint16(d, descriptor)
		name := "FerryVNC"
		if displays > 1 {
			name = fmt.Sprintf("FerryVNC %d", index+1)
		}
		copy(d[2:122], name)
		binary.BigEndian.PutUint32(d[126:], 4) // virtual display
		binary.BigEndian.PutUint16(d[154:], 1)
		for axis, n := range [2]int{width, height} {
			offset := 4 * axis
			binary.BigEndian.PutUint32(d[130+offset:], math.Float32bits(float32(n)*25.4/110))
			binary.BigEndian.PutUint32(d[138+offset:], uint32(n)) // maximum
			binary.BigEndian.PutUint32(d[156+offset:], uint32(n)) // backing
			binary.BigEndian.PutUint32(d[164+offset:], uint32(n)) // logical
		}
		binary.BigEndian.PutUint64(d[172:], math.Float64bits(60))
	}
	return b
}

// Version 5 carries 56-byte records after its 20-byte geometry header.
// Bounds are encoded as top, left, bottom, right. Keep them in backing
// pixels even when the logical displays have different scale factors.
func parseScreens(data []byte, w, h int) []Screen {
	const record = 56
	if len(data) < 20 || binary.BigEndian.Uint16(data) != 5 {
		return nil
	}
	count := int(binary.BigEndian.Uint16(data[18:]))
	data = data[20:]
	if count == 0 || count > len(data)/record {
		return nil
	}
	bounds := image.Rect(0, 0, w, h)
	screens := make([]Screen, 0, count)
	for range count {
		d := data[:record]
		data = data[record:]
		id := binary.BigEndian.Uint32(d[16:])
		// Do not use image.Rect here: it normalizes inverted bounds.
		r := image.Rectangle{
			Min: image.Pt(int(binary.BigEndian.Uint16(d[30:])), int(binary.BigEndian.Uint16(d[28:]))),
			Max: image.Pt(int(binary.BigEndian.Uint16(d[34:])), int(binary.BigEndian.Uint16(d[32:]))),
		}
		if id == 0 || id == math.MaxUint32 || r.Empty() || !r.In(bounds) {
			return nil
		}
		for _, previous := range screens {
			if previous.ID == id || r.Overlaps(previous.Rect) {
				return nil // unusable or mirrored layout: keep the whole canvas
			}
		}
		screens = append(screens, Screen{ID: id, Rect: r, Flags: binary.BigEndian.Uint32(d[36:])})
	}
	return screens
}

func (c *Client) updateLayout(size, layout []byte) error {
	w, h := int(binary.BigEndian.Uint16(size)), int(binary.BigEndian.Uint16(size[2:]))
	if w == 0 || h == 0 || w > (64<<20)/h {
		return nil // temporary or unusable desktop
	}
	resized := c.backing != [2]int{w, h}
	if !resized && layout == nil {
		return nil // a duplicate DesktopSize must not erase a known layout
	}
	screens := parseScreens(layout, w, h)
	if !resized && slices.Equal(screens, c.screens) {
		return nil
	}
	if resized && c.OnResize != nil {
		if err := c.OnResize(w, h); err != nil {
			return err
		}
	}
	c.backing, c.screens = [2]int{w, h}, screens
	if c.OnLayout != nil {
		return c.OnLayout(w, h, slices.Clone(screens))
	}
	return nil
}
