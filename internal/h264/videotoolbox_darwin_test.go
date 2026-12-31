//go:build !no_h264 && darwin && !ios && (amd64 || arm64)

package h264

import (
	_ "embed"
	"os"
	"path/filepath"
	"testing"
)

// Synthetic red 128x64 IDRs from libx264 (zerolatency, SEI removed) and
// libx265 (zerolatency, keyint=1, info=0). No system encoder is needed.
//
//go:embed testdata/red-yuv420p.h264
var redAVC420 []byte

//go:embed testdata/red-yuv420p12.hevc
var redHEVC12 []byte

// Require a real GPU and the exact packaged libraries. Headless CI machines
// may have VideoToolbox installed without a working hardware decoder.
func TestVideoToolbox(t *testing.T) {
	if os.Getenv("FERRY_REQUIRE_VIDEOTOOLBOX") != "1" {
		t.Skip("requires a Mac with hardware decoding and the bundled FFmpeg")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l := bind(filepath.Join(filepath.Dir(exe), "..", "Frameworks"), 62)
	if l == nil || l.hw == nil {
		t.Fatal("missing hardware support in bundled libavcodec")
	}
	t.Setenv("FERRY_DISABLE_HWACCEL", "0")
	const w, h = 128, 64
	for _, tc := range []struct {
		name     string
		avc      bool
		src      []byte
		download string
	}{
		{"H264_420", true, redAVC420, "nv12"},
		{"HEVC_420", false, red420, "nv12"},
		{"HEVC_444", false, red444, "nv24"},
		{"HEVC_12bit", false, redHEVC12, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codec := l.hevc
			if tc.avc {
				codec = l.codec
			}
			d, err := l.create(w, h, codec, tc.avc, true)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if Backend(d) != "" {
				t.Fatal("reported hardware before a frame was decoded")
			}
			dst := make([]byte, 4*w*h)
			err = d.Decode(tc.src, dst)
			if tc.download == "" {
				// FFmpeg 8.1.4 never offers VideoToolbox for Main 12.
				if err == nil || Backend(d) != "" {
					t.Fatal("accepted unsupported 12-bit HEVC as hardware")
				}
				return
			}
			if tc.download == "nv24" && err != nil {
				// Some GPUs only support 4:2:0. Confirm the same access unit
				// remains usable through the automatic software fallback.
				auto, err := l.newHEVC(w, h, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer auto.Close()
				if err = auto.Decode(tc.src, dst); err != nil {
					t.Fatal(err)
				}
				if got := Backend(auto); got != "FFmpeg" {
					t.Fatalf("unexpected fallback %q", got)
				}
				t.Log("HEVC 4:4:4 fallback", Backend(auto))
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if got := Backend(d); got != "VideoToolbox" {
					t.Fatalf("unexpected decoder %q", got)
				}
				if d.picture.format != l.pixelFormat("videotoolbox_vld") || d.picture.data[3] == nil {
					t.Fatal("missing VideoToolbox surface")
				}
				if d.hw.output.format != l.pixelFormat(tc.download) {
					t.Fatalf("expected %s, got pixel format %d", tc.download, d.hw.output.format)
				}
				t.Log("verified", Backend(d), "surface and", tc.download, "download")
			}
			for pos := 0; pos < len(dst); pos += 4 {
				if dst[pos] > 12 || dst[pos+1] > 12 || dst[pos+2] < 240 {
					t.Fatalf("BGR at pixel %d: %v", pos/4, dst[pos:pos+3])
				}
			}
		})
	}
	t.Run("software", func(t *testing.T) {
		t.Setenv("FERRY_DISABLE_HWACCEL", "1")
		d, err := l.newHEVC(w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := d.Decode(red420, make([]byte, 4*w*h)); err != nil || Backend(d) != "FFmpeg" {
			t.Fatal("software override", Backend(d), err)
		}
	})
	if l.hw.users != 0 || l.hw.device != 0 {
		t.Fatal("VideoToolbox device still held after closing decoders")
	}
}
