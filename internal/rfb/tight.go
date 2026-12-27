package rfb

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Tight security (type 16) is independent of Tight pixel encoding (7).
// Each capability combines a code, a four-byte vendor and an eight-byte
// signature. Codes alone aren't unique across implementations.
const maxTightCaps = 4096 // At most 64 KiB per list.

type tightCaps []struct {
	Code            uint32
	VendorSignature [12]byte
}

func readTightList(r io.Reader) (tightCaps, error) {
	var count uint32
	if err := binary.Read(r, binary.BigEndian, &count); err != nil {
		return nil, err
	}
	if count > maxTightCaps {
		return nil, invalid("Tight capability count %d", count)
	}
	caps := make(tightCaps, count)
	if err := binary.Read(r, binary.BigEndian, caps); err != nil {
		return nil, err
	}
	return caps, nil
}

func (caps tightCaps) has(code uint32, signature string) bool {
	for _, c := range caps {
		if c.Code == code && string(c.VendorSignature[:]) == signature {
			return true
		}
	}
	return false
}

// Empty lists imply no tunnel or no authentication and require no reply.
// Return the inner method to the normal credential and SecurityResult path.
func (h *handshake) tightAuth() (uint32, error) {
	tunnels, err := readTightList(h.conn)
	if err != nil {
		return 0, err
	}
	if len(tunnels) != 0 {
		if !tunnels.has(0, "TGHTNOTUNNEL") {
			return 0, fmt.Errorf("%w: no supported Tight tunnel", ErrSecurity)
		}
		if err := binary.Write(h.conn, binary.BigEndian, uint32(0)); err != nil {
			return 0, err
		}
	}
	auth, err := readTightList(h.conn)
	if err != nil {
		return 0, err
	}
	h.diag.Tight = make([]uint32, len(auth))
	for i, c := range auth {
		h.diag.Tight[i] = c.Code
	}
	// In this namespace 129 means Unix login, not RA2_256. Only accept
	// the two standard methods and never relax a forced VNC password.
	none := h.cfg.Auth != AuthVNC && (len(auth) == 0 || auth.has(secNone, "STDVNOAUTH__"))
	vnc := auth.has(secVNC, "STDVVNCAUTH_")
	var method uint32
	switch {
	case vnc && (h.cfg.Password != nil || !none):
		method = secVNC
	case none:
		method = secNone
	default:
		return 0, fmt.Errorf("%w: no supported Tight authentication", ErrSecurity)
	}
	if len(auth) != 0 {
		if err := binary.Write(h.conn, binary.BigEndian, method); err != nil {
			return 0, err
		}
	}
	return method, nil
}

// Tight lists optional server messages, client messages, then encodings.
// Only use recognized encoding signatures to order our existing decoders.
// Missing entries do not rule out an encoding on older implementations.
func readTightCapabilities(r io.Reader) (video.Codec, error) {
	var header [4]uint16
	if err := binary.Read(r, binary.BigEndian, &header); err != nil {
		return 0, err
	}
	messages := int(header[0]) + int(header[1])
	n := messages + int(header[2])
	if n > maxTightCaps {
		return 0, invalid("Tight ServerInit capability count %d", n)
	}
	if _, err := io.CopyN(io.Discard, r, int64(messages)*16); err != nil {
		return 0, err
	}
	enc := make(tightCaps, header[2])
	if err := binary.Read(r, binary.BigEndian, enc); err != nil {
		return 0, err
	}
	switch {
	case enc.has(7, "TGHTTIGHT___"):
		return video.Tight, nil
	case enc.has(16, "TRDVZRLE____") || enc.has(16, "STDVZRLE____"):
		return video.ZRLE, nil
	case enc.has(6, "TRDVZLIB____"):
		return video.Zlib, nil
	case enc.has(5, "STDVHEXTILE_"):
		return video.Hextile, nil
	}
	return video.Default, nil
}
