// Package h264 provides the FFmpeg backend shared by RFB H.264 rectangles
// and complete HEVC access units from Apple Screen Sharing.
package h264

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const MaxPayload = 16 << 20

var (
	ErrUnavailable = errors.New("H.264 decoder unavailable")
	errFrame       = errors.New("invalid video frame or rectangle")
	backend        = sync.OnceValue(load)
)

// Decoder retains reference frames, independent of the displayed pixels.
// Calls on the same decoder, including Close, must be serialized.
type Decoder interface {
	Decode(src, bgrx []byte) error
	Close()
}

type factory func(width, height int, preference *Preference) (Decoder, error)

type codecs struct{ avc, hevc factory }

// Preference belongs to one connection, including its active rectangles
// and any newly negotiated streams. The zero value selects automatic decoding.
type Preference struct {
	software            atomic.Bool
	mu                  sync.Mutex
	avcRetry, hevcRetry time.Time
}

// SetSoftware is safe to call while decoding. Existing streams apply a
// change at an independently decodable picture.
func (p *Preference) SetSoftware(software bool) bool {
	return p.software.Swap(software) != software
}

const hardwareCooldown = 30 * time.Second

// A failed configuration must not disable a different codec or connection.
// New rectangles share the cooldown, even when a server resets them often.
func (p *Preference) canTry(avc bool) bool {
	if p.software.Load() {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	after := p.hevcRetry
	if avc {
		after = p.avcRetry
	}
	return !time.Now().Before(after)
}

func (p *Preference) failed(avc bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	after := time.Now().Add(hardwareCooldown)
	if avc {
		p.avcRetry = after
	} else {
		p.hevcRetry = after
	}
}

func Available() bool { return backend().avc != nil }

func HEVCAvailable() bool { return backend().hevc != nil }

// NewHEVC accepts one complete Annex B picture per call. The transport has
// already reassembled the NAL units and identified access unit boundaries.
func NewHEVC(width, height int) (Decoder, error) {
	return (*Preference)(nil).NewHEVC(width, height)
}

// NewHEVC follows the connection's decoding preference.
func (p *Preference) NewHEVC(width, height int) (Decoder, error) {
	if !ValidSize(width, height) {
		return nil, errFrame
	}
	if f := backend().hevc; f != nil {
		return f(width, height, p)
	}
	return nil, errors.New("HEVC decoder unavailable")
}

// ValidSize reports whether a single video rectangle fits the decoder limits.
func ValidSize(width, height int) bool {
	return width > 0 && height > 0 && width <= 8192 && height <= 8192 && width*height <= 16<<20
}

// New accepts a bounded rectangle, including a crop of a padded video frame.
func New(width, height int) (Decoder, error) {
	return (*Preference)(nil).New(width, height)
}

// New follows the connection's decoding preference for H.264.
func (p *Preference) New(width, height int) (Decoder, error) {
	if !ValidSize(width, height) {
		return nil, errFrame
	}
	f := backend().avc
	if f == nil {
		return nil, ErrUnavailable
	}
	return f(width, height, p)
}
