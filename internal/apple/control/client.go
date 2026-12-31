// Package control implements the authenticated Apple 3.889 control stream
// for high-performance Screen Sharing. Media transport is negotiated separately.
package control

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

var (
	ErrUnsupported = errors.New("Apple high-performance screen sharing unavailable")
	ErrAuth        = errors.New("Apple screen sharing authentication failed")
)

// Width, Height and Name are the immutable ServerInit values. ReadMedia
// has one reader and may run concurrently with Write.
type Client struct {
	Width, Height int
	Name          string
	// Set OnResize before the first ReadMedia. It is called by the reader
	// when the pixel dimensions change, and may send a new media offer.
	OnResize func(width, height int) error
	// OnLayout follows OnResize when the canvas changes. Register before
	// ReadMedia. A nil list clears stale screen crops on a new canvas or
	// when the server does not provide usable screen bounds.
	OnLayout func(width, height int, screens []Screen) error
	// OnClipboard runs on the control reader. Manual fetches return
	// directly to their caller and never publish an automatic update.
	OnClipboard func(text string)
	Clipboard   ClipboardCapabilities

	wire         records
	pasteboard   pasteboard
	remaining    int
	viewOnly     bool
	announcement []byte
	backing      [2]int
	screens      []Screen
	pixelBytes   int
}

const securitySRP = 36

// Open takes an established stream positioned just after "RFB 003.889\n".
// The caller owns handshake deadlines and connection lifetime. Only ErrUnsupported is
// a signal to retry using standard RFB.
func Open(conn net.Conn, credentials func() (string, string, error), width, height int, viewOnly bool) (*Client, error) {
	return OpenDisplays(conn, credentials, width, height, viewOnly, 1)
}

// OpenDisplays requests one (0 or 1) or two virtual displays. Width and
// height specify each display's mode, independent of the aggregate backing
// dimensions reported by the host.
func OpenDisplays(conn net.Conn, credentials func() (string, string, error), width, height int, viewOnly bool, displays int) (*Client, error) {
	if displays < 0 || displays > 2 {
		return nil, fmt.Errorf("%w: invalid display count %d", ErrUnsupported, displays)
	}
	displays = max(1, displays)
	if err := writeAll(conn, []byte("RFB 003.889\n")); err != nil {
		return nil, err
	}
	var count [1]byte
	if _, err := io.ReadFull(conn, count[:]); err != nil {
		return nil, err
	}
	if count[0] == 0 {
		return nil, ErrAuth
	}
	choices := make([]byte, count[0])
	if _, err := io.ReadFull(conn, choices); err != nil {
		return nil, err
	}
	if bytes.IndexByte(choices, securitySRP) < 0 {
		return nil, ErrUnsupported
	}
	if credentials == nil {
		return nil, ErrAuth
	}
	user, password, err := credentials()
	if err != nil {
		return nil, err
	}
	if err := writeAll(conn, []byte{securitySRP}); err != nil {
		return nil, err
	}
	key, err := signIn(conn, user, password)
	if err != nil {
		if errors.Is(err, ErrAuth) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrAuth, err)
	}

	c := &Client{viewOnly: viewOnly}
	c.wire.conn = conn
	c.wire.wrap, err = aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	if err := c.initialize(); err != nil {
		return nil, err
	}
	config := c.displayConfig(width, height, displays)
	if config == nil {
		return nil, ErrUnsupported
	}
	// Apple can attach an initial port announcement to EncryptionInfo.
	// Advertise the encodings before the switch, and repeat the list in
	// the protected session. Only send display configuration, input and
	// media key material once encryption is active.
	encodings := []int32{mediaStream, desktopSize, displayLayout, deviceInfo}
	list := binary.BigEndian.AppendUint16([]byte{2, 0}, uint16(len(encodings)))
	for _, code := range encodings {
		list = binary.BigEndian.AppendUint32(list, uint32(code))
	}
	if err := writeAll(conn, append(prelude(c.viewOnly), list...)); err != nil {
		return nil, err
	}
	if err := c.readInitialKey(); err != nil {
		return nil, err
	}
	if err := writeAll(conn, []byte{0x12, 0, 0, 2, 0, 1, 0, 0}); err != nil {
		return nil, err
	}
	if _, err := c.wire.send(config); err != nil {
		return nil, err
	}
	if _, err := c.wire.send(list); err != nil {
		return nil, err
	}
	if err := c.arm(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) initialize() error {
	conn := c.wire.conn
	if err := writeAll(conn, []byte{0xc1}); err != nil {
		return err
	}
	var init [24]byte
	if _, err := io.ReadFull(conn, init[:]); err != nil {
		return err
	}
	c.Width, c.Height = int(binary.BigEndian.Uint16(init[:])), int(binary.BigEndian.Uint16(init[2:]))
	c.backing = [2]int{c.Width, c.Height}
	switch init[4] {
	case 8, 16, 32:
		c.pixelBytes = int(init[4]) / 8
	}
	nameSize := binary.BigEndian.Uint32(init[20:])
	if nameSize > 1<<20 {
		return ErrUnsupported
	}
	name := make([]byte, nameSize)
	if _, err := io.ReadFull(conn, name); err != nil {
		return err
	}
	// Extended ServerInit embeds two reserved bytes, flags and a 128-bit
	// supported-command mask before the desktop name.
	if len(name) >= 22 && name[0] == 0 && name[1] == 0 {
		flags := binary.BigEndian.Uint32(name[2:])
		if flags&2 == 0 {
			c.viewOnly = true
		}
		if flags&0x10 != 0 {
			supports := func(cmd byte) bool { return name[6+cmd/8]&(0x80>>(cmd%8)) != 0 }
			if !supports(0x1c) {
				return ErrUnsupported
			}
			c.Clipboard = clipboardCapabilities(supports, c.viewOnly)
		}
		name = name[22:]
	}
	c.Name = strings.TrimRight(string(name), "\x00")
	return nil
}

