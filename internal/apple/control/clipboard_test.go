package control

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestClipboardServerInit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flags    byte
		viewOnly bool
		commands []byte
		want     ClipboardCapabilities
	}{
		{"no mask", 2, false, []byte{6, 11, 21, 31}, ClipboardCapabilities{}},
		{"unsupported", 0x12, false, nil, ClipboardCapabilities{}},
		{"legacy", 0x12, false, []byte{6}, ClipboardCapabilities{Send: true, Receive: true}},
		{"manual", 0x12, false, []byte{11, 31}, ClipboardCapabilities{Send: true, Receive: true, Pull: true, UTF8: true}},
		{"send only", 0x12, false, []byte{21, 31}, ClipboardCapabilities{Send: true, UTF8: true}},
		{"server read only", 0x10, false, []byte{6, 11, 21, 31}, ClipboardCapabilities{Receive: true, Pull: true}},
		{"viewer read only", 0x12, true, []byte{6, 11, 21, 31}, ClipboardCapabilities{Receive: true, Pull: true}},
		{"full", 0x32, false, []byte{6, 11, 21, 31}, ClipboardCapabilities{Send: true, Receive: true, Pull: true, Auto: true, UTF8: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, remote := net.Pipe()
			defer local.Close()
			defer remote.Close()
			local.SetDeadline(time.Now().Add(2 * time.Second))
			peer := testpeer.New(t, remote)
			c := &Client{viewOnly: tc.viewOnly}
			c.wire.conn = local
			done := make(chan error, 1)
			go func() { done <- c.initialize() }()
			peer.Want([]byte{0xc1})
			header := make([]byte, 24+22)
			header[23], header[29] = 22, tc.flags
			for _, cmd := range append(tc.commands, 0x1c) {
				header[30+cmd/8] |= 0x80 >> (cmd % 8)
			}
			peer.Send(header)
			if err := <-done; err != nil || c.Clipboard != tc.want {
				t.Fatalf("got %+v %v, want %+v", c.Clipboard, err, tc.want)
			}
			if !tc.want.Auto && !errors.Is(c.SetClipboardMonitoring(true), ErrUnsupported) {
				t.Fatal("unexpected automatic clipboard")
			}
			if !tc.want.Pull {
				if _, err := c.FetchClipboard(t.Context()); !errors.Is(err, ErrUnsupported) {
					t.Fatal("unexpected manual fetch", err)
				}
			}
		})
	}
}

func TestClipboardArchive(t *testing.T) {
	for _, value := range []string{"", "示例 🌊\nabc", strings.Repeat("ä", 65536)} {
		msg := ClipboardMessage(value)
		if msg[0] != 31 || int(binary.BigEndian.Uint32(msg[12:])) != len(msg)-16 {
			t.Fatal("wrong pasteboard header")
		}
		n := binary.BigEndian.Uint32(msg[8:])
		if got, err := decodeClipboard(msg[16:], n); err != nil || got != value {
			t.Fatal("pasteboard round trip", err)
		}
		if _, err := decodeClipboard(msg[16:len(msg)-1], n); err == nil {
			t.Fatal("accepted truncated stream")
		}
		for _, wrong := range []uint32{n - 1, n + 1, maxArchive + 1} {
			if _, err := decodeClipboard(msg[16:], wrong); err == nil {
				t.Fatal("accepted invalid decompressed size")
			}
		}
	}
	var b bytes.Buffer
	number := func(n int) { binary.Write(&b, binary.BigEndian, uint32(n)) }
	field := func(s string) { number(len(s)); b.WriteString(s) }
	number(2)
	field("public.png")
	number(0)
	number(1)
	field("key")
	field("value")
	field("image")
	field(plainTextUTI)
	number(0)
	number(0)
	field("文本")
	if got, err := archiveText(b.Bytes()); err != nil || got != "文本" {
		t.Fatal("missing plain text after tagged alternative", got, err)
	}
	for n := 1; n < b.Len(); n++ {
		if _, err := archiveText(b.Bytes()[:n]); err == nil {
			t.Fatalf("accepted truncated archive of size %d", n)
		}
	}
	b.Bytes()[b.Len()-1] = 0xff
	if _, err := archiveText(b.Bytes()); err == nil {
		t.Fatal("accepted invalid UTF-8")
	}
}

func TestClipboardControlLoopback(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	deadline := time.Now().Add(4 * time.Second)
	local.SetDeadline(deadline)
	remote.SetDeadline(deadline)
	wrap, _ := aes.NewCipher(make([]byte, 16))
	c := &Client{Clipboard: clipboardCapabilities(func(byte) bool { return true }, false)}
	c.wire.conn, c.wire.wrap = local, wrap
	peer := records{conn: remote, wrap: wrap}
	for _, r := range []*records{&c.wire, &peer} {
		if err := r.rotate(rekey(wrap, 2)[16:]); err != nil {
			t.Fatal(err)
		}
	}
	var updates []string
	c.OnClipboard = func(value string) { updates = append(updates, value) }
	done := make(chan error, 1)
	go func() {
		payload, err := c.ReadMedia()
		if err == nil && !bytes.Equal(payload, []byte{42}) {
			err = errors.New("lost media framing")
		}
		done <- err
	}()
	send := func(msg []byte) {
		t.Helper()
		if _, err := peer.send(msg); err != nil {
			t.Fatal(err)
		}
	}
	read := func(cmd byte) []byte {
		t.Helper()
		buf := make([]byte, 8)
		if _, err := io.ReadFull(&peer, buf); err != nil || buf[0] != cmd {
			t.Fatalf("got %x %v, want command %#x", buf, err, cmd)
		}
		return buf
	}
	monitor := func(on bool, mode byte) {
		t.Helper()
		written := make(chan error, 1)
		go func() { written <- c.SetClipboardMonitoring(on) }()
		if msg := read(21); msg[3] != mode || <-written != nil {
			t.Fatal("wrong monitoring command")
		}
	}
	status := []byte{20, 0, 0, 4, 0, 1, 0, 2}
	send(status) // no opt-in
	send([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0xe9})
	request := func(ctx context.Context) ([]byte, <-chan clipboardResult) {
		t.Helper()
		result := make(chan clipboardResult, 1)
		go func() {
			text, err := c.FetchClipboard(ctx)
			result <- clipboardResult{text, err}
		}()
		return read(11), result
	}
	answer := func(req []byte, text string) []byte {
		msg := ClipboardMessage(text)
		copy(msg[4:8], req[4:])
		return msg
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	previous, result := request(ctx)
	cancel()
	if got := <-result; !errors.Is(got.err, context.Canceled) {
		t.Fatal("cancelled fetch", got)
	}
	current, result := request(t.Context())
	send(ClipboardMessage("untagged late reply"))
	send(answer(previous, "expired"))
	reply := answer(current, "手动")
	send(reply[:13])
	send(reply[13:])
	select {
	case got := <-result:
		if got.err != nil || got.text != "手动" {
			t.Fatal("manual fetch", got)
		}
	case <-time.After(time.Second):
		t.Fatal("missing manual reply")
	}
	monitor(true, 1)
	send(status)
	auto := read(11)
	send(ClipboardMessage("untagged automatic reply"))
	send(answer(auto, "自动"))
	send(status)
	pending := read(11)
	monitor(false, 2)
	send(answer(pending, "ignored"))
	send(status)
	send([]byte{28, 0, 0, 1, 42})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || updates[0] != "é" || updates[1] != "自动" {
		t.Fatalf("unexpected updates %q", updates)
	}
}
