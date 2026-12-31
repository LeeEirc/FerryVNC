package h264

import "bytes"

// Backend identifies the decoder that produced the last successful picture.
// A device handle alone does not establish that a GPU has decoded a frame.
func Backend(d Decoder) string {
	if named, ok := d.(interface{ backendName() string }); ok {
		return named.backendName()
	}
	return ""
}

// A driver may accept a device and still reject a profile, a new resolution
// or a later surface. Give software a chance to reconstruct the references
// from the last independently decodable access unit, without running two
// decoders in steady state. Stop retaining history for unbounded GOPs.
type accelerated struct {
	current            Decoder
	software, hardware func() (Decoder, error)
	preference         *Preference
	avc, gpu           bool
	pixels             int
	history            [][]byte
	historyLost        bool
	size               int
}

func (d *accelerated) backendName() string { return Backend(d.current) }

func (d *accelerated) Close() {
	if d.current != nil {
		d.current.Close()
		d.current = nil
	}
	d.history = nil
}

// Only replace an existing decoder on an independent picture. A failed
// device probe leaves the live software decoder and its references intact.
func (d *accelerated) enable() bool {
	next, err := d.hardware()
	if err != nil {
		d.preference.failed(d.avc)
		return false
	}
	if d.current != nil {
		d.current.Close()
	}
	d.current, d.gpu = next, true
	return true
}

func (d *accelerated) Decode(src, dst []byte) error {
	if d.current == nil || len(src) == 0 || len(src) > MaxPayload || len(dst) != d.pixels*4 {
		return errFrame
	}
	if !d.gpu && !d.preference.canTry(d.avc) {
		return d.current.Decode(src, dst)
	}
	key := independent(src, d.avc)
	if !d.gpu && (!key || !d.enable()) {
		return d.current.Decode(src, dst)
	}
	if key {
		clear(d.history)
		d.history = d.history[:0]
		d.historyLost = false
		d.size = 0
	}
	switchToSoftware := key && d.preference.software.Load()
	if !switchToSoftware && d.current.Decode(src, dst) == nil {
		// Across active RFB rectangles the byte cap also scales with
		// their combined pixel budget. Never retain a caller's buffer.
		if len(d.history) >= 90 || d.size+len(src) > min(d.pixels*4, 8<<20) {
			d.history = nil
			d.historyLost = true
		} else if key || len(d.history) != 0 {
			d.history = append(d.history, bytes.Clone(src))
			d.size += len(src)
		}
		return nil
	}
	if !switchToSoftware {
		d.preference.failed(d.avc)
	}
	d.current.Close()
	d.current, d.gpu = nil, false
	// After evicting an AVC GOP, software cannot reconstruct a dependent
	// picture. Let RFB request ordinary pixels instead of decoding it with
	// missing references. A fresh keyframe above always starts a new GOP.
	if d.avc && d.historyLost {
		return ErrUnavailable
	}
	sw, err := d.software()
	history := d.history
	d.history, d.size = nil, 0
	if err != nil {
		return err
	}
	d.current = sw
	for _, frame := range history {
		if err := sw.Decode(frame, dst); err != nil {
			return err
		}
	}
	return sw.Decode(src, dst)
}

// Parameter sets must precede the first slice. Match both three- and
// four-byte Annex B delimiters, including multi-picture H.264 rectangles.
func independent(b []byte, avc bool) bool {
	var sps, pps, vps bool
	for {
		i := bytes.Index(b, []byte{0, 0, 1})
		if i < 0 || i+3 >= len(b) {
			return false
		}
		b = b[i+3:]
		if avc {
			switch b[0] & 31 {
			case 7:
				sps = true
			case 8:
				pps = true
			case 5:
				return sps && pps
			case 1, 2, 3, 4:
				return false
			}
		} else {
			t := b[0] >> 1 & 63
			switch t {
			case 32:
				vps = true
			case 33:
				sps = true
			case 34:
				pps = true
			}
			if t < 32 {
				return vps && sps && pps && t >= 16 && t <= 21
			}
		}
		b = b[1:]
	}
}
