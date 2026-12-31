//go:build darwin && !ios && (amd64 || arm64)

package sound

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// AudioQueue handles both compressed playback and conversion to the output
// device's native sample rate. Structures use the 64-bit AudioToolbox ABI.
type format struct {
	rate                                                                          float64
	codec, flags, packetBytes, packetFrames, frameBytes, channels, bits, reserved uint32
}

type packetDescription struct {
	offset       int64
	frames, size uint32
}

// Only the public prefix of an AudioQueueBuffer allocated by macOS.
type buffer struct {
	capacity uint32
	data     *byte
	size     uint32
}

type library struct {
	handle, callback uintptr
	create           func(*format, uintptr, uintptr, uintptr, uintptr, uint32, *uintptr) int32
	property         func(uintptr, uint32, *byte, uint32) int32
	parameter        func(uintptr, uint32, float32) int32
	allocate         func(uintptr, uint32, **buffer) int32
	enqueue          func(uintptr, *buffer, uint32, *packetDescription) int32
	start            func(uintptr, uintptr) int32
	dispose          func(uintptr, uint8) int32
}

var load = sync.OnceValues(func() (*library, error) {
	h, err := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LOCAL|purego.RTLD_NOW)
	if err != nil {
		return nil, ErrUnavailable
	}
	a := &library{handle: h}
	for name, target := range map[string]any{
		"AudioQueueNewOutput":      &a.create,
		"AudioQueueSetProperty":    &a.property,
		"AudioQueueSetParameter":   &a.parameter,
		"AudioQueueAllocateBuffer": &a.allocate,
		"AudioQueueEnqueueBuffer":  &a.enqueue,
		"AudioQueueStart":          &a.start,
		"AudioQueueDispose":        &a.dispose,
	} {
		ptr, err := purego.Dlsym(h, name)
		if err != nil {
			purego.Dlclose(h)
			return nil, ErrUnavailable
		}
		purego.RegisterFunc(target, ptr)
	}
	a.callback = purego.NewCallback(recycle)
	return a, nil
})

func Available() bool {
	_, err := load()
	return err == nil
}

// One callback for the process. AudioToolbox retains only a numeric token.
// Disposal can race a callback, so never close the buffer-recycling channel.
var outputs sync.Map
var nextID atomic.Uintptr

func recycle(id, _ uintptr, b *buffer) {
	if v, ok := outputs.Load(id); ok {
		select {
		case v.(*queue).free <- b:
		default:
		}
	}
}

type queue struct {
	api     *library
	id, ref uintptr
	free    chan *buffer
	prime   int
}

// ISO/IEC 14496 ES_Descriptor with short-form descriptor lengths. The ASC
// is reproduced by afconvert -d aacf@48000#480 -c 2 -b 80000 for stereo PCM.
var cookie = []byte{
	3, 29, 0, 1, 0, // ES 1
	4, 21, 0x40, 0x15, 0, 6, 0, 0, 1, 0x38, 0x80, 0, 1, 0x38, 0x80, // MPEG-4 Audio
	5, 6, 0xf8, 0xe6, 0x51, 0x32, 0xe0, 0, // ELD, 48 kHz, stereo, 480 frames, SBR
	6, 1, 2, // SLConfig
}

func openOutput(_ <-chan struct{}) (output, error) {
	a, err := load()
	if err != nil {
		return nil, err
	}
	q := &queue{api: a, id: nextID.Add(1), free: make(chan *buffer, 8), prime: 3}
	// Leave CurrentDevice unset so AudioQueue tracks the system output.
	in := format{rate: 48000, codec: 0x61616366, packetFrames: 480, channels: 2} // 'aacf'
	if status := a.create(&in, a.callback, q.id, 0, 0, 0, &q.ref); status != 0 {
		return nil, fmt.Errorf("%w (AudioQueueNewOutput %d)", ErrUnavailable, status)
	}
	if status := a.property(q.ref, 0x61716d63, &cookie[0], uint32(len(cookie))); status != 0 { // 'aqmc'
		q.close()
		return nil, fmt.Errorf("%w (AudioQueueSetProperty %d)", ErrUnavailable, status)
	}
	for range cap(q.free) {
		var b *buffer
		if status := a.allocate(q.ref, MaxPayload, &b); status != 0 {
			q.close()
			return nil, fmt.Errorf("%w (AudioQueueAllocateBuffer %d)", ErrUnavailable, status)
		}
		q.free <- b
	}
	outputs.Store(q.id, q)
	return q, nil
}

func (q *queue) setVolume(level int) error {
	const volume = 1 // kAudioQueueParam_Volume
	if status := q.api.parameter(q.ref, volume, float32(level)/100); status != 0 {
		return fmt.Errorf("AudioQueueSetParameter (%d)", status)
	}
	return nil
}

func (q *queue) write(payload []byte, stop <-chan struct{}) error {
	var b *buffer
	select {
	case <-stop:
		return nil
	case b = <-q.free:
	default:
		// A disappeared device may never return its buffers.
		select {
		case <-stop:
			return nil
		case b = <-q.free:
		case <-time.After(2 * time.Second):
			return fmt.Errorf("%w (AudioQueue stalled)", ErrUnavailable)
		}
	}
	if len(payload) > int(b.capacity) {
		return errPayload
	}
	copy(unsafe.Slice(b.data, len(payload)), payload)
	b.size = uint32(len(payload))
	desc := packetDescription{size: b.size}
	if status := q.api.enqueue(q.ref, b, 1, &desc); status != 0 {
		return fmt.Errorf("AudioQueueEnqueueBuffer (%d)", status)
	}
	// Wait for 30 ms of media before starting playback.
	if q.prime > 0 {
		q.prime--
		if q.prime == 0 {
			if status := q.api.start(q.ref, 0); status != 0 {
				return fmt.Errorf("AudioQueueStart (%d)", status)
			}
		}
	}
	return nil
}

func (q *queue) close() {
	outputs.Delete(q.id)
	q.api.dispose(q.ref, 1) // synchronous, releases every allocated buffer
}
