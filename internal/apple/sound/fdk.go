//go:build (windows || linux) && !android && (amd64 || arm64)

package sound

import (
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	sampleRate  = 48000
	frameCount  = 480
	channels    = 2
	packetBytes = frameCount * channels * 2
)

// FDK-AAC 2.x public ABI. One transport layer, each RTP payload is a complete
// raw access unit. The same AudioSpecificConfig is in the macOS ES descriptor.
type fdk struct {
	open   func(int32, uint32) uintptr
	config func(uintptr, **byte, *uint32) int32
	fill   func(uintptr, **byte, *uint32, *uint32) int32
	decode func(uintptr, *int16, int32, uint32) int32
	info   func(uintptr) *streamInfo
	close  func(uintptr)
}

type streamInfo struct { // prefix of CStreamInfo
	rate, frames, channels int32
}

var loadFDK = sync.OnceValues(func() (*fdk, error) {
	d := new(fdk)
	err := bind(fdkLibrary, map[string]any{
		"aacDecoder_Open":          &d.open,
		"aacDecoder_ConfigRaw":     &d.config,
		"aacDecoder_Fill":          &d.fill,
		"aacDecoder_DecodeFrame":   &d.decode,
		"aacDecoder_GetStreamInfo": &d.info,
		"aacDecoder_Close":         &d.close,
	})
	if err != nil {
		return nil, err
	}
	return d, nil
})

func Available() bool {
	_, err := loadFDK()
	return err == nil && deviceAPIAvailable()
}

type decoder struct {
	api     *fdk
	handle  uintptr
	samples [frameCount * channels]int16
}

func newDecoder() (*decoder, error) {
	api, err := loadFDK()
	if err != nil {
		return nil, err
	}
	d := &decoder{api: api, handle: api.open(0, 1)} // TT_MP4_RAW
	if d.handle == 0 {
		return nil, ErrUnavailable
	}
	asc := [...]byte{0xf8, 0xe6, 0x51, 0x32, 0xe0, 0}
	ptr, n := &asc[0], uint32(len(asc))
	if status := api.config(d.handle, &ptr, &n); status != 0 {
		d.close()
		return nil, fmt.Errorf("%w (aacDecoder_ConfigRaw %#x)", ErrUnavailable, status)
	}
	return d, nil
}

func (d *decoder) close() { d.api.close(d.handle) }

func (d *decoder) decode(packet []byte) ([]int16, error) {
	if len(packet) == 0 || len(packet) > MaxPayload {
		return nil, errPayload
	}
	data, n := &packet[0], uint32(len(packet))
	left := n
	if status := d.api.fill(d.handle, &data, &n, &left); status != 0 || left != 0 {
		return nil, fmt.Errorf("aacDecoder_Fill (%#x, %d bytes left)", status, left)
	}
	if status := d.api.decode(d.handle, &d.samples[0], int32(len(d.samples)), 0); status != 0 {
		return nil, fmt.Errorf("aacDecoder_DecodeFrame (%#x)", status)
	}
	info := d.api.info(d.handle)
	if info == nil || info.rate != sampleRate || info.frames != frameCount || info.channels != channels {
		return nil, fmt.Errorf("unexpected AAC-ELD output format: %+v", info)
	}
	return d.samples[:], nil
}

type playback struct {
	dec    *decoder
	device *device
	level  int
}

func openOutput(stop <-chan struct{}) (output, error) {
	d, err := newDecoder()
	if err != nil {
		return nil, err
	}
	dev, err := openDevice(stop)
	if err != nil {
		d.close()
		return nil, err
	}
	return &playback{dec: d, device: dev, level: 100}, nil
}

func (p *playback) setVolume(level int) error {
	p.level = level
	return nil
}

func (p *playback) write(packet []byte, stop <-chan struct{}) error {
	samples, err := p.dec.decode(packet)
	if err != nil {
		return err
	}
	applyGain(samples, p.level)
	return p.device.write(samples, stop)
}

func (p *playback) close() {
	p.device.close()
	p.dec.close()
}

// Poll only when the device has no room. Neither a stalled device nor a
// disconnected audio server should prevent the transport from shutting down.
func waitReady(stop <-chan struct{}, ready func() (bool, error)) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if ok, err := ready(); err != nil || ok {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (audio device timed out)", ErrUnavailable)
		}
		select {
		case <-stop:
			return io.ErrClosedPipe
		case <-time.After(2 * time.Millisecond):
		}
	}
}
