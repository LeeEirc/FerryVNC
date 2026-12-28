package rfb

import (
	"encoding/binary"
	"io"
	"mime"
	"strings"
	"unicode/utf8"
)

const msgKasmClipboard = 180

// KasmVNC sends several representations of one clipboard item. Only the
// server includes an operation ID before each MIME type. Always drain the
// remaining representations, even after finding plain text.
func (c *Conn) readKasmClipboard() (Event, error) {
	count, err := c.r.ReadByte()
	if err != nil {
		return nil, err
	}
	var event Event
	remaining := uint32(maxText)
	for range count {
		var header [5]byte // operation ID, MIME length
		if _, err := io.ReadFull(c.r, header[:]); err != nil {
			return nil, err
		}
		name := make([]byte, header[4])
		if _, err := io.ReadFull(c.r, name); err != nil {
			return nil, err
		}
		var size [4]byte
		if _, err := io.ReadFull(c.r, size[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(size[:])
		if n > remaining {
			return nil, invalid("KasmVNC clipboard too large")
		}
		remaining -= n

		typ, params, err := mime.ParseMediaType(string(name))
		charset, declared := params["charset"]
		if event != nil || err != nil || typ != "text/plain" || declared && !strings.EqualFold(charset, "utf-8") {
			if _, err := c.r.Discard(int(n)); err != nil {
				return nil, err
			}
			continue
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(c.r, data); err != nil {
			return nil, err
		}
		if utf8.Valid(data) {
			event = ClipboardEvent{Text: strings.TrimSuffix(string(data), "\x00")}
		}
	}
	return event, nil
}

func (c *Conn) sendKasmClipboard(text string) error {
	if len(text) > maxText || !utf8.ValidString(text) {
		return ErrClipboardUnsupported
	}
	const plain = "text/plain"
	msg := make([]byte, 3, 3+len(plain)+4+len(text))
	msg[0], msg[1], msg[2] = msgKasmClipboard, 1, byte(len(plain))
	msg = append(msg, plain...)
	msg = binary.BigEndian.AppendUint32(msg, uint32(len(text)))
	return c.send(append(msg, text...))
}
