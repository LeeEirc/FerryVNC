//go:build !no_h264 && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package h264

import (
	"runtime"
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

// All contexts in one library share an AVHWDevice. The codec has its own
// AVBufferRef, so closing one decoder cannot invalidate another's frames.
type hardwareLibrary struct {
	label    string
	kind     int32
	create   func(*uintptr, int32, uintptr, uintptr, int32) int32
	unref    func(*uintptr)
	setup    func(uintptr, uintptr, uintptr) int32
	transfer func(*frame, *frame, int32) int32
	reset    func(*frame)

	mu     sync.Mutex
	device uintptr
	users  int
	retry  time.Time
}

func bindHardware(util, codec uintptr) *hardwareLibrary {
	var name string
	hw := &hardwareLibrary{}
	switch runtime.GOOS {
	case "windows":
		name, hw.label = "d3d11va", "D3D11VA"
	case "linux":
		name, hw.label = "vaapi", "VA-API"
	case "darwin":
		name, hw.label = "videotoolbox", "VideoToolbox"
	}
	var find func(string) int32
	for _, entry := range []struct {
		lib  uintptr
		name string
		dst  any
	}{
		{codec, "avcodec_ferry_hw_setup", &hw.setup},
		{util, "av_hwdevice_find_type_by_name", &find},
		{util, "av_hwdevice_ctx_create", &hw.create},
		{util, "av_buffer_unref", &hw.unref},
		{util, "av_hwframe_transfer_data", &hw.transfer},
		{util, "av_frame_unref", &hw.reset},
	} {
		p, err := symbol(entry.lib, entry.name)
		if err != nil || p == 0 {
			return nil
		}
		purego.RegisterFunc(entry.dst, p)
	}
	hw.kind = find(name)
	if hw.kind <= 0 { // AV_HWDEVICE_TYPE_NONE
		return nil
	}
	return hw
}

type hardwareContext struct {
	lib    *library
	format int32
	output *frame
	active bool
}

// setupHardware runs before avcodec_open2. Only cache failure to open the
// device itself: an unsupported HEVC profile must not disable H.264.
func (l *library) setupHardware(ctx, codec uintptr) (*hardwareContext, error) {
	hw := l.hw
	if hw == nil || ctx == 0 || codec == 0 {
		return nil, ErrUnavailable
	}
	hw.mu.Lock()
	defer hw.mu.Unlock()
	if time.Now().Before(hw.retry) {
		return nil, ErrUnavailable
	}
	if hw.device == 0 {
		// NULL selects the platform's default adapter or render node.
		if hw.create(&hw.device, hw.kind, 0, 0, 0) < 0 || hw.device == 0 {
			hw.retry = time.Now().Add(hardwareCooldown)
			return nil, ErrUnavailable
		}
	}
	output := l.allocFrame()
	if output != nil {
		format := hw.setup(ctx, codec, hw.device)
		if format >= 0 {
			hw.users++
			return &hardwareContext{lib: l, format: format, output: output}, nil
		}
		l.freeFrame(&output)
	}
	if hw.users == 0 {
		hw.unref(&hw.device)
	}
	return nil, ErrUnavailable
}

func (h *hardwareContext) close() {
	if h == nil || h.lib == nil {
		return
	}
	h.lib.freeFrame(&h.output)
	hw := h.lib.hw
	h.lib = nil
	hw.mu.Lock()
	defer hw.mu.Unlock()
	hw.users--
	if hw.users == 0 {
		hw.unref(&hw.device)
	}
}

func (h *hardwareContext) name() string {
	if h == nil || h.lib == nil || !h.active {
		return ""
	}
	return h.lib.hw.label
}

// Download only a real hardware surface. FFmpeg can return a software
// picture when a stream is reconfigured or a driver rejects its profile.
func (h *hardwareContext) download(src *frame) (*frame, error) {
	h.active = false
	if src == nil || src.format != h.format {
		return nil, errFrame
	}
	l := h.lib
	hw := l.hw
	out := h.output
	hw.reset(out)
	if hw.transfer(out, src, 0) < 0 || out.width != src.width || out.height != src.height || out.format < 0 {
		return nil, errFrame
	}
	switch out.format {
	case l.nv12, l.nv24, l.vuyx, l.yuv420, l.yuvj420, l.yuv444, l.yuvj444:
		h.active = true
	default:
		return nil, errFrame
	}
	return out, nil
}
