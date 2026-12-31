package control

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	plainTextUTI = "public.utf8-plain-text"
	maxText      = 16 << 20
	maxArchive   = maxText + 64<<10 // include flavor descriptors and zlib overhead
)

// ClipboardCapabilities describes the directions supported by the session.
// Pull requires an explicit fetch. Auto means bidirectional synchronization.
type ClipboardCapabilities struct {
	Send, Receive, Auto, Pull, UTF8 bool
}

func clipboardCapabilities(supports func(byte) bool, viewOnly bool) ClipboardCapabilities {
	legacy, rich, pull := supports(6), supports(0x1f), supports(0x0b)
	send := !viewOnly && (legacy || rich)
	return ClipboardCapabilities{
		Send: send, Receive: legacy || pull, Pull: pull,
		Auto: send && pull && supports(0x15), UTF8: send && rich,
	}
}

// ClipboardMessage wraps validated UTF-8 text as a single pasteboard item.
// Apple flushes each archive as an independent, unfinished zlib stream.
func ClipboardMessage(text string) []byte {
	raw := make([]byte, 4, len(text)+64)
	if len(text) > 0 {
		raw[3] = 1 // one flavor
		raw = binary.BigEndian.AppendUint32(raw, uint32(len(plainTextUTI)))
		raw = append(raw, plainTextUTI...)
		raw = append(raw, make([]byte, 8)...) // reserved, no tags
		raw = binary.BigEndian.AppendUint32(raw, uint32(len(text)))
		raw = append(raw, text...)
	}
	var b bytes.Buffer
	b.Write(make([]byte, 16))
	z := zlib.NewWriter(&b)
	z.Write(raw)
	z.Flush()
	msg := b.Bytes()
	msg[0] = 0x1f
	binary.BigEndian.PutUint32(msg[8:], uint32(len(raw)))
	binary.BigEndian.PutUint32(msg[12:], uint32(len(msg)-16))
	return msg
}

// A pasteboard contains a sequence of items. Validate all counted fields,
// including unrecognized flavors and their metadata, before using any text.
func archiveText(raw []byte) (string, error) {
	number := func() (uint32, bool) {
		if len(raw) < 4 {
			return 0, false
		}
		n := binary.BigEndian.Uint32(raw)
		raw = raw[4:]
		return n, true
	}
	field := func() ([]byte, bool) {
		n, ok := number()
		if !ok || n > uint32(len(raw)) {
			return nil, false
		}
		data := raw[:n]
		raw = raw[n:]
		return data, true
	}
	var text string
	for len(raw) > 0 {
		count, ok := number()
		if !ok || count > 1024 {
			return "", errClipboard
		}
		for range count {
			kind, ok := field()
			if !ok || len(raw) < 8 {
				return "", errClipboard
			}
			raw = raw[4:]
			tags, _ := number()
			if tags > 256 {
				return "", errClipboard
			}
			for range 2 * tags {
				if _, ok := field(); !ok {
					return "", errClipboard
				}
			}
			data, ok := field()
			if !ok {
				return "", errClipboard
			}
			if string(kind) == plainTextUTI && text == "" {
				if len(data) > maxText || !utf8.Valid(data) {
					return "", errClipboard
				}
				text = string(data)
			}
		}
	}
	return text, nil
}

var errClipboard = errors.New("无法读取远端剪贴板文本")

func decodeClipboard(data []byte, size uint32) (string, error) {
	if size == 0 && len(data) == 0 {
		return "", nil
	}
	if size > maxArchive {
		return "", errClipboard
	}
	src := bytes.NewReader(data)
	z, err := zlib.NewReader(src)
	if err != nil {
		return "", errClipboard
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, int64(size)+1))
	flushed := err == io.ErrUnexpectedEOF && bytes.HasSuffix(data, []byte{0, 0, 255, 255})
	if len(raw) != int(size) || src.Len() != 0 || (err != nil && !flushed) {
		return "", errClipboard
	}
	return archiveText(raw)
}

type clipboardResult struct {
	text string
	err  error
}

type pasteboard struct {
	sync.Mutex
	monitoring        bool
	sequence, pending uint32
	reply             chan clipboardResult // non-nil for an explicit fetch
}

