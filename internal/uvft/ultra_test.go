package uvft

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestUltraReservedDownload(t *testing.T) {
	c := mockClient(t, func(m Message) error { t.Fatal(m); return nil })
	c.ultra = true
	for _, name := range []string{"/docs/!UVNCDIR-report.txt", "/[ folder ]"} {
		if err := c.Download(t.Context(), name, filepath.Join(t.TempDir(), "out"), nil, nil); err == nil {
			t.Fatal("requested a reserved archive", name)
		}
	}
}

func TestUltraUnicodeDirectory(t *testing.T) {
	const name = "资料📁"
	noSend := func(m Message) error { t.Fatal(m); return nil }
	c := mockClient(t, noSend)
	c.ultra = true
	if c.CheckName(name) == nil || c.CheckPath("/"+name) == nil {
		t.Fatal("Unicode allowed before confirmation")
	}
	wide := func(param byte, body []byte) Message {
		p := packet(DirectoryEntry, param, 0, body, false)
		p[3] = 0x80
		ev, err := ReadUltraServer(p[0], bytes.NewReader(p[1:]))
		if err != nil {
			t.Fatal(err)
		}
		return ev.(Message)
	}
	root := []byte("C:\\")
	c.send = func(m Message) error {
		b, err := m.MarshalClient()
		if err != nil || !bytes.Equal(b[:4], []byte{7, 1, 1, 128}) || !bytes.Equal(b[12:], root) {
			t.Fatal(b, err)
		}
		return nil
	}
	data := make([]byte, 44)
	data[0] = 0x10
	for _, unit := range utf16.Encode([]rune(name + "\x00")) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	for _, invalid := range []Message{
		ultraEntry("ansi", false), wide(1, data[:len(data)-1]),
		wide(1, append(make([]byte, 44), 0, 0xd8, 0, 0)),
	} {
		c.Deliver(wide(1, root))
		c.Deliver(invalid)
		c.Deliver(Message{Kind: DirectoryEntry})
		if _, err := c.List(t.Context(), "/"); err == nil || !c.Allowed() || c.CheckName(name) == nil {
			t.Fatal("accepted incomplete or mixed listing", err)
		}
	}
	c.Deliver(wide(1, root))
	c.Deliver(wide(1, data))
	c.Deliver(Message{Kind: DirectoryEntry})
	got, err := c.List(t.Context(), "/")
	if err != nil || len(got) != 1 || got[0] != (Entry{Name: name, Dir: true}) || c.CheckName(name) != nil {
		t.Fatal(got, err)
	}
	aux := mockClient(t, noSend)
	aux.ultra = true
	if c.CheckPath("/"+name) != nil || aux.CheckPath("/"+name) == nil {
		t.Fatal("unexpected per-channel Unicode support")
	}
	c.send = func(m Message) error {
		if m.Kind != Command || string(m.Data) != "C:\\"+name+"\\新建" {
			t.Fatal(m)
		}
		c.Deliver(Message{Kind: CommandReturn, Param: 4, Data: m.Data})
		return nil
	}
	if err := c.Mkdir(t.Context(), "/"+name, "新建"); err != nil {
		t.Fatal(err)
	}
	c.send = func(m Message) error {
		switch m.Kind {
		case Request:
			if string(m.Data) != "C:\\"+name+"\\文件" {
				t.Fatal(m)
			}
			c.Deliver(Message{Kind: Header, Data: m.Data, Size: 3})
		case Header:
			c.Deliver(Message{Kind: Block, Data: []byte("abc")})
			c.Deliver(Message{Kind: End})
		default:
			t.Fatal(m)
		}
		return nil
	}
	if err := c.Download(t.Context(), "/"+name+"/文件", filepath.Join(t.TempDir(), "file"), nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestUltraDownloadHeader(t *testing.T) {
	for _, tc := range []struct {
		low, high uint32
		wantReply bool
	}{
		{Failure, Failure, false}, // open failed
		{Failure, 0, true},        // successful header for a 4 GiB - 1 byte file
		{5, 1, true},
	} {
		b := packet(Header, 0, tc.low, []byte("C:\\a"), false)
		b = binary.BigEndian.AppendUint32(b, tc.high)
		b = append(b, 2) // next RFB message (Bell)
		r := bytes.NewReader(b[1:])
		ev, err := ReadUltraServer(b[0], r)
		if err != nil || r.Len() != 1 {
			t.Fatalf("misaligned header %x:%x: %v", tc.high, tc.low, err)
		}
		var replied bool
		c := mockClient(t, func(m Message) error {
			switch m.Kind {
			case Request:
			case Header:
				if m.Size != Failure || len(m.Data) != 0 {
					t.Fatal(m)
				}
				replied = true
			default:
				t.Fatal(m)
			}
			return nil
		})
		c.ultra = true
		c.Deliver(ev.(Message))
		if err := c.receive(t.Context(), "C:\\a", io.Discard, nil, nil); err == nil || replied != tc.wantReply || !c.Allowed() {
			t.Fatal(tc, err, replied, c.Allowed())
		}
	}
}

// The ANSI directory record can contain one extra byte after the NUL.
func ultraEntry(name string, directory bool) Message {
	data := make([]byte, 44)
	if directory {
		data[0] = 0x10
	} else {
		data[32] = 3
	}
	return Message{Kind: DirectoryEntry, Param: 1, Data: append(append(data, name...), 0, 0xfe)}
}

func TestUltraDirectory(t *testing.T) {
	var c *Client
	c = mockClient(t, func(m Message) error {
		if m.Kind != DirectoryRequest || m.Param != 1 {
			t.Fatal(m)
		}
		switch string(m.Data) {
		case "C:\\private\\":
			c.Deliver(Message{Kind: DirectoryEntry, Param: 18})
		case "C:\\", "C:\\docs\\":
			c.Deliver(Message{Kind: DirectoryEntry, Param: 1, Data: m.Data})
			c.Deliver(ultraEntry("..", true))
			c.Deliver(ultraEntry("a", false))
			c.Deliver(ultraEntry("docs", true))
			c.Deliver(Message{Kind: DirectoryEntry})
		default:
			t.Fatal(string(m.Data))
		}
		return nil
	})
	c.ultra = true
	if _, err := c.List(t.Context(), "/private"); err == nil || !c.Allowed() {
		t.Fatal("inaccessible directory", err)
	}
	for _, dir := range []string{"/", "/docs"} {
		got, err := c.List(t.Context(), dir)
		if err != nil || len(got) != 2 || got[0] != (Entry{Name: "docs", Dir: true}) || got[1] != (Entry{Name: "a", Size: 3}) {
			t.Fatal(dir, got, err)
		}
	}
	if c.CheckName("中文") == nil {
		t.Fatal("ANSI reply enabled Unicode")
	}
	if err := c.Rename(t.Context(), "/", Entry{Name: "a", Size: 3}, "Docs"); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	c.send = func(m Message) error { t.Fatal(m); return nil }
	if err := c.Delete(t.Context(), "/", Entry{Name: "docs", Dir: true}); err == nil {
		t.Fatal("recursive delete accepted")
	}
	if err := c.Upload(t.Context(), "unused", "/!UVNCPFT-dir/report", UploadHooks{}); err == nil {
		t.Fatal("unsafe upload path accepted")
	}
}

func TestUltraUpload(t *testing.T) {
	src := filepath.Join(t.TempDir(), "report")
	if err := os.WriteFile(src, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"ok", "exists", "partial exists", "late collision"} {
		t.Run(scenario, func(t *testing.T) {
			f, err := PrepareUpload(src, "/docs/report", 3)
			if err != nil {
				t.Fatal(err)
			}
			tmp := path.Base(f.pending.Temporary)
			var c *Client
			var offered, done, renamed bool
			c = mockClient(t, func(m Message) error {
				switch m.Kind {
				case DirectoryRequest:
					if string(m.Data) != "C:\\docs\\" {
						t.Fatal(string(m.Data))
					}
					c.Deliver(Message{Kind: DirectoryEntry, Param: 1, Data: m.Data})
					if scenario == "exists" || scenario == "late collision" && done {
						c.Deliver(ultraEntry("REPORT", false))
					}
					if scenario == "partial exists" {
						c.Deliver(ultraEntry("!UVNCPFT-"+tmp, false))
					}
					if done {
						c.Deliver(ultraEntry(tmp, false))
					}
					c.Deliver(Message{Kind: DirectoryEntry})
				case Offer:
					offered = true
					c.Deliver(Message{Kind: Accept, Data: []byte("C:\\docs\\!UVNCPFT-" + tmp)})
				case Block:
					if string(m.Data) != "abc" {
						t.Fatal(m)
					}
				case End:
					done = true
				case Command:
					if !done || m.Param != 5 || string(m.Data) != f.offered+"*"+f.dest {
						t.Fatal(m)
					}
					renamed = true
					c.Deliver(Message{Kind: CommandReturn, Param: 8, Data: m.Data})
				default:
					t.Fatal(m)
				}
				return nil
			})
			c.ultra = true
			err = c.UploadBatch(t.Context(), []UploadFile{f}, UploadHooks{})
			if scenario == "ok" {
				if err != nil || !renamed {
					t.Fatal(err, renamed)
				}
			} else if !errors.Is(err, ErrExists) || renamed || offered != (scenario == "late collision") {
				t.Fatal(err, offered, renamed)
			}
		})
	}
}

func TestUltraMkdir(t *testing.T) {
	c := mockClient(t, func(m Message) error {
		if m.Kind != Command || m.Param != 1 || string(m.Data) != "C:\\docs\\new" {
			t.Fatal(m)
		}
		return nil
	})
	c.ultra = true
	for _, name := range []string{"a.", "a ", "aux.txt", "lpt1", "com9.bin", "report~1.txt", "x:y", "a?", "目录"} {
		if err := c.Mkdir(t.Context(), "/docs", name); err == nil {
			t.Fatal(name, err)
		}
	}
	c.Deliver(Message{Kind: CommandReturn, Param: 4, Data: []byte("C:\\docs\\new")})
	if err := c.Mkdir(t.Context(), "/docs", "new"); err != nil {
		t.Fatal(err)
	}
}
