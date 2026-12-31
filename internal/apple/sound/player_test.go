package sound

import (
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// First access unit of a locally synthesized left-channel ramp. Generate
// 48 kHz signed 16-bit stereo samples ((i%270-135)*33, 0) for one second,
// run afconvert -f caff -d aacf@48000#480 -c 2 -b 80000, take packet 0.
// Only render offline or into an explicitly isolated virtual test sink.
func leftPacket(t *testing.T) []byte {
	t.Helper()
	data, err := hex.DecodeString("6ca489314887513cda4e14a514ac16ea22ff41002c4f9f5bde9def35adc92b6494bb399917eddeef23a2f2ba1f972f95a8b3d3ccc8bf6ef7791aea57a8a72a45dbe5ce8d83c0b8d355714df172d8938d45430fa5366ab568d7e94d9aad5a2f54686dcb802e060280002500d2800007167000")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// First packet from the same encoder settings, using zero PCM.
var silent = []byte{0, 0x68, 0x34, 0x39, 0x70, 8, 0xc0, 0, 0, 0xe, 0x18, 0, 0x18, 0}

func startTestOutput(t *testing.T, q output) *Player {
	t.Helper()
	p, err := start(func(<-chan struct{}) (output, error) { return q, nil })
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNoOutput(t *testing.T) {
	p, err := start(func(<-chan struct{}) (output, error) { return nil, ErrUnavailable })
	if p != nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unexpected output %v, %v", p, err)
	}
}

type blocked struct {
	got    chan []byte
	closed chan struct{}
	err    error
}

func (b *blocked) write(p []byte, stop <-chan struct{}) error {
	if b.err != nil {
		return b.err
	}
	select {
	case b.got <- p:
	case <-stop:
	}
	<-stop
	return nil
}
func (b *blocked) close()              { close(b.closed) }
func (b *blocked) setVolume(int) error { return nil }

func TestBoundedPlayback(t *testing.T) {
	b := &blocked{got: make(chan []byte), closed: make(chan struct{})}
	p := startTestOutput(t, b)
	defer p.Close()
	for _, bad := range [][]byte{nil, make([]byte, MaxPayload+1)} {
		if !errors.Is(p.Push(bad), errPayload) {
			t.Fatal("accepted invalid packet length")
		}
	}
	first := []byte{1, 2, 3, 4}
	if err := p.Push(first); err != nil {
		t.Fatal(err)
	}
	first[0] = 9
	if data := <-b.got; data[0] != 1 {
		t.Fatal("retained transport buffer")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			p.Push([]byte{byte(i)})
		}
	}()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("audio output blocked the transport")
	case <-done:
	}
	for i := 1000 - cap(p.pending); i < 1000; i++ {
		if n := (<-p.pending)[0]; n != byte(i) {
			t.Fatalf("queued %d instead of %d", n, byte(i))
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(p.Close)
	}
	wg.Wait()
	<-b.closed
	if !errors.Is(p.Push([]byte{1}), io.ErrClosedPipe) {
		t.Fatal("accepted data after close")
	}
}

func TestOutputError(t *testing.T) {
	failure := errors.New("audio device disappeared")
	b := &blocked{closed: make(chan struct{}), err: failure}
	p := startTestOutput(t, b)
	defer p.Close()
	if err := p.Push([]byte{1}); err != nil {
		t.Fatal(err)
	}
	// Device failure must release native resources even if the video
	// session continues indefinitely and never calls Close.
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		t.Fatal("playback worker remained alive after a device error")
	}
	select {
	case <-b.closed:
	default:
		t.Fatal("playback worker exited without releasing the output")
	}
	if err := p.Push([]byte{1}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}
