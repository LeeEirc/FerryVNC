//go:build amd64 || arm64

package sound

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/windows"
)

const fdkLibrary = "libfdk-aac-2.dll"

func bind(name string, functions map[string]any) error {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return ErrUnavailable
	}
	lib, err := windows.LoadLibraryEx(filepath.Join(filepath.Dir(exe), name), 0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return fmt.Errorf("%w (%s: %v)", ErrUnavailable, name, err)
	}
	for symbol, fn := range functions {
		addr, err := windows.GetProcAddress(lib, symbol)
		if err != nil {
			windows.FreeLibrary(lib)
			return fmt.Errorf("%w (%s: %v)", ErrUnavailable, symbol, err)
		}
		purego.RegisterFunc(fn, addr)
	}
	return nil
}

var createInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

func deviceAPIAvailable() bool { return createInstance.Find() == nil }

// COM interface identifiers from mmdeviceapi.h and audioclient.h.
var (
	deviceEnumerator, _ = windows.GUIDFromString("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidEnumerator, _    = windows.GUIDFromString("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidClient, _        = windows.GUIDFromString("{1CB9AD4C-DBFA-4C32-B178-C2F568A703B2}")
	iidRender, _        = windows.GUIDFromString("{F294ACFC-3146-4483-A7BF-ADDCA7C260E2}")
)

type comObject struct{ table *[15]uintptr }

// Vtable slots in IUnknown, IMMDeviceEnumerator, IMMDevice,
// IAudioClient and IAudioRenderClient, respectively.
const (
	release         = 2
	defaultEndpoint = 4
	activateClient  = 3
	deviceID        = 5
	initialize      = 3
	bufferSize      = 4
	currentPadding  = 6
	startClient     = 10
	stopClient      = 11
	getService      = 14
	getBuffer       = 3
	releaseBuffer   = 4
)

//go:uintptrescapes
func (o *comObject) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("%w (WASAPI HRESULT %#08x)", ErrUnavailable, uint32(hr))
	}
	return nil
}

type device struct {
	enumerator, client, render *comObject
	id                         string
	nextCheck                  time.Time
	capacity                   uint32
	started                    bool
}

func openDevice(_ <-chan struct{}) (*device, error) {
	runtime.LockOSThread()
	// S_FALSE also requires a matching CoUninitialize.
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("%w (CoInitializeEx: %v)", ErrUnavailable, err)
	}
	d := new(device)
	if err := d.initialize(); err != nil {
		d.close()
		return nil, err
	}
	return d, nil
}

const clsctxAll = 0x17

func (d *device) initialize() error {
	hr, _, _ := createInstance.Call(uintptr(unsafe.Pointer(&deviceEnumerator)), 0, clsctxAll, uintptr(unsafe.Pointer(&iidEnumerator)), uintptr(unsafe.Pointer(&d.enumerator)))
	if int32(hr) < 0 {
		return fmt.Errorf("%w (CoCreateInstance %#08x)", ErrUnavailable, uint32(hr))
	}
	return d.useDefaultEndpoint()
}

// An active WASAPI client keeps rendering to its original endpoint even
// after the system default has changed. Rebind on the playback thread and
// preserve the AAC decoder state across output changes.
func (d *device) useDefaultEndpoint() error {
	d.nextCheck = time.Now().Add(time.Second)
	var endpoint *comObject
	// IMMDeviceEnumerator.GetDefaultAudioEndpoint(eRender, eMultimedia).
	if err := d.enumerator.call(defaultEndpoint, 0, 1, uintptr(unsafe.Pointer(&endpoint))); err != nil {
		return err
	}
	defer endpoint.call(release)
	var rawID *uint16
	if err := endpoint.call(deviceID, uintptr(unsafe.Pointer(&rawID))); err != nil {
		return err
	}
	id := windows.UTF16PtrToString(rawID)
	windows.CoTaskMemFree(unsafe.Pointer(rawID))
	if d.client != nil && d.id == id {
		return nil
	}
	d.releaseClient()
	d.id = id
	if err := endpoint.call(activateClient, uintptr(unsafe.Pointer(&iidClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&d.client))); err != nil {
		return err
	}

	// 40 ms shared render buffer. The system converts 16-bit stereo PCM to
	// the endpoint's mix format, including resampling when necessary.
	format := struct {
		tag, channels        uint16
		rate, bytesPerSecond uint32
		block, bits, extra   uint16
	}{1, channels, sampleRate, sampleRate * 4, 4, 16, 0}
	const convert = 0x80000000 | 0x08000000 // AUTOCONVERTPCM | SRC_DEFAULT_QUALITY
	if err := d.client.call(initialize, 0, convert, 400000, 0, uintptr(unsafe.Pointer(&format)), 0); err != nil {
		return err
	}
	if err := d.client.call(bufferSize, uintptr(unsafe.Pointer(&d.capacity))); err != nil {
		return err
	}
	if d.capacity < frameCount {
		return ErrUnavailable
	}
	return d.client.call(getService, uintptr(unsafe.Pointer(&iidRender)), uintptr(unsafe.Pointer(&d.render)))
}

func (d *device) write(samples []int16, stop <-chan struct{}) error {
	if !time.Now().Before(d.nextCheck) {
		if err := d.useDefaultEndpoint(); err != nil {
			return err
		}
	}
	var padding uint32
	err := waitReady(stop, func() (bool, error) {
		err := d.client.call(currentPadding, uintptr(unsafe.Pointer(&padding)))
		return padding <= d.capacity-frameCount, err
	})
	if err != nil {
		return err
	}
	var dst *int16
	if err := d.render.call(getBuffer, frameCount, uintptr(unsafe.Pointer(&dst))); err != nil {
		return err
	}
	copy(unsafe.Slice(dst, frameCount*channels), samples)
	if err := d.render.call(releaseBuffer, frameCount, 0); err != nil {
		return err
	}
	if !d.started && (padding+frameCount >= 3*frameCount || padding+2*frameCount > d.capacity) {
		if err := d.client.call(startClient); err != nil {
			return err
		}
		d.started = true
	}
	return nil
}

func (d *device) releaseClient() {
	if d.started {
		d.client.call(stopClient)
	}
	if d.render != nil {
		d.render.call(release)
	}
	if d.client != nil {
		d.client.call(release)
	}
	d.render, d.client, d.started = nil, nil, false
}

func (d *device) close() {
	d.releaseClient()
	if d.enumerator != nil {
		d.enumerator.call(release)
	}
	windows.CoUninitialize()
	runtime.UnlockOSThread()
}
