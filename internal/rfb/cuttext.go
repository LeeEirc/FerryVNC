package rfb

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"strings"
	"sync"
	"unicode/utf8"
)

// ErrClipboardUnsupported means no bytes were sent. The connection is still usable.
var ErrClipboardUnsupported = errors.New("rfb: clipboard text exceeds negotiated capabilities")

const (
	maxText     = 16 << 20
	clipText    = 1
	clipCaps    = 1 << 24
	clipRequest = 1 << 25
	clipPeek    = 1 << 26
	clipNotify  = 1 << 27
	clipProvide = 1 << 28
)

type clipboard struct {
	sync.Mutex
	extended, utf8 bool
	text           string
	replies        chan clipboardReply // set before Receive starts
	pendingBytes   int
}

type clipboardReply struct {
	flags uint32
	text  string // snapshot for Provide only
}

// ClipboardWriter enables asynchronous replies. Call once before Receive and
// run the returned worker for the life of the connection. A single worker
// preserves reply order without waiting for input or upload writes in Receive.
func (c *Conn) ClipboardWriter(ctx context.Context, onError func(error)) func() {
	replies := make(chan clipboardReply, 32)
	c.clip.replies = replies
	return func() {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case reply := <-replies:
				err := c.sendClipboardReply(reply)
				c.clip.Lock()
				c.clip.pendingBytes -= len(reply.text)
				c.clip.Unlock()
				if err != nil {
					onError(err)
					return
				}
			}
		}
	}
}

func (c *Conn) replyClipboard(flags uint32, text string) error {
	reply := clipboardReply{flags: flags, text: text}
	if c.clip.replies == nil {
		return c.sendClipboardReply(reply)
	}
	// Bound both the number of messages and the text retained by pending
	// requests. Never silently discard a reply or block the only reader.
	c.clip.Lock()
	defer c.clip.Unlock()
	if c.clip.pendingBytes+len(text) <= 2*maxText {
		select {
		case c.clip.replies <- reply:
			c.clip.pendingBytes += len(text)
			return nil
		default:
		}
	}
	return errors.New("rfb: clipboard reply queue full")
}

func (c *Conn) sendClipboardReply(reply clipboardReply) error {
	if reply.flags&clipCaps != 0 {
		return c.clipAction(reply.flags, make([]byte, 4))
	}
	if reply.flags&clipProvide != 0 {
		return c.provide(reply.text)
	}
	return c.clipAction(reply.flags, nil)
}

func (c *Conn) UTF8Clipboard() bool {
	c.clip.Lock()
	defer c.clip.Unlock()
	return c.clip.utf8
}

func (c *Conn) ClipboardFits(text string) bool {
	c.clip.Lock()
	defer c.clip.Unlock()
	return c.clip.fits(text)
}

// An extended request expands LF to CRLF, adds a NUL and wraps the text
// in zlib, which can grow for incompressible data.
func (clip *clipboard) fits(text string) bool {
	if len(text) > maxText {
		return false
	}
	if !clip.extended || len(text) < maxText/3 {
		return true
	}
	return len(text)+strings.Count(text, "\n")-strings.Count(text, "\r\n")+1 <= maxText-(64<<10)
}

func (c *Conn) SetClipboard(text string) error {
	c.clip.Lock()
	if !c.clip.fits(text) {
		c.clip.Unlock()
		return ErrClipboardUnsupported
	}
	extended, unicode := c.clip.extended, c.clip.utf8
	if extended {
		c.clip.text = text
	}
	c.clip.Unlock()
	if extended {
		return c.clipAction(clipNotify|clipText, nil)
	}
	buf := make([]byte, 8, len(text)+8)
	buf[0] = 6
	if unicode {
		buf = append(buf, text...)
	} else {
		for _, ch := range text {
			if ch > 255 {
				return ErrClipboardUnsupported
			}
			buf = append(buf, byte(ch))
		}
	}
	binary.BigEndian.PutUint32(buf[4:], uint32(len(buf)-8))
	return c.send(buf)
}

