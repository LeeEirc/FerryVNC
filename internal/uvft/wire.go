// Package uvft implements the legacy file transfer subset shared by x11vnc and WinVNC.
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
	unicodeDir  bool // WinVNC's 0x8000 bit in little-endian contentParam
	oversized   bool // successful download header exceeding MaxSize
	Size        uint32
	Data        []byte
}

// ReadServer is an rfb.Config.ReadExtension callback. Treat a framing error
// as fatal for this connection. Never read the underlying net.Conn separately.
func ReadServer(typ byte, r io.Reader) (rfb.Event, error) {
	return readServer(typ, r, false)
}

// ReadUltraServer reads WinVNC file transfers after Type 17 negotiation,
// without the FTProtocolVersion extension.
func ReadUltraServer(typ byte, r io.Reader) (rfb.Event, error) {
	return readServer(typ, r, true)
}

func readServer(typ byte, r io.Reader, ultra bool) (rfb.Event, error) {
	if typ != messageType {
		return nil, fmt.Errorf("%w: unexpected message %d", rfb.ErrProtocol, typ)
	}
	var h [11]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	m := Message{Kind: h[0], Param: h[1], Size: binary.BigEndian.Uint32(h[3:7])}
	m.unicodeDir = ultra && m.Kind == DirectoryEntry && h[2]&0x80 != 0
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
	// WinVNC always sends the uncounted high word, using two all-ones
	// words for failure. LibVNCServer omits the high word on failure.
	if m.Kind == Header && (ultra || m.Size != Failure) {
		var high uint32
		if err := binary.Read(r, binary.BigEndian, &high); err != nil {
			return nil, err
		}
		// A complete header is still a valid RFB frame. Let the file worker
		// reject unsupported sizes without terminating the desktop reader.
		m.oversized = high != 0
		if m.Size == Failure {
			m.oversized = high != Failure
		}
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
	if m.Kind == DirectoryRequest && m.unicodeDir {
		out[3] = 0x80
	}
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
