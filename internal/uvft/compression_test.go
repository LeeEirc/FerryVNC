package uvft

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

func compressedBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	if _, err := z.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decodeBlock(m Message) ([]byte, error) {
	var decoder blockDecoder
	defer decoder.close()
	return decoder.decode(m)
}

func TestCompressedWireBlock(t *testing.T) {
	raw := bytes.Repeat([]byte("ferry"), 1000)
	payload := compressedBytes(t, raw)
	p := packet(Block, 0, compressedFlag, payload, false)
	r := bytes.NewReader(append(p[1:], 2)) // following RFB bell
	ev, err := ReadServer(p[0], r)
	if err != nil {
		t.Fatal(err)
	}
	m := ev.(Message)
	if m.Size != compressedFlag || r.Len() != 1 {
		t.Fatal("wrong framing")
	}
	decoded, err := decodeBlock(m)
	if err != nil || !bytes.Equal(raw, decoded) {
		t.Fatal("wrong decoded data", err)
	}
	b, err := m.MarshalClient()
	if err != nil || !bytes.Equal(b, p) {
		t.Fatal("wrong encoded message", err)
	}
	b, err = (Message{Kind: Request, Size: compressedFlag, Data: []byte("C:\\a")}).MarshalClient()
	if err != nil || !bytes.Equal(b, []byte{7, 3, 0, 0, 0, 0, 0, 1, 0, 0, 0, 4, 'C', ':', 92, 'a'}) {
		t.Fatal("wrong compression request", err)
	}
}

func TestCompressedBlockLimits(t *testing.T) {
	good := compressedBytes(t, bytes.Repeat([]byte("a"), BlockSize))
	badChecksum := bytes.Clone(good)
	badChecksum[len(badChecksum)-1] ^= 1
	for _, payload := range [][]byte{
		nil,
		[]byte("invalid zlib"),
		good[:len(good)-1],
		badChecksum,
		append(bytes.Clone(good), 0),
		compressedBytes(t, nil),
		compressedBytes(t, bytes.Repeat([]byte("a"), BlockSize+1)),
		make([]byte, maxCompressedBlock+1),
	} {
		if _, err := decodeBlock(Message{Kind: Block, Size: compressedFlag, Data: payload}); err == nil {
			t.Fatal("accepted malformed block, length", len(payload))
		}
	}
	if _, err := decodeBlock(Message{Kind: Block, Size: 2, Data: good}); err == nil {
		t.Fatal("accepted unknown flag")
	}
}

func TestUploadCompressionCapability(t *testing.T) {
	repeated := bytes.Repeat([]byte("A"), BlockSize)
	random := make([]byte, BlockSize)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	all := append(append(bytes.Clone(repeated), random...), byte(7))
	for _, capable := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown", true: "zlib"}[capable], func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "upload")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.Write(all); err != nil {
				t.Fatal(err)
			}
			if _, err := file.Seek(0, 0); err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			var flags []uint32
			c := mockClient(t, func(m Message) error {
				if m.Kind != Block {
					return nil
				}
				flags = append(flags, m.Size)
				data, err := decodeBlock(m)
				if err != nil {
					return err
				}
				got.Write(data)
				return nil
			})
			c.peerZlib = func() bool { return capable }
			var done int64
			source, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			err = c.stream(t.Context(), file, source, new(uploadBuffer), func(n, total int64) {
				if total != int64(len(all)) {
					t.Fatal("wrong total")
				}
				done = n
			})
			if err != nil || !bytes.Equal(got.Bytes(), all) || done != int64(len(all)) {
				t.Fatal("upload mismatch", err, done)
			}
			if len(flags) != 3 || (flags[0] == compressedFlag) != capable || flags[1] != 0 || flags[2] != 0 {
				t.Fatal("unexpected flags", flags)
			}
		})
	}
}