func (p *pasteboard) request() []byte {
	p.sequence++
	if p.sequence == 0 {
		p.sequence++
	}
	p.pending = p.sequence
	return binary.BigEndian.AppendUint32([]byte{0x0b, 0, 0, 0}, p.sequence)
}

func (c *Client) SetClipboardMonitoring(enabled bool) error {
	if !c.Clipboard.Auto {
		return ErrUnsupported
	}
	p := &c.pasteboard
	p.Lock()
	p.monitoring = enabled
	if !enabled && p.reply == nil {
		p.pending = 0
	}
	p.Unlock()
	mode := byte(2)
	if enabled {
		mode = 1
	}
	_, err := c.wire.send([]byte{0x15, 0, 0, mode, 0, 0, 0, 0})
	return err
}

// FetchClipboard is independent of background monitoring. A cancelled or
// superseded request must not later overwrite the user's local clipboard.
func (c *Client) FetchClipboard(ctx context.Context) (string, error) {
	if !c.Clipboard.Pull {
		return "", ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p := &c.pasteboard
	p.Lock()
	if p.reply != nil {
		p.Unlock()
		return "", errors.New("正在接收远端剪贴板文本")
	}
	reply := make(chan clipboardResult, 1)
	msg := p.request()
	p.reply = reply
	p.Unlock()
	defer func() {
		p.Lock()
		p.pending, p.reply = 0, nil
		p.Unlock()
	}()
	if _, err := c.wire.send(msg); err != nil {
		return "", err
	}
	select {
	case result := <-reply:
		return result.text, result.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Client) readStatus(size uint16) error {
	if size != 4 {
		return skip(&c.wire, uint32(size))
	}
	var status [4]byte
	if _, err := io.ReadFull(&c.wire, status[:]); err != nil {
		return err
	}
	if status != [4]byte{0, 1, 0, 2} {
		return nil
	}
	p := &c.pasteboard
	p.Lock()
	if !p.monitoring || p.reply != nil {
		p.Unlock()
		return nil
	}
	msg := p.request()
	p.Unlock()
	_, err := c.wire.send(msg)
	return err
}

// Unsolicited ServerCutText cannot satisfy an explicit pasteboard fetch.
func (c *Client) readCutText() error {
	var header [7]byte
	if _, err := io.ReadFull(&c.wire, header[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(header[3:])
	if n > maxText || c.OnClipboard == nil {
		return skip(&c.wire, n)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(&c.wire, data); err != nil {
		return err
	}
	var text strings.Builder
	text.Grow(len(data))
	for _, ch := range data {
		text.WriteRune(rune(ch))
	}
	c.OnClipboard(text.String())
	return nil
}

func (c *Client) readPasteboard() error {
	var header [16]byte
	if _, err := io.ReadFull(&c.wire, header[1:]); err != nil {
		return err
	}
	echo := binary.BigEndian.Uint32(header[4:])
	size := binary.BigEndian.Uint32(header[8:])
	n := binary.BigEndian.Uint32(header[12:])
	if n > 100<<20 {
		return ErrUnsupported
	}
	p := &c.pasteboard
	p.Lock()
	// A zero echo could be unsolicited or belong to a cancelled fetch.
	// Only the nonzero ID sent in our request can identify this reply.
	wanted := echo != 0 && echo == p.pending
	p.Unlock()
	var result clipboardResult
	if !wanted || n > maxArchive || size > maxArchive || header[2] != 0 {
		// A promised or oversized image is not a failed media connection.
		if _, err := io.CopyN(io.Discard, &c.wire, int64(n)); err != nil {
			return err
		}
		if !wanted {
			return nil
		}
		result.err = errClipboard
	} else {
		data := make([]byte, n)
		if _, err := io.ReadFull(&c.wire, data); err != nil {
			return err
		}
		result.text, result.err = decodeClipboard(data, size)
	}
	p.Lock()
	if echo != p.pending {
		p.Unlock()
		return nil
	}
	p.pending = 0
	reply := p.reply
	p.Unlock()
	if reply != nil {
		reply <- result
	} else if c.OnClipboard != nil && result.err == nil {
		c.OnClipboard(result.text)
	}
	return nil
}
