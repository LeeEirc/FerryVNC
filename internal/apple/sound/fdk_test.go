//go:build (windows || linux) && !android && (amd64 || arm64)

package sound

import (
	"errors"
	"io"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestOfflineDecode(t *testing.T) {
	if _, err := loadFDK(); err != nil && os.Getenv("FERRY_REQUIRE_AUDIO") != "1" {
		t.Skip(err)
	}
	for _, test := range []struct {
		name   string
		packet []byte
		signal bool
	}{{"left", leftPacket(t), true}, {"silence", silent, false}} {
		t.Run(test.name, func(t *testing.T) {
			d, err := newDecoder()
			if err != nil {
				t.Fatal(err)
			}
			defer d.close()
			var power [channels]int64
			for range 6 {
				samples, err := d.decode(test.packet)
				if err != nil {
					t.Fatal(err)
				}
				if len(samples) != frameCount*channels {
					t.Fatal(len(samples))
				}
				for i, v := range samples {
					power[i%channels] += int64(v) * int64(v)
				}
			}
			t.Logf("decoded 6 × 480 stereo frames, L/R power %v", power)
			if test.signal && (power[0] < 1e6 || power[1] > power[0]/10) {
				t.Fatal("expected signal in left channel only")
			}
			if !test.signal && (power[0] > 1e4 || power[1] > 1e4) {
				t.Fatal("expected silence")
			}
		})
	}
}

// Run only with an isolated virtual PulseAudio sink and capture its monitor
// externally. Never opt into this test on a desktop with physical output.
func TestVirtualSink(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("FERRY_TEST_VIRTUAL_SINK") != "1" {
		t.Skip("requires an isolated virtual PulseAudio output")
	}
	packet := leftPacket(t)
	p, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Deliver one 10 ms packet per tick, as the media transport would.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for range 100 {
		if err := p.Push(packet); err != nil {
			t.Fatal(err)
		}
		<-ticker.C
	}
	time.Sleep(200 * time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil || len(p.pending) != 0 {
		t.Fatalf("virtual output did not drain: pending %d, error %v", len(p.pending), p.err)
	}
	t.Log("submitted 100 left-channel packets to the virtual sink")
}

func TestNoDevice(t *testing.T) {
	if os.Getenv("FERRY_TEST_NO_AUDIO_DEVICE") != "1" {
		t.Skip("requires an unavailable default output device")
	}
	if _, err := loadFDK(); err != nil {
		t.Fatal(err)
	}
	p, err := New()
	if p != nil {
		p.Close()
		t.Fatal("unexpected audio device")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	t.Log(err)
}

func TestDeviceSilence(t *testing.T) {
	if os.Getenv("FERRY_TEST_AUDIO_DEVICE") != "1" {
		t.Skip("requires a default output device")
	}
	if !Available() {
		t.Fatal("audio was not advertised")
	}
	q, err := openOutput(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()
	// Exceed the native queue length to exercise actual device consumption.
	for range 2 {
		started := time.Now()
		for range 30 {
			if err := q.write(silent, nil); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("submitted 30 silent frames (300 ms) in %v", time.Since(started))
		time.Sleep(200 * time.Millisecond)
	}
}

func TestDeviceWaitCancellation(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	if err := waitReady(stop, func() (bool, error) { return false, nil }); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}
