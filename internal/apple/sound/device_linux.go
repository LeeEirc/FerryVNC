//go:build !android && (amd64 || arm64)

package sound

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

const fdkLibrary = "libfdk-aac.so.2"

func bind(name string, functions map[string]any) error {
	arch := "x86_64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	paths := []string{"/usr/lib/" + arch + "-linux-gnu", "/usr/lib64", "/usr/lib", "/usr/local/lib"}
	if name == fdkLibrary {
		if exe, err := os.Executable(); err == nil && filepath.IsAbs(exe) {
			// Never let a system copy hide a broken bundled decoder.
			if _, err := os.Stat(filepath.Join(filepath.Dir(exe), name)); !os.IsNotExist(err) {
				paths = []string{filepath.Dir(exe)}
			}
		}
	}
	for _, dir := range paths {
		lib, err := purego.Dlopen(filepath.Join(dir, name), purego.RTLD_LOCAL|purego.RTLD_NOW)
		if err != nil {
			continue
		}
		for symbol, fn := range functions {
			addr, err := purego.Dlsym(lib, symbol)
			if err != nil {
				purego.Dlclose(lib)
				return fmt.Errorf("%w (%s: %v)", ErrUnavailable, symbol, err)
			}
			purego.RegisterFunc(fn, addr)
		}
		return nil
	}
	return fmt.Errorf("%w (%s)", ErrUnavailable, name)
}

// The nonblocking PulseAudio API also works with PipeWire's pulse server.
// One private mainloop per output, driven only from the playback worker.
type pulse struct {
	newLoop      func() uintptr
	loopAPI      func(uintptr) uintptr
	iterate      func(uintptr, int32, uintptr) int32
	freeLoop     func(uintptr)
	newContext   func(uintptr, string) uintptr
	connect      func(uintptr, uintptr, uint32, uintptr) int32
	contextState func(uintptr) int32
	disconnect   func(uintptr)
	freeContext  func(uintptr)
	newStream    func(uintptr, string, *sampleSpec, uintptr) uintptr
	play         func(uintptr, uintptr, *bufferAttr, uint32, uintptr, uintptr) int32
	streamState  func(uintptr) int32
	writable     func(uintptr) uintptr
	write        func(uintptr, *int16, uintptr, uintptr, int64, uint32) int32
	stop         func(uintptr) int32
	freeStream   func(uintptr)
}

type sampleSpec struct {
	format, rate uint32
	channels     uint8
}

type bufferAttr struct {
	maxLength, targetLength, prebuffer, minRequest, fragmentSize uint32
}

var loadPulse = sync.OnceValues(func() (*pulse, error) {
	p := new(pulse)
	err := bind("libpulse.so.0", map[string]any{
		"pa_mainloop_new":            &p.newLoop,
		"pa_mainloop_get_api":        &p.loopAPI,
		"pa_mainloop_iterate":        &p.iterate,
		"pa_mainloop_free":           &p.freeLoop,
		"pa_context_new":             &p.newContext,
		"pa_context_connect":         &p.connect,
		"pa_context_get_state":       &p.contextState,
		"pa_context_disconnect":      &p.disconnect,
		"pa_context_unref":           &p.freeContext,
		"pa_stream_new":              &p.newStream,
		"pa_stream_connect_playback": &p.play,
		"pa_stream_get_state":        &p.streamState,
		"pa_stream_writable_size":    &p.writable,
		"pa_stream_write":            &p.write,
		"pa_stream_disconnect":       &p.stop,
		"pa_stream_unref":            &p.freeStream,
	})
	if err != nil {
		return nil, err
	}
	return p, nil
})

func deviceAPIAvailable() bool { _, err := loadPulse(); return err == nil }

type device struct {
	api               *pulse
	loop, ctx, stream uintptr
}

func openDevice(stop <-chan struct{}) (*device, error) {
	p, err := loadPulse()
	if err != nil {
		return nil, err
	}
	d := &device{api: p, loop: p.newLoop()}
	if d.loop == 0 {
		return nil, ErrUnavailable
	}
	if err := d.initialize(stop); err != nil {
		d.close()
		return nil, err
	}
	return d, nil
}

func (d *device) initialize(stop <-chan struct{}) error {
	p := d.api
	d.ctx = p.newContext(p.loopAPI(d.loop), "FerryVNC")
	const noAutospawn = 1
	if d.ctx == 0 || p.connect(d.ctx, 0, noAutospawn, 0) < 0 {
		return fmt.Errorf("%w (PulseAudio server)", ErrUnavailable)
	}
	if err := waitReady(stop, d.ready); err != nil {
		return err
	}
	spec := sampleSpec{3, sampleRate, channels} // PA_SAMPLE_S16LE
	d.stream = p.newStream(d.ctx, "Apple Screen Sharing", &spec, 0)
	attr := bufferAttr{8 * packetBytes, 4 * packetBytes, 2 * packetBytes, packetBytes, ^uint32(0)}
	const adjustLatency = 0x2000
	// Leave the sink unspecified so the server can migrate the stream
	// when the default changes and retain user-selected stream routing.
	if d.stream == 0 || p.play(d.stream, 0, &attr, adjustLatency, 0, 0) < 0 {
		return fmt.Errorf("%w (PulseAudio playback)", ErrUnavailable)
	}
	return waitReady(stop, d.ready)
}

func (d *device) ready() (bool, error) {
	p := d.api
	// Drain pending callbacks, with a bound so a busy server cannot stall
	// playback or shutdown. Never enter the blocking mainloop.
	for range 16 {
		n := p.iterate(d.loop, 0, 0)
		if n < 0 {
			return false, ErrUnavailable
		}
		if n == 0 {
			break
		}
	}
	const contextReady, streamReady = 4, 2
	if state := p.contextState(d.ctx); state > contextReady {
		return false, fmt.Errorf("%w (PulseAudio connection)", ErrUnavailable)
	} else if state != contextReady {
		return false, nil
	}
	if d.stream == 0 {
		return true, nil
	}
	if state := p.streamState(d.stream); state > streamReady {
		return false, fmt.Errorf("%w (PulseAudio stream)", ErrUnavailable)
	} else if state != streamReady {
		return false, nil
	}
	size := p.writable(d.stream)
	if size == ^uintptr(0) {
		return false, ErrUnavailable
	}
	return size >= packetBytes, nil
}

func (d *device) write(samples []int16, stop <-chan struct{}) error {
	if err := waitReady(stop, d.ready); err != nil {
		return err
	}
	// A nil free callback instructs libpulse to copy the PCM immediately.
	if d.api.write(d.stream, &samples[0], packetBytes, 0, 0, 0) < 0 {
		return ErrUnavailable
	}
	_, err := d.ready()
	return err
}

func (d *device) close() {
	if d.stream != 0 {
		d.api.stop(d.stream)
		d.api.freeStream(d.stream)
	}
	if d.ctx != 0 {
		d.api.disconnect(d.ctx)
		d.api.freeContext(d.ctx)
	}
	d.api.freeLoop(d.loop)
}
