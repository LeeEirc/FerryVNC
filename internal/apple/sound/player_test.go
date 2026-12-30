package sound

import (
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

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
func (b *blocked) close() { close(b.closed) }

func TestBoundedPlayback(t *testing.T) {
	b := &blocked{got: make(chan []byte), closed: make(chan struct{})}
	p := start(b)
	defer p.Close()
	for _, bad := range [][]byte{nil, make([]byte, maxPayload+1)} {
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
	p := start(b)
	defer p.Close()
	if err := p.Push([]byte{1}); err != nil {
		t.Fatal(err)
	}
	<-b.closed
	if err := p.Push([]byte{1}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}
