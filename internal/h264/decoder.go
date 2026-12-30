// Package h264 provides the FFmpeg backend shared by RFB H.264 rectangles
// and complete HEVC access units from Apple Screen Sharing.
package h264

import (
	"errors"
	"sync"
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

type factory func(width, height int) (Decoder, error)

type codecs struct{ avc, hevc factory }

func Available() bool { return backend().avc != nil }

func HEVCAvailable() bool { return backend().hevc != nil }

// NewHEVC accepts one complete Annex B picture per call. The transport has
// already reassembled the NAL units and identified access unit boundaries.
func NewHEVC(width, height int) (Decoder, error) {
	if !ValidSize(width, height) {
		return nil, errFrame
	}
	if f := backend().hevc; f != nil {
		return f(width, height)
	}
	return nil, errors.New("HEVC decoder unavailable")
}

// ValidSize reports whether a single video rectangle fits the decoder limits.
func ValidSize(width, height int) bool {
	return width > 0 && height > 0 && width <= 8192 && height <= 8192 && width*height <= 16<<20
}

// New accepts a bounded rectangle, including a crop of a padded video frame.
func New(width, height int) (Decoder, error) {
	if !ValidSize(width, height) {
		return nil, errFrame
	}
	f := backend().avc
	if f == nil {
		return nil, ErrUnavailable
	}
	return f(width, height)
}
