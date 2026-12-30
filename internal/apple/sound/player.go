// Package sound plays Apple Screen Sharing's PT 101 audio. The transport owns
// RTP sequencing, authentication and decryption. Each payload is one raw
// AAC-ELD-SBR access unit, without an ADTS or MPEG4-GENERIC header.
package sound

import (
	"bytes"
	"errors"
	"io"
	"sync"
)

var (
	ErrUnavailable = errors.New("当前系统不支持 Apple 屏幕共享音频播放")
	errPayload     = errors.New("Apple 音频包长度无效")
)

const maxPayload = 2048

type output interface {
	write([]byte, <-chan struct{}) error
	close()
}

// Player owns a single decoder and output queue. Close releases both.
type Player struct {
	mu         sync.Mutex
	pending    chan []byte
	stop, done chan struct{}
	err        error
}

func New() (*Player, error) {
	return start(openOutput)
}

// Open and dispose on the playback worker. In particular, WASAPI owns a
// COM apartment on the same OS thread for the lifetime of the player.
func start(open func() (output, error)) (*Player, error) {
	p := &Player{pending: make(chan []byte, 4), stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		defer close(p.done)
		q, err := open()
		ready <- err
		if err != nil {
			return
		}
		defer q.close()
		for {
			select {
			case <-p.stop:
				return
			case packet := <-p.pending:
				if err := q.write(packet, p.stop); err != nil {
					p.mu.Lock()
					p.err = err
					p.mu.Unlock()
					return
				}
			}
		}
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return p, nil
}

// Push copies a decrypted PT 101 payload. Discard the oldest pending packet
// under pressure so the media reader never waits on the audio device.
func (p *Player) Push(payload []byte) error {
	if len(payload) == 0 || len(payload) > maxPayload {
		return errPayload
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if len(p.pending) == cap(p.pending) {
		select {
		case <-p.pending:
		default:
		}
	}
	p.pending <- bytes.Clone(payload)
	return nil
}

func (p *Player) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.err == nil {
		p.err = io.ErrClosedPipe
		close(p.stop)
	}
	p.mu.Unlock()
	<-p.done
}
