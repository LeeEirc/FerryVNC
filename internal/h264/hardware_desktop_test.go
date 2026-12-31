//go:build !no_h264 && (windows || linux) && !android && (amd64 || arm64)

package h264

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

//go:embed testdata/red-yuv420p.h264
var redAVC420 []byte

// Headless builders check that the packaged accelerator can fall back to
// software. A physical GPU runner can require both 4:2:0 hardware decoders.
func TestBundledDesktopGPU(t *testing.T) {
	if os.Getenv("FERRY_REQUIRE_FFMPEG") != "1" {
		t.Skip("requires the packaged FFmpeg")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l := bind(filepath.Dir(exe), 62)
	if l == nil {
		t.Fatal("cannot load bundled FFmpeg")
	}
	software := os.Getenv("FERRY_REQUIRE_SOFTWARE_FFMPEG") == "1"
	if software != (l.hw == nil) {
		t.Fatalf("unexpected bundled FFmpeg variant, software required: %t", software)
	}
	want, surface := "VA-API", "vaapi"
	if runtime.GOOS == "windows" {
		want, surface = "D3D11VA", "d3d11"
	}
	require := os.Getenv("FERRY_REQUIRE_HWACCEL") == "1"
	disabled := software || os.Getenv("FERRY_DISABLE_HWACCEL") == "1"
	const w, h = 128, 64
	for _, tc := range []struct {
		name   string
		create factory
		src    []byte
		is444  bool
	}{
		{"H264_420", l.newDecoder, redAVC420, false},
		{"HEVC_420", l.newHEVC, red420, false},
		{"HEVC_444", l.newHEVC, red444, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := tc.create(w, h, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			dst := make([]byte, w*h*4)
			if err := d.Decode(tc.src, dst); err != nil {
				t.Fatal(err)
			}
			switch name := Backend(d); name {
			case "FFmpeg":
				if require && !tc.is444 {
					t.Fatalf("required %s, got software", want)
				}
				t.Log("decoded using software")
			case want:
				// FFmpeg 8.1.4 does not offer D3D11 for this HEVC profile.
				if disabled || tc.is444 && runtime.GOOS == "windows" {
					t.Fatalf("unexpected hardware decode using %s", want)
				}
				ctx := d.(*accelerated).current.(*decoder)
				if ctx.picture.format != l.pixelFormat(surface) || ctx.hw.output.data[0] == nil {
					t.Fatalf("missing %s surface or downloaded pixels", want)
				}
				t.Logf("verified %s surface and download", want)
			default:
				t.Fatalf("unexpected decoder %q", name)
			}
			for pos := 0; pos < len(dst); pos += 4 {
				if dst[pos] > 12 || dst[pos+1] > 12 || dst[pos+2] < 240 {
					t.Fatalf("BGR at pixel %d: %v", pos/4, dst[pos:pos+3])
				}
			}
		})
	}
	if l.hw != nil && (l.hw.users != 0 || l.hw.device != 0) {
		t.Fatal("device still held after closing all decoders")
	}
}
