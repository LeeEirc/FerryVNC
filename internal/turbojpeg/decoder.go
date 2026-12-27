// Package turbojpeg optionally decodes JPEG rectangles directly into the RFB
// framebuffer format. Loading the native library is deferred until first use.
package turbojpeg

import (
	"errors"
	"math"
	"sync"
)

var (
	ErrUnavailable = errors.New("TurboJPEG unavailable")
	errDimensions  = errors.New("invalid TurboJPEG buffer or dimensions")
	errDecode      = errors.New("TurboJPEG decompression failed")
)

type library struct {
	create  func() uintptr
	destroy func(uintptr)
	decode  func(uintptr, []byte, []byte, int32, int32) error
}

// Keep the library loaded for the life of the process, including when the
// last session closes. Only decompression handles are per worker.
var open = sync.OnceValue(load)

// Decoder owns one native handle. Its methods must not run concurrently.
type Decoder struct {
	lib    *library
	handle uintptr
}

func New() (*Decoder, error) {
	return newDecoder(open())
}

func newDecoder(lib *library) (*Decoder, error) {
	if lib == nil {
		return nil, ErrUnavailable
	}
	h := lib.create()
	if h == 0 {
		return nil, ErrUnavailable
	}
	return &Decoder{lib, h}, nil
}

// Decode writes tightly packed BGRX pixels with a zero padding byte.
// src and dst must not overlap. On error the caller must discard the pixels.
func (d *Decoder) Decode(src, dst []byte, width, height int) error {
	if d == nil || d.handle == 0 {
		return ErrUnavailable
	}
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 ||
		width > len(dst)/4/height || len(src) == 0 || uint64(len(src)) > math.MaxUint32 {
		return errDimensions
	}
	dst = dst[:4*width*height]
	if err := d.lib.decode(d.handle, src, dst, int32(width), int32(height)); err != nil {
		return err
	}
	// TJPF_BGRX leaves X unspecified. Match the Go decoder on every platform.
	for i := 3; i < len(dst); i += 4 {
		dst[i] = 0
	}
	return nil
}

func (d *Decoder) Close() {
	if d != nil && d.handle != 0 {
		d.lib.destroy(d.handle)
		d.handle = 0
	}
}
