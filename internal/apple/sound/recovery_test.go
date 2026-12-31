package sound

import (
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Exercise the real backend after an initial failure, including the periodic
// WASAPI endpoint check. Only zero PCM is ever sent to the default output.
func TestDeviceRecovery(t *testing.T) {
	if os.Getenv("FERRY_TEST_AUDIO_DEVICE") != "1" {
		t.Skip("requires a default output device")
	}
	fail := true
	p := newResilient(func(stop <-chan struct{}) (output, error) {
		if fail {
			fail = false
			return nil, ErrUnavailable
		}
		return openOutput(stop)
	})
	defer p.Close()
	p.SetVolume(50, true)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var failed bool
	for i := range 240 {
		if i == 165 {
			p.SetVolume(50, false)
		}
		if err := p.Push(silent); err != nil {
			t.Fatal(err)
		}
		<-ticker.C
		failed = failed || p.Unavailable()
	}
	t.Logf("initial failure %t, recovered %t, submitted %d packets", failed, !p.Unavailable(), p.Played())
	if !failed || p.Unavailable() || p.Played() < 60 {
		t.Fatal("audio did not recover")
	}
}

func TestPCMGain(t *testing.T) {
	original := []int16{-32768, -123, 0, 123, 32767}
	for _, tc := range []struct {
		volume int
		want   []int16
	}{{100, original}, {50, []int16{-16384, -61, 0, 61, 16383}}, {0, make([]int16, len(original))}} {
		samples := slices.Clone(original)
		applyGain(samples, tc.volume)
		if !slices.Equal(samples, tc.want) {
			t.Fatalf("volume %d got %v", tc.volume, samples)
		}
	}
}

type testDevice struct {
	level  int
	played []int
	err    error
	closed bool
}

func (d *testDevice) write(p []byte, _ <-chan struct{}) error {
	if d.err != nil {
		return d.err
	}
	d.played = append(d.played, int(p[0]))
	return nil
}
func (d *testDevice) setVolume(level int) error { d.level = level; return nil }
func (d *testDevice) close()                    { d.closed = true }

func TestVolumeWhilePlaying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &testDevice{level: 100}
		p := newResilient(func(<-chan struct{}) (output, error) { return d, nil })
		defer p.Close()
		if err := p.Push([]byte{1}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if d.level != 100 || p.Played() != 1 {
			t.Fatal("expected full volume by default")
		}
		for _, tc := range []struct {
			level int
			muted bool
			want  int
		}{{35, false, 35}, {35, true, 0}, {70, true, 0}, {70, false, 70}, {102, false, 100}, {-8, false, 0}} {
			p.SetVolume(tc.level, tc.muted)
			synctest.Wait()
			if d.level != tc.want {
				t.Fatalf("volume(%d,%t)=%d", tc.level, tc.muted, d.level)
			}
		}
		if d.closed || p.Unavailable() {
			t.Fatal("changing volume closed the device")
		}
	})
}

func TestRecoverMissingAndLostDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		var d *testDevice
		p := newResilient(func(<-chan struct{}) (output, error) {
			attempts++
			if attempts == 1 {
				return nil, ErrUnavailable
			}
			d = &testDevice{level: 100}
			return d, nil
		})
		defer p.Close()
		push := func(n byte) {
			t.Helper()
			if err := p.Push([]byte{n}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		push(1)
		if !p.Unavailable() || p.Played() != 0 {
			t.Fatal("missing device was counted as playback")
		}
		p.SetVolume(65, true)
		for range 99 {
			time.Sleep(10 * time.Millisecond)
			push(2)
		}
		if attempts != 1 {
			t.Fatalf("retried too soon: %d attempts", attempts)
		}
		time.Sleep(10 * time.Millisecond)
		push(3)
		if attempts != 2 || d.level != 0 || p.Unavailable() || p.Played() != 1 || !slices.Equal(d.played, []int{3}) {
			t.Fatalf("bad recovery: attempts %d, device %+v", attempts, d)
		}
		d.err = ErrUnavailable
		push(4)
		if !p.Unavailable() || !d.closed || p.Played() != 1 {
			t.Fatal("lost device was not released")
		}
		p.SetVolume(65, false)
		time.Sleep(time.Second)
		push(5)
		if attempts != 3 || d.level != 65 || p.Unavailable() || p.Played() != 2 || !slices.Equal(d.played, []int{5}) {
			t.Fatalf("bad replacement: attempts %d, device %+v", attempts, d)
		}
	})
}

func TestFlushDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := &blocked{got: make(chan []byte, 1), closed: make(chan struct{})}
		next := &testDevice{level: 100}
		attempts := 0
		p := newResilient(func(<-chan struct{}) (output, error) {
			attempts++
			if attempts == 1 {
				return first, nil
			}
			return next, nil
		})
		defer p.Close()
		if err := p.Push([]byte{1}); err != nil {
			t.Fatal(err)
		}
		<-first.got
		p.Push([]byte{2})
		p.Push([]byte{3})
		p.Flush()
		p.SetVolume(37, false)
		p.Push([]byte{4})
		synctest.Wait()
		select {
		case <-first.closed:
		default:
			t.Fatal("old device leaked")
		}
		if attempts != 2 || p.Unavailable() || p.Played() != 1 || next.level != 37 || !slices.Equal(next.played, []int{4}) {
			t.Fatalf("flush replayed stale packets: %+v, played %d", next, p.Played())
		}
		p.Flush()
		synctest.Wait()
		if !next.closed || attempts != 2 || p.Played() != 1 {
			t.Fatal("idle flush opened another device or cleared counters")
		}
	})
}

func TestCloseDuringOpen(t *testing.T) {
	opening := make(chan struct{})
	p := newResilient(func(stop <-chan struct{}) (output, error) {
		close(opening)
		<-stop
		return nil, io.ErrClosedPipe
	})
	if err := p.Push([]byte{1}); err != nil {
		t.Fatal(err)
	}
	<-opening
	p.Close()
	if !errors.Is(p.Push([]byte{2}), io.ErrClosedPipe) {
		t.Fatal("accepted packet after shutdown")
	}
}

func TestConcurrentPlaybackControls(t *testing.T) {
	p := newResilient(func(<-chan struct{}) (output, error) { return &testDevice{}, nil })
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for i := range 500 {
				p.SetVolume(i%101, i%3 == 0)
				p.Push([]byte{1})
				if i%17 == 0 {
					p.Flush()
				}
				p.Played()
				p.Unavailable()
			}
			p.Close()
		})
	}
	wg.Wait()
}