// Negative lengths select the Extended Clipboard wire format. The length
// counts the four bytes of flags as well as any action payload.
func (c *Conn) clipAction(flags uint32, data []byte) error {
	if len(data) > maxText-4 {
		return invalid("extended clipboard too large")
	}
	b := binary.BigEndian.AppendUint32([]byte{6, 0, 0, 0}, uint32(-4-len(data)))
	b = binary.BigEndian.AppendUint32(b, flags)
	return c.send(append(b, data...))
}

func (c *Conn) cutText() (Event, error) {
	var header [7]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return nil, err
	}
	n := int32(binary.BigEndian.Uint32(header[3:]))
	if n > maxText || n < -maxText {
		return nil, invalid("clipboard size %d", n)
	}
	count := n
	if n < 0 {
		count = -n
	}
	data := make([]byte, count)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return nil, err
	}
	if n < 0 {
		if len(data) < 4 {
			return nil, invalid("missing clipboard flags")
		}
		return c.clipMessage(binary.BigEndian.Uint32(data), data[4:])
	}

	if c.UTF8Clipboard() && utf8.Valid(data) {
		return ClipboardEvent{Text: string(data)}, nil
	}
	var out strings.Builder
	out.Grow(len(data))
	for _, ch := range data {
		out.WriteRune(rune(ch))
	}
	return ClipboardEvent{Text: out.String()}, nil
}

func (c *Conn) clipMessage(flags uint32, data []byte) (Event, error) {
	hasText := flags&clipText != 0
	if flags&clipCaps != 0 {
		if len(data) != 4*bits.OnesCount16(uint16(flags)) {
			return nil, invalid("clipboard capabilities")
		}
		extended := hasText && flags&clipNotify != 0 && flags&clipProvide != 0
		// LibVNCServer's 3.6 file-transfer mode can accept UTF-8 CutText
		// even though its capability set omits Notify.
		legacyUTF8 := c.minor == 6 && flags == 0x17000001
		c.clip.Lock()
		c.clip.extended, c.clip.utf8 = extended, extended || legacyUTF8
		c.clip.Unlock()
		return nil, c.replyClipboard(clipCaps|clipRequest|clipPeek|clipNotify|clipProvide|clipText, "")
	}
	c.clip.Lock()
	text := c.clip.text
	c.clip.Unlock()
	switch flags >> 24 {
	case clipPeek >> 24:
		if text != "" {
			return nil, c.replyClipboard(clipNotify|clipText, "")
		}
		return nil, c.replyClipboard(clipNotify, "")
	case clipNotify >> 24:
		if hasText {
			return nil, c.replyClipboard(clipRequest|clipText, "")
		}
	case clipRequest >> 24:
		if hasText {
			// Capture the text at request time and compress it on the writer.
			return nil, c.replyClipboard(clipProvide|clipText, text)
		}
	case clipProvide >> 24:
		if hasText {
			text, err := unpackText(data)
			if err != nil {
				return nil, err
			}
			return ClipboardEvent{Text: text}, nil
		}
	}
	return nil, nil
}

func (c *Conn) provide(text string) error {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n") + "\x00"
	if len(text) > maxText {
		return invalid("clipboard text too large")
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	binary.Write(z, binary.BigEndian, uint32(len(text)))
	io.WriteString(z, text)
	if err := z.Close(); err != nil {
		return err
	}
	return c.clipAction(clipProvide|clipText, b.Bytes())
}

func unpackText(data []byte) (string, error) {
	z, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", invalid("clipboard compression: %v", err)
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, maxText+5))
	if err != nil || len(raw) < 4 || len(raw) > maxText+4 {
		return "", invalid("clipboard payload")
	}
	// Text is the first format. Other formats, if present, follow it.
	n := binary.BigEndian.Uint32(raw)
	if n == 0 || n > uint32(len(raw)-4) {
		return "", invalid("clipboard text length %d", n)
	}
	value := raw[4 : 4+n]
	if value[n-1] != 0 || !utf8.Valid(value) {
		return "", invalid("expected NUL-terminated UTF-8")
	}
	return strings.ReplaceAll(string(value[:n-1]), "\r\n", "\n"), nil
}
