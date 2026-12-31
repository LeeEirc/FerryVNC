//go:build !no_h264 && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package h264

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Some VA-API drivers expose 4:4:4 as XYUV (VUYX in memory). Simulate
// just the downloaded pixels so every build host tests the actual scaler.
func checkVUYX(t *testing.T, lib *library) {
	t.Helper()
	if lib.hw == nil {
		return
	}
	const w, h = 128, 64
	l := *lib
	pixels := bytes.Repeat([]byte{240, 90, 81, 0}, w*h)
	l.hw = &hardwareLibrary{
		reset: func(*frame) {},
		transfer: func(out, src *frame, _ int32) int32 {
			out.width, out.height, out.format = src.width, src.height, l.vuyx
			out.data[0], out.stride[0] = &pixels[0], 4*w
			return 0
		},
	}
	d, err := l.create(w, h, l.hevc, false, false)
	if err != nil {
		t.Fatal(err)
	}
	d.hw = &hardwareContext{lib: &l, format: l.yuv444, output: &frame{}}
	defer func() {
		d.hw = nil // The simulated download buffer is owned by Go.
		d.Close()
	}()
	dst := make([]byte, 4*w*h)
	if err := d.Decode(red444, dst); err != nil {
		t.Fatal("VUYX conversion", err)
	}
	for i := 0; i < len(dst); i += 4 {
		if dst[i] > 12 || dst[i+1] > 12 || dst[i+2] < 240 {
			t.Fatalf("VUYX BGR at pixel %d: %v", i/4, dst[i:i+3])
		}
	}
}

func TestHardwareProbeUnavailable(t *testing.T) {
	synctest.Test(t, checkHardwareProbe)
}

func checkHardwareProbe(t *testing.T) {
	l := &library{}
	if h, err := l.setupHardware(1, 2); h != nil || err != ErrUnavailable {
		t.Fatal("a system library without the bridge should use software")
	}
	var probes atomic.Int32
	l.hw = &hardwareLibrary{create: func(*uintptr, int32, uintptr, uintptr, int32) int32 {
		probes.Add(1)
		return -1
	}}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if h, err := l.setupHardware(1, 2); h != nil || err != ErrUnavailable {
				t.Error("a missing adapter should use software")
			}
		})
	}
	wg.Wait()
	if n := probes.Load(); n != 1 {
		t.Errorf("opened unavailable adapter %d times", n)
	}
	time.Sleep(hardwareCooldown)
	l.hw.create = func(device *uintptr, _ int32, _, _ uintptr, _ int32) int32 {
		*device = 42
		return 0
	}
	l.hw.unref = func(p *uintptr) { *p = 0 }
	l.hw.setup = func(_, _, _ uintptr) int32 { return 100 }
	l.allocFrame = func() *frame { return &frame{} }
	l.freeFrame = func(p **frame) { *p = nil }
	h, err := l.setupHardware(1, 2)
	if err != nil {
		t.Fatal("could not open recovered device", err)
	}
	h.close()
}

func TestHardwareSurfaceAndLifetime(t *testing.T) {
	const hwfmt = 100
	var probes, released, allocated, transferred int
	var outputFormat int32 = 12
	l := &library{
		nv12: 12, nv24: 24, vuyx: 32,
		allocFrame: func() *frame { allocated++; return &frame{} },
		freeFrame:  func(p **frame) { allocated--; *p = nil },
		hw: &hardwareLibrary{
			label: "test adapter",
			create: func(device *uintptr, _ int32, _, _ uintptr, _ int32) int32 {
				*device = 42
				probes++
				return 0
			},
			unref: func(p *uintptr) { *p = 0; released++ },
			setup: func(_, codec, device uintptr) int32 {
				if device != 42 || codec == 3 {
					return -1
				}
				return hwfmt
			},
			reset: func(p *frame) { *p = frame{format: -1} },
			transfer: func(dst, src *frame, _ int32) int32 {
				transferred++
				if dst.format != -1 || outputFormat == -1 {
					return -1
				}
				dst.format, dst.width, dst.height = outputFormat, src.width, src.height
				return 0
			},
		},
	}
	first, err := l.setupHardware(1, 1)
	if err != nil || first.name() != "" {
		t.Fatal("device creation alone must not count as hardware decoding")
	}
	if h, err := l.setupHardware(2, 3); err != ErrUnavailable || h != nil || allocated != 1 {
		t.Fatal("decoder without hardware support leaked a frame")
	}
	second, err := l.setupHardware(3, 2)
	if err != nil || probes != 1 || allocated != 2 {
		t.Fatal("decoders did not reuse the device", err)
	}
	first.close()
	first.close()
	if allocated != 1 || released != 0 {
		t.Fatal("closing one context released another's adapter")
	}
	src := &frame{format: l.nv12, width: 640, height: 480}
	if _, err := second.download(src); err != errFrame || transferred != 0 {
		t.Fatal("software frame misidentified as a GPU surface")
	}
	src.format = hwfmt
	for _, outputFormat = range []int32{l.nv12, l.nv24, l.vuyx} {
		out, err := second.download(src)
		if err != nil || out.format != outputFormat || second.name() != l.hw.label {
			t.Fatal("unexpected hardware transfer", err)
		}
	}
	for _, outputFormat = range []int32{99, -1} {
		if _, err := second.download(src); err != errFrame || second.name() != "" {
			t.Fatal("unsupported format or failed download reported as accelerated")
		}
	}
	second.close()
	if allocated != 0 || released != 1 || l.hw.device != 0 || second.name() != "" {
		t.Fatal("device or transfer buffer leaked")
	}
}
