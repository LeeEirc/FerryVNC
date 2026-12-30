// Package h264 decodes complete, low-latency H.264 access units for a single
// RFB rectangle. Prefer the packaged FFmpeg libraries when loading on demand.
package h264

import (
	"errors"
	"sync"
)

const MaxPayload = 16 << 20

var (
	ErrUnavailable = errors.New("H.264 decoder unavailable")
	errFrame       = errors.New("invalid H.264 frame or rectangle")
	backend        = sync.OnceValue(load)
)

// Decoder retains reference frames, independent of the displayed pixels.
// Calls on the same decoder, including Close, must be serialized.
type Decoder interface {
	Decode(src, bgrx []byte) error
	Close()
}

type factory func(width, height int) (Decoder, error)

func Available() bool { return backend() != nil }

// ValidSize reports whether a single video rectangle fits the decoder limits.
func ValidSize(width, height int) bool {
	return width > 0 && height > 0 && width <= 8192 && height <= 8192 && width*height <= 16<<20
}

// New accepts a bounded rectangle, including a crop of a padded video frame.
func New(width, height int) (Decoder, error) {
	if !ValidSize(width, height) {
		return nil, errFrame
	}
	f := backend()
	if f == nil {
		return nil, ErrUnavailable
	}
	return f(width, height)
}
