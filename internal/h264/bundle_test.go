//go:build !no_h264 && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package h264

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// scripts/test-decoders.sh runs this in a copy of the packaged layout.
// Never let a system FFmpeg installation turn a broken package into a pass.
func TestBundledFFmpeg(t *testing.T) {
	if os.Getenv("FERRY_REQUIRE_FFMPEG") != "1" {
		t.Skip("requires the packaged libraries")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		dir = filepath.Join(filepath.Dir(dir), "Frameworks")
	}
	if dirs := directories(exe); len(dirs) == 0 || dirs[0] != dir {
		t.Fatalf("package directory %q not first in %v", dir, dirs)
	}
	// Require the pinned FFmpeg 8 ABI, even on hosts with older releases.
	lib := bind(dir, 62)
	if lib == nil {
		t.Fatalf("cannot load the bundled H.264 decoder from %s", dir)
	}
	checkReferenceFrames(t, lib.newDecoder)
	checkHEVC(t, lib.newHEVC)
	checkVUYX(t, lib)
	t.Run("switchH264", func(t *testing.T) { checkSwitch(t, lib.newDecoder, redAVC420) })
	t.Run("switchHEVC", func(t *testing.T) { checkSwitch(t, lib.newHEVC, red420) })
}

func checkSwitch(t *testing.T, create factory, key []byte) {
	var p Preference
	p.SetSoftware(true)
	d, err := create(128, 64, &p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	dst := make([]byte, 128*64*4)
	require := os.Getenv("FERRY_REQUIRE_HWACCEL") == "1" || os.Getenv("FERRY_REQUIRE_VIDEOTOOLBOX") == "1"
	for _, software := range []bool{true, false, true, false} {
		p.SetSoftware(software)
		clear(dst)
		if err := d.Decode(key, dst); err != nil || dst[2] < 240 {
			t.Fatal("failed to decode a red picture", err)
		}
		name := Backend(d)
		forced := software || os.Getenv("FERRY_DISABLE_HWACCEL") == "1"
		if name == "" || forced && name != "FFmpeg" || !forced && require && name == "FFmpeg" {
			t.Fatalf("software forced=%t, actual backend %q", forced, name)
		}
		t.Logf("software forced=%t, actual backend %s", forced, name)
	}
}
