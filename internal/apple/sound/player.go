// Package sound plays Apple Screen Sharing's PT 101 audio. The transport owns
// RTP sequencing, authentication and decryption. Each payload is one raw
// AAC-ELD-SBR access unit, without an ADTS or MPEG4-GENERIC header.
package sound

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"time"
)

var (
	ErrUnavailable = errors.New("当前系统不支持 Apple 屏幕共享音频播放")
	errPayload     = errors.New("Apple 音频包长度无效")
)

// MaxPayload bounds a single raw AAC access unit in bytes.
const MaxPayload = 2048

type output interface {
	write([]byte, <-chan struct{}) error
	setVolume(int) error
	close()
}

type opener func(<-chan struct{}) (output, error)

// Player owns a single decoder and output queue. Close releases both.
type Player struct {
	mu                 sync.Mutex
	pending            chan []byte
	stop, wake, done   chan struct{}
	volume             int
	muted, unavailable bool
	played             uint64
	err                error
}

// Output is the same playback worker in recoverable mode.
type Output = Player

func newPlayer() *Player {
	return &Player{
		pending: make(chan []byte, 4), volume: 100, stop: make(chan struct{}),
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

// New opens the default device synchronously and reports device failures
// to the caller. Use NewResilient for a long-running screen-sharing session.
func New() (*Player, error) {
	return start(openOutput)
}

func start(open opener) (*Player, error) {
	p := newPlayer()
	ready := make(chan error, 1)
	go p.run(open, ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return p, nil
}

// NewResilient opens the current default device on the first packet. While
// unavailable, discard audio and retry at most once per second as data arrives.
func NewResilient() *Output {
	return newResilient(openOutput)
}

func newResilient(open opener) *Output {
	p := newPlayer()
	go p.run(open, nil)
	return p
}

// All device operations run on one worker. WASAPI also pins this worker to
// its COM apartment. Never hold the queue lock across a native call.
func (p *Player) run(open opener, ready chan error) {
	defer close(p.done)
	var q output
	var stop chan struct{}
	var retryAt time.Time
	level := 100
	if ready != nil {
		stop = p.stop
		var err error
		q, err = open(stop)
		ready <- err
		if err != nil {
			return
		}
	}
	defer func() {
		if q != nil {
			q.close()
		}
	}()
	for {
		p.mu.Lock()
		if p.err != nil {
			p.mu.Unlock()
			return
		}
		want := p.volume
		if p.muted {
			want = 0
		}
		var err error
		switch {
		case stop != p.stop:
			stop = p.stop
			p.mu.Unlock()
			if q != nil {
				q.close()
				q = nil
			}
			continue
		case q == nil && len(p.pending) > 0 && !time.Now().Before(retryAt):
			p.mu.Unlock()
			q, err = open(stop)
			level = 100
		case q != nil && level != want:
			p.mu.Unlock()
			level = want
			err = q.setVolume(level)
		case len(p.pending) > 0:
			packet := <-p.pending
			p.mu.Unlock()
			if q == nil { // Discard stale packets during the device retry delay.
				continue
			}
			err = q.write(packet, stop)
			if err == nil {
				p.mu.Lock()
				if stop == p.stop && p.err == nil {
					p.unavailable = false
					p.played++
				}
				p.mu.Unlock()
			}
		default:
			p.mu.Unlock()
			<-p.wake
			continue
		}
		if err == nil {
			continue
		}
		p.mu.Lock()
		if stop == p.stop && p.err == nil {
			p.unavailable = true
			if ready != nil {
				p.err = err
			} else {
				retryAt = time.Now().Add(time.Second)
			}
		}
		p.mu.Unlock()
		if q != nil {
			q.close()
			q = nil
		}
	}
}

func (p *Player) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Push copies a decrypted PT 101 payload. Discard the oldest pending packet
// under pressure so the media reader never waits on the audio device.
func (p *Player) Push(payload []byte) error {
	if len(payload) == 0 || len(payload) > MaxPayload {
		return errPayload
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if len(p.pending) == cap(p.pending) {
		<-p.pending
	}
	p.pending <- bytes.Clone(payload)
	p.signal()
	return nil
}

// SetVolume controls only this stream. Muting keeps the requested level
// and the decoder running so unmuting resumes from current audio.
func (p *Player) SetVolume(volume int, muted bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.volume, p.muted = min(100, max(0, volume)), muted
	p.signal()
}

// The FDK backend owns its interleaved signed PCM buffer until the next
// decode. A level of 0..100 only attenuates, so no saturation is needed.
func applyGain(samples []int16, level int) {
	switch level {
	case 100:
		return
	case 0:
		clear(samples)
	default:
		for i, sample := range samples {
			samples[i] = int16(int(sample) * level / 100)
		}
	}
}

// Unavailable reports a device or decoder failure until playback resumes.
func (p *Player) Unavailable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unavailable
}

// Played counts packets successfully submitted to a device across flushes
// and reconnects. It does not measure when they reach the speakers.
func (p *Player) Played() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.played
}

// Flush interrupts an outstanding write, drops old packets, and resets
// both codec and device buffers on the worker before playing new data.
func (p *Player) Flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return
	}
	close(p.stop)
	p.stop = make(chan struct{})
	for len(p.pending) > 0 {
		<-p.pending
	}
	p.signal()
}

func (p *Player) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.err == nil {
		p.err = io.ErrClosedPipe
		close(p.stop)
		p.signal()
	}
	p.mu.Unlock()
	<-p.done
}