func prelude(viewOnly bool) []byte {
	// ViewerInfo v1, the screen-sharing application class, two version
	// triples, and an MSB-first mask of accepted viewer commands.
	b := []byte{0x21, 0, 0, 62, 0, 1}
	for _, v := range []uint32{2, 6, 1, 0, 15, 0, 0} {
		b = binary.BigEndian.AppendUint32(b, v)
	}
	var mask [32]byte
	for _, bit := range []int{0, 2, 3, 20, 30, 31, 32, 35, 81} {
		mask[bit/8] |= 0x80 >> (bit % 8)
	}
	b = append(b, mask[:]...)
	b = append(b, 0x12, 0, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1) // negotiate AES-128
	mode := byte(1)
	if viewOnly {
		mode = 0
	}
	return append(b, 0x0a, 0, 0, mode)
}

// Wake the TCP metadata sender without subscribing to a second, continuous
// desktop stream. AutoFrameBufferUpdate (0x09) can enable full-screen pixels
// even after the server has switched to UDP media.
func (c *Client) arm() error {
	_, err := c.wire.send([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1})
	return err
}

// StartStreaming enables per-message write deadlines after the caller
// has cleared the connection's handshake deadline.
func (c *Client) StartStreaming() {
	c.wire.txMu.Lock()
	c.wire.streaming = true
	c.wire.txMu.Unlock()
}

// Write accepts ordinary RFB input and complete MediaStreamOptions offers.
func (c *Client) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.viewOnly && (p[0] == 4 || p[0] == 5 || p[0] == 6 || p[0] == 0x1f) {
		return len(p), nil
	}
	if p[0] == 5 && len(p) == 6 {
		// Apple uses bit 1 for the right button and bit 2 for the middle.
		b := bytes.Clone(p)
		b[1] = p[1]&^6 | (p[1]&2)<<1 | (p[1]&4)>>1
		return c.wire.send(b)
	}
	n, err := c.wire.send(p)
	if err == nil && p[0] == 0x1c {
		err = c.arm()
	}
	return n, err
}
