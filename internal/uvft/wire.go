// Package uvft frames the x11vnc subset of UltraVNC FT v2.
package uvft

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

const (
	messageType               = 7
	DirectoryRequest   byte   = 1
	DirectoryEntry     byte   = 2
	Request            byte   = 3
	Header             byte   = 4
	Block              byte   = 5
	End                byte   = 6
	Abort              byte   = 7
	Offer              byte   = 8
	Accept             byte   = 9
	Command            byte   = 10
	CommandReturn      byte   = 11
	Access             byte   = 14
	Failure            uint32 = 0xffffffff
	BlockSize                 = 8192
	compressedFlag     uint32 = 1
	maxCompressedBlock        = BlockSize + 1024
	maxMetadata               = 4096
)

// Message is a single FT v2 message. Size may be a status, size or compression flag.
type Message struct {
	Kind, Param byte
	oversized   bool // incoming download header with a nonzero high word
	Size        uint32
	Data        []byte
}

// ReadServer is an rfb.Config.ReadExtension callback. Treat a framing error
// as fatal for this connection. Never read the underlying net.Conn separately.
func ReadServer(typ byte, r io.Reader) (rfb.Event, error) {
	if typ != messageType {
		return nil, fmt.Errorf("%w: unexpected message %d", rfb.ErrProtocol, typ)
	}
	var h [11]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	m := Message{Kind: h[0], Param: h[1], Size: binary.BigEndian.Uint32(h[3:7])}
	n := binary.BigEndian.Uint32(h[7:])
	switch m.Kind {
	case Header, Accept, DirectoryEntry, CommandReturn:
		if n > maxMetadata {
			return nil, fmt.Errorf("uvft: metadata length %d", n)
		}
	case Block:
		if !validBlock(m.Size, int(n)) {
			return nil, fmt.Errorf("uvft: unsupported block (flag %d, length %d)", m.Size, n)
		}
	case Abort, End, Access:
		if n != 0 {
			return nil, fmt.Errorf("uvft: unexpected control payload")
		}
	default:
		return nil, fmt.Errorf("uvft: unsupported reply %d", m.Kind)
	}
	m.Data = make([]byte, n)
	if _, err := io.ReadFull(r, m.Data); err != nil {
		return nil, err
	}
	// LibVNCServer follows a successful download header with an uncounted high
	// word. On open failure the next byte belongs to the next RFB message.
	if m.Kind == Header && m.Size != Failure {
		var high uint32
		if err := binary.Read(r, binary.BigEndian, &high); err != nil {
			return nil, err
		}
		// A complete header is still a valid RFB frame. Let the file worker
		// reject unsupported sizes without terminating the desktop reader.
		m.oversized = high != 0
	}
	return m, nil
}

// MarshalClient encodes a client message for x11vnc. The caller handles
// sequencing, remote paths (including the optional time field) and permissions.
func (m Message) MarshalClient() ([]byte, error) {
	return m.marshal(nil)
}

func (m Message) marshal(buf []byte) ([]byte, error) {
	n := len(m.Data)
	switch m.Kind {
	case Offer, Request:
		if n == 0 || n > maxMetadata {
			return nil, fmt.Errorf("uvft: invalid path length")
		}
		if m.Kind == Offer && m.Size == Failure {
			return nil, fmt.Errorf("uvft: reserved file size")
		}
		if m.Kind == Request && m.Size != 0 && m.Size != compressedFlag {
			return nil, fmt.Errorf("uvft: invalid compression flag")
		}
	case Command:
		if (m.Param != 1 && m.Param != 4 && m.Param != 5) || n == 0 || n > maxMetadata || m.Size != 0 {
			return nil, fmt.Errorf("uvft: invalid command")
		}
	case DirectoryRequest:
		if n > maxMetadata {
			return nil, fmt.Errorf("uvft: directory name too long")
		}
	case Header, End, Abort:
		if n != 0 {
			return nil, fmt.Errorf("uvft: unexpected control payload")
		}
	case Block:
		if !validBlock(m.Size, n) {
			return nil, fmt.Errorf("uvft: unsupported block")
		}
	default:
		return nil, fmt.Errorf("uvft: unsupported request %d", m.Kind)
	}
	out := append(buf[:0], make([]byte, 12)...)
	out[0], out[1], out[2] = messageType, m.Kind, m.Param
	binary.BigEndian.PutUint32(out[4:8], m.Size)
	binary.BigEndian.PutUint32(out[8:12], uint32(n))
	out = append(out, m.Data...)
	if m.Kind == Offer {
		out = binary.BigEndian.AppendUint32(out, 0)
	}
	return out, nil
}

// Send writes one complete message under the connection's normal RFB write lock.
func (m Message) Send(c *rfb.Conn) error {
	return m.send(c, nil)
}

func (m Message) send(c *rfb.Conn, buf []byte) error {
	b, err := m.marshal(buf)
	if err != nil {
		return err
	}
	return c.SendExtension(b)
}
