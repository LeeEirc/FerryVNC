// Package picture assembles Apple Screen Sharing HEVC over authenticated RTP.
// The transport supplies the negotiated base SSRC and number of vertical bands.
package picture

import (
	"encoding/binary"
	"errors"
	"image"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/pion/rtp"
)

var ErrLost = errors.New("incomplete HEVC access unit")

const (
	aggregation   = 48
	fragmentation = 49
	reorderWindow = 8 // pictures across all SSRCs
)

type band struct {
	next                uint16
	timestamp           uint32
	initialized         bool
	fragment            uint16 // reconstructed NAL header, zero outside an FU
	fragmentDON         uint16
	data                []byte
	don                 uint16
	intra, picture, vps bool
}

func validHeader(src []byte) bool {
	return src[0]&0x80 == 0 && src[1]&7 != 0
}

// Apple places a two-byte decoding order number after every single NAL,
// aggregation header and FU header (including FU continuations).
func (b *band) add(p *rtp.Packet) error {
	src := p.Payload
	if len(src) < 5 || !validHeader(src) || len(src) > 65535 ||
		len(b.data)+2*len(src)+4 > h264.MaxPayload {
		return ErrLost
	}
	typ := src[0] >> 1 & 63
	if b.fragment != 0 && typ != fragmentation {
		return ErrLost
	}
	b.initialized = true
	b.next, b.timestamp = p.SequenceNumber+1, p.Timestamp
	switch typ {
	case aggregation:
		don := binary.BigEndian.Uint16(src[2:])
		src = src[4:]
		for len(src) > 0 {
			if len(src) < 2 {
				return ErrLost
			}
			n := int(binary.BigEndian.Uint16(src))
			src = src[2:]
			if n < 3 || len(src) < n || !validHeader(src) || src[0]>>1&63 >= aggregation {
				return ErrLost
			}
			b.start(src[0], src[1], don)
			b.data = append(b.data, src[2:n]...)
			src = src[n:] // no per-unit DOND in Apple's AP
		}
	case fragmentation:
		first, last := src[2]&128 != 0, src[2]&64 != 0
		kind := src[2] & 63
		if len(src) < 6 || kind >= aggregation || !last && p.Marker {
			return ErrLost
		}
		don := binary.BigEndian.Uint16(src[3:])
		header := uint16(src[0]&1|kind<<1)<<8 | uint16(src[1])
		if first {
			if b.fragment != 0 || last {
				return ErrLost
			}
			b.start(byte(header>>8), byte(header), don)
			b.fragment, b.fragmentDON = header, don
		} else if b.fragment != header || b.fragmentDON != don {
			return ErrLost
		}
		if last {
			b.fragment = 0
		}
		b.data = append(b.data, src[5:]...)
	default:
		if typ >= aggregation {
			return ErrLost
		}
		b.start(src[0], src[1], binary.BigEndian.Uint16(src[2:]))
		b.data = append(b.data, src[4:]...)
	}
	return nil
}

func (b *band) start(first, second byte, don uint16) {
	typ := first >> 1 & 63
	b.vps = b.vps || typ == 32
	// Parameter sets may arrive separately with their own DON and marker.
	// Order the access unit by its first picture NAL.
	if typ < 32 && !b.picture {
		b.don, b.picture = don, true
		b.intra = typ >= 16 && typ <= 21
	}
	b.data = append(b.data, 0, 0, 0, 1, first, second)
}

type frame struct {
	index int
	bytes []byte
}

// Decoder uses one shared reference history. Bands may reference pictures
// on other SSRCs and must reach FFmpeg in decoding order. The video reader
// serializes Push, Publish and Close.
type Decoder struct {
	base        uint32
	bound       bool
	bands       []band
	codec       h264.Decoder
	reopen      func() (h264.Decoder, error)
	pending     map[uint16]frame
	next        uint16
	synced      bool
	seen, dirty uint
	width       int
	screen      []byte
	tileSize    int
}

func New(w, h, n int, base uint32) (*Decoder, error) {
	return NewWithPreference(w, h, n, base, nil)
}

// NewWithPreference retains the connection's selection across SSRC changes.
func NewWithPreference(w, h, n int, base uint32, preference *h264.Preference) (*Decoder, error) {
	return newDecoder(w, h, n, base, preference.NewHEVC)
}

func newDecoder(w, h, n int, base uint32, open func(int, int) (h264.Decoder, error)) (*Decoder, error) {
	if !h264.ValidSize(w, h) || n < 1 || n > 4 || n > h {
		return nil, errors.New("unsupported Apple video layout")
	}
	rows := (h + n - 1) / n
	if (n-1)*rows >= h {
		return nil, errors.New("invalid band height")
	}
	reopen := func() (h264.Decoder, error) { return open(w, rows) }
	codec, err := reopen()
	if err != nil {
		return nil, err
	}
	// Decode straight into the composed screen. Only the final strip can
	// extend past its visible rows. Reserve room for that padding.
	size := w * rows * 4
	return &Decoder{
		width: w, base: base, bound: n > 1 && base != 0, bands: make([]band, n),
		codec: codec, reopen: reopen, pending: make(map[uint16]frame),
		screen: make([]byte, w*h*4, n*size), tileSize: size,
	}, nil
}

func (d *Decoder) Close() { d.codec.Close() }

