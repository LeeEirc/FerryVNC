package rfb

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestTCPInfoRTT(t *testing.T) {
	var info [88]byte
	if got := tcpInfoRTT(&info, 0); got != 0 {
		t.Fatal("empty buffer yielded an RTT", got)
	}
	binary.LittleEndian.PutUint32(info[20:24], 853)
	for _, n := range []uint32{0, 24, 88} {
		if got := tcpInfoRTT(&info, n); got != 853*time.Microsecond {
			t.Errorf("reported length %d: got %v", n, got)
		}
	}
	if got := tcpInfoRTT(&info, 23); got != 0 {
		t.Fatal("truncated RTT", got)
	}
}
