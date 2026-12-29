package h264

import (
	"bytes"
	"fmt"
	"os/exec"
	"testing"
)

// Synthesize a short baseline GOP once. Timings cover parsing, decoding
// and BGRX conversion only. Neither encoding nor the UI is timed.
func BenchmarkDecodeH264(b *testing.B) {
	if !Available() {
		b.Skip("FFmpeg shared libraries are unavailable")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		b.Skip("ffmpeg with libx264 required to generate the benchmark")
	}
	for _, size := range [][2]int{{1280, 720}, {1920, 1080}, {3840, 2160}} {
		w, h := size[0], size[1]
		b.Run(fmt.Sprintf("%dx%d", w, h), func(b *testing.B) {
			cmd := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=30", w, h), "-frames:v", "30", "-c:v", "libx264", "-profile:v", "baseline", "-tune", "zerolatency", "-preset", "ultrafast", "-x264-params", "aud=1:keyint=30:scenecut=0", "-f", "h264", "-")
			stream, err := cmd.Output()
			if err != nil {
				b.Fatalf("generate H.264 sample: %v", err)
			}
			var frames [][]byte
			delimiter := []byte{0, 0, 0, 1, 9}
			for len(stream) > 0 {
				if !bytes.HasPrefix(stream, delimiter) {
					b.Fatal("missing access unit delimiter")
				}
				end := len(stream)
				if i := bytes.Index(stream[len(delimiter):], delimiter); i >= 0 {
					end = len(delimiter) + i
				}
				frames = append(frames, stream[:end])
				stream = stream[end:]
			}
			if len(frames) != 30 {
				b.Fatalf("got %d access units", len(frames))
			}
			d, err := New(w, h)
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			pix := make([]byte, w*h*4)
			for i, frame := range frames {
				if err := d.Decode(frame, pix); err != nil {
					b.Fatalf("warmup %d: %v", i, err)
				}
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if err := d.Decode(frames[i%len(frames)], pix); err != nil {
					b.Fatalf("frame %d: %v", i, err)
				}
				i++
			}
		})
	}
}
