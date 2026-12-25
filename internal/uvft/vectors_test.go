package uvft

import (
	"bytes"
	"testing"
)

// Independent byte fixtures keep the two mock endpoints from agreeing
// accidentally on the same malformed wire representation.
func TestVectors(t *testing.T) {
	offer := []byte{7, 8, 0, 0, 0, 0, 0x20, 1, 0, 0, 0, 5, 'C', ':', 92, 'a', ',', 0, 0, 0, 0}
	if got, err := (Message{Kind: Offer, Size: 8193, Data: []byte("C:\\a,")}).MarshalClient(); err != nil || !bytes.Equal(got, offer) {
		t.Fatalf("unexpected offer %x", got)
	}
	// Body after type 7. The following bell must stay unread.
	header := []byte{4, 0, 0, 0, 0, 0x20, 1, 0, 0, 0, 4, 'C', ':', 92, 'a', 0, 0, 0, 0, 2}
	r := bytes.NewReader(header)
	event, err := ReadServer(7, r)
	if err != nil {
		t.Fatal(err)
	}
	e := event.(Message)
	if e.Kind != 4 || e.Size != 8193 || string(e.Data) != "C:\\a" || r.Len() != 1 {
		t.Fatalf("misread header: %+v", e)
	}
	for _, n := range []int{0, 10, 14, 15, 16, 17, 18} {
		if _, err := ReadServer(7, bytes.NewReader(header[:n])); err == nil {
			t.Fatalf("accepted prefix of %d bytes", n)
		}
	}
	header[18] = 1
	r.Reset(header)
	event, err = ReadServer(7, r)
	if err != nil || !event.(Message).oversized || r.Len() != 1 {
		t.Fatalf("lost oversized flag or next RFB message: %v %v", event, err)
	}
}

func TestDirectoryFrames(t *testing.T) {
	path := []byte{'C', ':', 92}
	req, err := (Message{Kind: DirectoryRequest, Param: 1, Data: path}).MarshalClient()
	if err != nil || !bytes.Equal(req, []byte{7, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 3, 'C', ':', 92}) {
		t.Fatalf("directory request %x: %v", req, err)
	}
	frames := append(packet(2, 1, 0, path, false), packet(2, 0, 0, nil, false)...)
	r := bytes.NewReader(frames)
	for _, want := range [][]byte{path, nil} {
		typ, err := r.ReadByte()
		if err != nil {
			t.Fatal(err)
		}
		ev, err := ReadServer(typ, r)
		if err != nil {
			t.Fatal(err)
		}
		m := ev.(Message)
		if m.Kind != DirectoryEntry || !bytes.Equal(m.Data, want) {
			t.Fatalf("unexpected directory item %+v", m)
		}
	}
	if r.Len() != 0 {
		t.Fatal("unread directory data")
	}
}
func TestProfileLimits(t *testing.T) {
	for _, m := range []Message{
		{Kind: Offer, Size: Failure, Data: []byte("file")},
		{Kind: Block, Data: make([]byte, BlockSize+1)},
		{Kind: Block, Size: 2, Data: []byte{0}},
		{Kind: End, Data: []byte{1}},
	} {
		if _, err := m.MarshalClient(); err == nil {
			t.Fatalf("accepted unsupported message %d", m.Kind)
		}
	}
	for _, p := range [][]byte{packet(5, 0, 2, []byte{1}, false), packet(5, 0, 0, make([]byte, BlockSize+1), false), packet(6, 0, 0, []byte{1}, false)} {
		if _, err := ReadServer(p[0], bytes.NewReader(p[1:])); err == nil {
			t.Fatalf("accepted unsupported reply %d", p[1])
		}
	}
}

func TestCommandVectors(t *testing.T) {
	b, err := (Message{Kind: Command, Param: 5, Data: []byte("a*b")}).MarshalClient()
	if err != nil || !bytes.Equal(b, []byte{7, 10, 5, 0, 0, 0, 0, 0, 0, 0, 0, 3, 'a', '*', 'b'}) {
		t.Fatal(b, err)
	}
	ev, err := ReadServer(7, bytes.NewReader([]byte{11, 8, 0, 0, 0, 0, 0, 0, 0, 0, 3, 'a', '*', 'b'}))
	if err != nil {
		t.Fatal(err)
	}
	m := ev.(Message)
	if m.Kind != CommandReturn || m.Param != 8 || m.Size != 0 || string(m.Data) != "a*b" {
		t.Fatal(m)
	}
	b, err = (Message{Kind: Command, Param: 4, Data: []byte("C:\\a")}).MarshalClient()
	if err != nil || !bytes.Equal(b, []byte{7, 10, 4, 0, 0, 0, 0, 0, 0, 0, 0, 4, 'C', ':', 92, 'a'}) {
		t.Fatal(b, err)
	}
	if _, err = (Message{Kind: Command, Param: 6, Data: []byte("a")}).MarshalClient(); err == nil {
		t.Fatal("unsupported command accepted")
	}
}