func TestMixedCompressedDownload(t *testing.T) {
	data := bytes.Repeat([]byte("a"), BlockSize)
	var request Message
	c := mockClient(t, func(m Message) error {
		if m.Kind == Request {
			request = m
		}
		return nil
	})
	c.Deliver(Message{Kind: Header, Size: BlockSize + 3, Data: []byte("C:\\a")})
	c.Deliver(Message{Kind: Block, Size: compressedFlag, Data: compressedBytes(t, data)})
	c.Deliver(Message{Kind: Block, Data: []byte("end")})
	c.Deliver(Message{Kind: End})
	dst := filepath.Join(t.TempDir(), "file")
	var done int64
	if err := c.Download(t.Context(), "/a", dst, nil, func(n, total int64) { done = n }); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(b, append(data, []byte("end")...)) || done != BlockSize+3 {
		t.Fatal("download mismatch", err, done)
	}
	if request.Size != compressedFlag || !c.receivedCompressed {
		t.Fatal("compression not negotiated or remembered")
	}
}

func TestReuseBlockDecoder(t *testing.T) {
	var decoder blockDecoder
	defer decoder.close()
	for _, data := range [][]byte{
		bytes.Repeat([]byte("A"), BlockSize),
		[]byte("raw"),
		bytes.Repeat([]byte("B"), BlockSize-1),
		[]byte("end"),
	} {
		m := Message{Kind: Block, Size: compressedFlag, Data: compressedBytes(t, data)}
		if string(data) == "raw" {
			m = Message{Kind: Block, Data: data}
		}
		got, err := decoder.decode(m)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal("reuse mismatch", err)
		}
	}
	// Truncation after valid output must still be rejected after resetting a
	// previously successful decoder, rather than interpreted as clean EOF.
	compressed := compressedBytes(t, bytes.Repeat([]byte("C"), BlockSize))
	if _, err := decoder.decode(Message{Kind: Block, Size: compressedFlag, Data: compressed[:len(compressed)-1]}); err == nil {
		t.Fatal("accepted truncated reused stream")
	}
}

func BenchmarkCompressedBlockDecode(b *testing.B) {
	raw := bytes.Repeat([]byte("A"), BlockSize)
	var encoder blockEncoder
	m := encoder.encode(raw)
	var decoder blockDecoder
	defer decoder.close()
	if _, err := decoder.decode(m); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(BlockSize)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, err := decoder.decode(m)
		if err != nil || len(data) != BlockSize {
			b.Fatal(err)
		}
	}
}

func TestInvalidCompressedDownloadAborts(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte("invalid"),
		compressedBytes(t, []byte("too long")),
	} {
		var aborted bool
		c := mockClient(t, func(m Message) error {
			aborted = aborted || m.Kind == Abort
			return nil
		})
		c.Deliver(Message{Kind: Header, Size: 3, Data: []byte("C:\\a")})
		c.Deliver(Message{Kind: Block, Size: compressedFlag, Data: payload})
		dir := t.TempDir()
		err := c.Download(context.Background(), "/a", filepath.Join(dir, "file"), nil, nil)
		files, readErr := os.ReadDir(dir)
		if err == nil || !aborted || !c.Disabled() || readErr != nil || len(files) != 0 {
			t.Fatal("invalid block left a file or active transfer", err, files, readErr)
		}
	}
}

// A compressed file body is fully consumed before another framebuffer event.
func TestCompressedBlockInterleavesDesktop(t *testing.T) {
	raw := bytes.Repeat([]byte("ferry"), 1000)
	payload := compressedBytes(t, raw)
	exercise(t, &rfb.Config{ReadExtension: ReadServer}, func(s mockServer) {
		s.split(packet(Block, 0, compressedFlag, payload, false))
		s.desktop()
		s.split(packet(End, 0, 0, nil, false))
	}, func(c *rfb.Conn) {
		if c.ZlibEncodingSeen() {
			t.Fatal("raw desktop does not prove zlib support")
		}
		got, err := decodeBlock(Message{Kind: Block, Size: compressedFlag, Data: get(t, c, Block, compressedFlag)})
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("compressed frame mismatch", err)
		}
		checkUpdate(t, c)
		get(t, c, End, 0)
	})
}
