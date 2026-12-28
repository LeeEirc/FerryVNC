package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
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
	// Order state changes and reply snapshots through queue admission.
	// UI capability checks take only Mutex, never this potentially slow lock.
	order          sync.Mutex
	extended, utf8 bool
	text           string
	replies        *clipboardQueue // set before Receive starts
}

func (c *Conn) UTF8Clipboard() bool {
	if c.negotiated.KasmVNC {
		return true
	}
	c.clip.Lock()
	defer c.clip.Unlock()
	return c.clip.utf8
}

func (c *Conn) ClipboardFits(text string) bool {
	if c.negotiated.KasmVNC {
		return len(text) <= maxText && utf8.ValidString(text)
	}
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
	if c.negotiated.KasmVNC {
		return c.sendKasmClipboard(text)
	}
	c.clip.order.Lock()
	c.clip.Lock()
	if !c.clip.fits(text) {
		c.clip.Unlock()
		c.clip.order.Unlock()
		return ErrClipboardUnsupported
	}
	extended, unicode := c.clip.extended, c.clip.utf8
	if extended {
		c.clip.text = text
	}
	c.clip.Unlock()
	if q := c.clip.replies; extended && q != nil {
		done := make(chan error, 1)
		err := q.enqueue(clipboardReply{flags: clipNotify | clipText, count: 1, done: done})
		c.clip.order.Unlock()
		if err != nil {
			return err
		}
		// Keep a following paste behind this announcement, without holding
		// up the reader while the writer drains earlier replies.
		return <-done
	}
	c.clip.order.Unlock()
	if extended {
		return c.send(clipAction(clipNotify|clipText, nil))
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
func clipAction(flags uint32, data []byte) []byte {
	b := binary.BigEndian.AppendUint32([]byte{6, 0, 0, 0}, uint32(-4-len(data)))
	b = binary.BigEndian.AppendUint32(b, flags)
	return append(b, data...)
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
	if flags>>24 == clipProvide>>24 {
		if !hasText {
			return nil, nil
		}
		text, err := unpackText(data)
		if err != nil {
			return nil, err
		}
		return ClipboardEvent{Text: text}, nil
	}
	c.clip.order.Lock()
	defer c.clip.order.Unlock()
	if flags&clipCaps != 0 {
		if len(data) != 4*bits.OnesCount16(uint16(flags)) {
			return nil, invalid("clipboard capabilities")
		}
		extended := hasText && flags&clipNotify != 0 && flags&clipProvide != 0
		// LibVNCServer's 3.6 file-transfer mode can accept UTF-8 CutText
		// even though its capability set omits Notify.
		legacyUTF8 := c.AdvertisedMinor() == 6 && flags == 0x17000001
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
	}
	return nil, nil
}

func (r clipboardReply) encode() ([]byte, error) {
	if r.flags&clipCaps != 0 {
		return clipAction(r.flags, make([]byte, 4)), nil
	}
	if r.flags&clipProvide == 0 {
		return clipAction(r.flags, nil), nil
	}
	text := r.text
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n") + "\x00"
	if len(text) > maxText {
		return nil, invalid("clipboard text too large")
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	binary.Write(z, binary.BigEndian, uint32(len(text)))
	io.WriteString(z, text)
	if err := z.Close(); err != nil {
		return nil, err
	}
	if b.Len() > maxText-4 {
		return nil, invalid("extended clipboard too large")
	}
	return clipAction(r.flags, b.Bytes()), nil
}

func unpackText(data []byte) (string, error) {
	// TigerVNC flushes each Provide without closing the zlib stream. Use
	// a fresh inflater per message so a real end still verifies Adler-32.
	var inflater blockInflater
	var stream zStream
	var raw []byte
	err := inflater.block(bufio.NewReader(bytes.NewReader(data)), len(data), &stream, func(src *bufio.Reader) (err error) {
		// block rejects any decompressed bytes left beyond this limit.
		raw, err = io.ReadAll(io.LimitReader(src, maxText+4))
		return err
	})
	if err != nil || len(raw) < 4 {
		return "", invalid("clipboard payload")
	}
	if !stream.ended && !bytes.HasSuffix(data, []byte{0, 0, 0xff, 0xff}) {
		return "", invalid("missing clipboard sync flush")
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
