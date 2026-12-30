package control

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	desktopSize    = -223
	mediaStream    = 1010
	encryptionInfo = 1103
	cursorImage    = 1104
	displayLayout  = 1105
	vendorKeysyms  = 1107
	inputSource    = 1109
	deviceInfo     = 1110
)

func readBody(r io.Reader, size uint16) ([]byte, error) {
	b := make([]byte, size)
	_, err := io.ReadFull(r, b)
	return b, err
}

func skip(r io.Reader, n uint32) error {
	if n > 16<<20 {
		return fmt.Errorf("%w: oversized control message", ErrUnsupported)
	}
	_, err := io.CopyN(io.Discard, r, int64(n))
	return err
}

// Status messages and the initial 1010/1011 announcements may interleave
// with the switch to records. Read exactly through the update containing
// EncryptionInfo so a coalesced first encrypted record stays untouched.
func (c *Client) readInitialKey() error {
	conn := c.wire.conn
	var header [4]byte
	var key [36]byte
	for budget := 64; budget > 0; budget-- {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		count := int(binary.BigEndian.Uint16(header[2:]))
		switch {
		case header[0] == 0x14:
			if err := skip(conn, uint32(count)); err != nil {
				return err
			}
			continue
		case header == [4]byte{0, 74, 0, 1}:
			// Choosing another user's console requires an explicit decision.
			return fmt.Errorf("%w: Apple session selection required", ErrUnsupported)
		case header[0] != 0 || count > budget:
			return fmt.Errorf("%w: unexpected encryption prelude", ErrAuth)
		}
		budget -= count
		haveKey := false
		for range count {
			var rect [12]byte
			if _, err := io.ReadFull(conn, rect[:]); err != nil {
				return err
			}
			switch binary.BigEndian.Uint32(rect[8:]) {
			case encryptionInfo:
				if haveKey || binary.BigEndian.Uint64(rect[:]) != 0 {
					return ErrAuth
				}
				if _, err := io.ReadFull(conn, key[:]); err != nil {
					return err
				}
				haveKey = true
			case mediaStream, 1011:
				var prefix [2]byte
				if _, err := io.ReadFull(conn, prefix[:]); err != nil {
					return err
				}
				data, err := readBody(conn, binary.BigEndian.Uint16(prefix[:]))
				if err != nil {
					return err
				}
				// Only a ports notice can precede an encrypted offer.
				if binary.BigEndian.Uint32(rect[8:]) == mediaStream && len(data) >= 20 && binary.BigEndian.Uint16(data) == 1 {
					c.announcement = data
				}
			default:
				return fmt.Errorf("%w: unexpected encryption rectangle", ErrAuth)
			}
		}
		if haveKey {
			return c.wire.rotate(key[:])
		}
	}
	return fmt.Errorf("%w: missing Apple encryption setup", ErrAuth)
}

// ReadMedia returns one MediaStream payload without the rectangle header
// and length prefix. Empty updates, status notifications, and metadata
// can occur between an announcement and the response to an offer.
func (c *Client) ReadMedia() ([]byte, error) {
	if data := c.announcement; data != nil {
		c.announcement = nil
		return data, nil
	}
	r := &c.wire
	var b [16]byte
	for {
		if c.remaining > 0 {
			c.remaining--
			if _, err := io.ReadFull(r, b[:12]); err != nil {
				return nil, err
			}
			code := int32(binary.BigEndian.Uint32(b[8:]))
			payload, err := c.rectangle(code, b[:12])
			if err != nil || payload != nil {
				return payload, err
			}
			continue
		}
		if _, err := io.ReadFull(r, b[:1]); err != nil {
			return nil, err
		}
		switch b[0] {
		case 2: // Bell
			continue
		case 0, 0x14, 0x1c: // FramebufferUpdate, MiscStatus, MediaStreamOptions
			if _, err := io.ReadFull(r, b[1:4]); err != nil {
				return nil, err
			}
			size := binary.BigEndian.Uint16(b[2:])
			switch b[0] {
			case 0:
				c.remaining = int(size)
			case 0x14:
				if err := skip(r, uint32(size)); err != nil {
					return nil, err
				}
			case 0x1c:
				return readBody(r, size)
			}
		case 3, 0x1f: // ServerCutText or Apple pasteboard
			end := 8
			if b[0] == 0x1f {
				end = 16
			}
			if _, err := io.ReadFull(r, b[1:end]); err != nil {
				return nil, err
			}
			if err := skip(r, binary.BigEndian.Uint32(b[end-4:])); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%w: server message %#x", ErrUnsupported, b[0])
		}
	}
}

func (c *Client) rectangle(code int32, header []byte) ([]byte, error) {
	r := &c.wire
	switch code {
	case 0: // Some peers also send the single Raw pixel requested by arm.
		if c.pixelBytes == 0 || binary.BigEndian.Uint64(header) != 0x0000000000010001 {
			return nil, fmt.Errorf("%w: unexpected Apple raw framebuffer", ErrUnsupported)
		}
		return nil, skip(r, uint32(c.pixelBytes))
	case mediaStream, displayLayout, vendorKeysyms, inputSource, deviceInfo:
		var prefix [2]byte
		if _, err := io.ReadFull(r, prefix[:]); err != nil {
			return nil, err
		}
		data, err := readBody(r, binary.BigEndian.Uint16(prefix[:]))
		if err != nil || code == mediaStream {
			return data, err
		}
		if code == displayLayout {
			if len(data) < 10 {
				return nil, ErrUnsupported
			}
			// Skip the version and logical dimensions. Retina backing
			// pixels can change independently of the logical desktop.
			return nil, c.resize(data[6:10])
		}
	case desktopSize:
		return nil, c.resize(header[4:8])
	case encryptionInfo:
		var data [36]byte
		if _, err := io.ReadFull(r, data[:]); err != nil {
			return nil, err
		}
		return nil, r.rotate(data[:])
	case cursorImage:
		var data [8]byte
		if _, err := io.ReadFull(r, data[:]); err != nil {
			return nil, err
		}
		return nil, skip(r, binary.BigEndian.Uint32(data[4:]))
	case -224: // LastRect
		c.remaining = 0
	default:
		return nil, fmt.Errorf("%w: unexpected encoding %d", ErrUnsupported, code)
	}
	return nil, nil
}

func (c *Client) resize(size []byte) error {
	w, h := int(binary.BigEndian.Uint16(size)), int(binary.BigEndian.Uint16(size[2:]))
	// A display transition can report a temporary empty desktop. Both
	// DesktopSize and AppleDisplayLayout can then report the same size.
	if w == 0 || h == 0 || w > (64<<20)/h || c.backing == [2]int{w, h} {
		return nil
	}
	c.backing = [2]int{w, h}
	if c.OnResize != nil {
		return c.OnResize(w, h)
	}
	return nil
}
