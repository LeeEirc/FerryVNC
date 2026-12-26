package rfb

import (
	"io"
	"sync/atomic"
)

// Traffic counts encoded RFB data after setup, excluding transport overhead.
// Count reads below bufio so decoding and read-ahead never count bytes twice.
type Traffic struct {
	received, sent atomic.Uint64
}

func (t *Traffic) Bytes() (received, sent uint64) {
	return t.received.Load(), t.sent.Load()
}

type trafficReader struct {
	io.Reader
	traffic *Traffic
}

func (r trafficReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.traffic.received.Add(uint64(n))
	}
	return n, err
}
