package media

import (
	"errors"
	"net"
	"time"

	"github.com/pion/rtp"
)

func (n *network) setAudioState(retrying, stopped bool) {
	n.mu.Lock()
	n.stats.AudioRetrying, n.stats.AudioStopped = retrying, stopped
	n.mu.Unlock()
}

// A connected UDP socket can report a transient network error on either
// Read or a receiver report. Resume the same stream to retain the local port,
// sender clock, packet history and SRTP/SRTCP state. Video runs independently.
func (r *Receiver) receiveAudio(s *streams, deliver func(*rtp.Packet, bool) error) {
	var delay time.Duration
	var deliveryFailed bool
	accept := func(p arrival) error {
		if delay != 0 {
			delay = 0
			r.network.setAudioState(false, false)
		}
		err := deliver(p.Packet, true)
		deliveryFailed = err != nil
		return err
	}
	for {
		err := s.audio.receive(true, accept)
		select {
		case <-s.stopped:
			return
		default:
		}
		// Retry socket I/O only. Don't replay a failed application callback,
		// retry a closed socket or reset a failed protocol context.
		var op *net.OpError
		if deliveryFailed || errors.Is(err, net.ErrClosed) || !errors.As(err, &op) {
			r.network.setAudioState(false, true)
			return
		}
		// Leave time to read even when every one-second report fails.
		delay = min(500*time.Millisecond, max(50*time.Millisecond, 2*delay))
		r.network.setAudioState(true, false)
		select {
		case <-s.stopped: // includes cancellation and replacement on resize
			return
		case <-time.After(delay):
		}
		r.network.mu.Lock()
		r.network.stats.AudioRetries++
		r.network.mu.Unlock()
	}
}