func (d *Decoder) reset() {
	clear(d.bands)
	clear(d.pending)
	d.synced = false
	d.seen, d.dirty = 0, 0
}

func (d *Decoder) Backend() string { return h264.Backend(d.codec) }

// Publish transfers a completed picture to the display. Call after Push
// returns pixels, with exclusive access to the previous display buffer.
// Full frames exchange buffers. For dependent bands, keep a private canvas
// and copy only modified strips, excluding any padding in the last strip.
func (d *Decoder) Publish(previous []byte) ([]byte, image.Rectangle) {
	stride := d.width * 4
	if len(previous) != len(d.screen) {
		previous = make([]byte, len(d.screen))
		d.dirty = (1 << len(d.bands)) - 1
	}
	if len(d.bands) == 1 {
		next := d.screen
		d.screen = previous
		return next, image.Rect(0, 0, d.width, len(next)/stride)
	}
	var changed image.Rectangle
	for i := range d.bands {
		if d.dirty&(1<<i) == 0 {
			continue
		}
		start := i * d.tileSize
		end := min(start+d.tileSize, len(d.screen))
		copy(previous[start:end], d.screen[start:end])
		changed = changed.Union(image.Rect(0, start/stride, d.width, end/stride))
	}
	d.dirty = 0
	return previous, changed
}

// Push returns borrowed BGRX pixels valid until Publish or the next Push. On a gap,
// discard incomplete pictures and wait for a fresh random access point.
func (d *Decoder) Push(p *rtp.Packet) ([]byte, error) {
	if p.PayloadType != 100 {
		return nil, nil
	}
	// A single stream's actual SSRC can differ from the one advertised.
	if !d.bound {
		d.base, d.bound = p.SSRC, true
	} else if len(d.bands) == 1 && p.SSRC != d.base {
		// Adopt a replacement stream only at a fresh VPS or random access
		// point. Never decode it using the previous stream's references.
		var head band
		if head.add(p) != nil || !head.vps && !head.intra {
			return nil, nil
		}
		fresh, err := d.reopen()
		if err != nil {
			return nil, err
		}
		d.codec.Close()
		d.reset()
		d.codec, d.base, d.bands[0] = fresh, p.SSRC, head
		return d.finish(0, p.Marker)
	}
	i := int(p.SSRC - d.base)
	if i < 0 || i >= len(d.bands) {
		return nil, nil
	}
	b := &d.bands[i]
	if b.initialized && int16(p.SequenceNumber-b.next) < 0 {
		return nil, nil // late retransmission
	}
	gap := b.initialized && (p.SequenceNumber != b.next ||
		(b.picture || b.fragment != 0) && p.Timestamp != b.timestamp)
	if gap {
		d.reset()
	} else if !b.initialized && !d.synced && len(p.Payload) >= 3 &&
		p.Payload[0]>>1&63 == fragmentation && p.Payload[2]&128 == 0 {
		// Joining mid-FU or draining a damaged picture. A long tail of
		// fragments must not trigger a keyframe request for every packet.
		return nil, nil
	}
	if err := b.add(p); err != nil {
		d.reset()
		return nil, err
	}
	if gap && (i != 0 || !b.intra) {
		// The packet exposing the gap may itself contain fresh VPS/SPS/PPS.
		if b.picture || i != 0 {
			d.reset()
		}
		return nil, ErrLost
	}
	return d.finish(i, p.Marker)
}

func (d *Decoder) finish(i int, marker bool) ([]byte, error) {
	b := &d.bands[i]
	if !marker || !b.picture {
		return nil, nil
	}
	data, don, intra := b.data, b.don, b.intra
	*b = band{next: b.next, initialized: true}
	out, err := d.submit(i, data, don, intra)
	if err != nil {
		d.reset()
	}
	return out, err
}

func (d *Decoder) submit(i int, data []byte, don uint16, intra bool) ([]byte, error) {
	if intra && i == 0 {
		d.next, d.synced, d.seen, d.dirty = don, true, 0, 0
		// Other bands can finish before the base IDR. Keep only pictures
		// immediately following it, including across a 16-bit DON wrap.
		for k := range d.pending {
			if k == don || k-don >= reorderWindow {
				delete(d.pending, k)
			}
		}
	}
	if len(d.bands) == 1 {
		if !d.synced {
			return nil, nil
		}
		// Single-band encoders may count NAL units instead of pictures.
		if err := d.codec.Decode(data, d.screen); err != nil {
			return nil, err
		}
		d.bands[0].data = data[:0]
		return d.screen, nil
	}
	if !d.synced && (i == 0 || len(d.pending) >= reorderWindow-1) {
		return nil, nil
	}
	if _, duplicate := d.pending[don]; duplicate || d.synced && don-d.next >= reorderWindow {
		return nil, ErrLost
	}
	d.pending[don] = frame{i, data}
	var out []byte
	for d.synced {
		f, ok := d.pending[d.next]
		if !ok {
			break
		}
		delete(d.pending, d.next)
		d.next++
		start := f.index * d.tileSize
		end := start + d.tileSize
		if err := d.codec.Decode(f.bytes, d.screen[start:end:end]); err != nil {
			return nil, err
		}
		d.seen |= 1 << f.index
		d.dirty |= 1 << f.index
		if d.seen == (1<<len(d.bands))-1 {
			out = d.screen[:len(d.screen):len(d.screen)]
		}
	}
	return out, nil
}
