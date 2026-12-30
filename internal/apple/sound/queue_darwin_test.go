//go:build darwin && !ios && (amd64 || arm64)

package sound

import (
	"encoding/hex"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The first access unit of a locally synthesized left-channel ramp. Generate
// 48 kHz signed 16-bit stereo samples ((i%270-135)*33, 0) for one second,
// run afconvert -f caff -d aacf@48000#480 -c 2 -b 80000, take packet 0.
// Use only an offline render target; no signal is sent to the sound device.
func TestOfflineDecode(t *testing.T) {
	data, err := hex.DecodeString("6ca489314887513cda4e14a514ac16ea22ff41002c4f9f5bde9def35adc92b6494bb399917eddeef23a2f2ba1f972f95a8b3d3ccc8bf6ef7791aea57a8a72a45dbe5ce8d83c0b8d355714df172d8938d45430fa5366ab568d7e94d9aad5a2f54686dcb802e060280002500d2800007167000")
	if err != nil {
		t.Fatal(err)
	}
	out, err := openOutput()
	if err != nil {
		t.Fatal(err)
	}
	q := out.(*queue)
	defer q.close()
	type stamp struct {
		sample          float64
		_               [48]byte
		flags, reserved uint32
	}
	var offline func(uintptr, *format, uintptr) int32
	var render func(uintptr, *stamp, *buffer, uint32) int32
	purego.RegisterLibFunc(&offline, q.api.handle, "AudioQueueSetOfflineRenderFormat")
	purego.RegisterLibFunc(&render, q.api.handle, "AudioQueueOfflineRender")
	pcm := format{rate: 48000, codec: 0x6c70636d, flags: 0x0c, packetBytes: 4, packetFrames: 1, frameBytes: 4, channels: 2, bits: 16}
	if status := offline(q.ref, &pcm, 0); status != 0 {
		t.Fatalf("set offline format: %d", status)
	}
	for range 6 {
		if err := q.write(data, nil); err != nil {
			t.Fatal(err)
		}
	}
	var b *buffer
	if status := q.api.allocate(q.ref, 480*4, &b); status != 0 {
		t.Fatal(status)
	}
	ts := stamp{flags: 1}
	if status := render(q.ref, &ts, b, 0); status != 0 {
		t.Fatal(status)
	}
	if status := render(q.ref, &ts, b, 480); status != 0 || b.size != 480*4 {
		t.Fatalf("render: %v, %v bytes", status, b.size)
	}
	samples := unsafe.Slice((*int16)(unsafe.Pointer(b.data)), 480*2)
	var power [2]int64
	for i, v := range samples {
		power[i%2] += int64(v) * int64(v)
	}
	t.Logf("decoded 480 stereo frames, L/R power %v", power)
	if power[0] < 1e6 || power[1] > power[0]/10 {
		t.Fatal("expected signal in left channel only")
	}
}

func TestDeviceSilence(t *testing.T) {
	if os.Getenv("FERRY_TEST_AUDIO_DEVICE") != "1" {
		t.Skip("set FERRY_TEST_AUDIO_DEVICE=1 to exercise default output with silent audio")
	}
	// First packet from the same encoder settings as above, using zero PCM.
	silent := []byte{0, 0x68, 0x34, 0x39, 0x70, 8, 0xc0, 0, 0, 0xe, 0x18, 0, 0x18, 0}
	out, err := openOutput()
	if err != nil {
		t.Fatal(err)
	}
	q := out.(*queue)
	p := start(q)
	defer p.Close()
	for range 2 {
		for range 30 {
			if err := p.Push(silent); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		t.Logf("pending %d, native buffers returned %d/%d", len(p.pending), len(q.free), cap(q.free))
		if len(p.pending) != 0 || len(q.free) != cap(q.free) {
			t.Fatal("audio queue failed to drain")
		}
	}
	p.Close()
	if _, ok := outputs.Load(q.id); ok {
		t.Fatal("retained native output")
	}
}
