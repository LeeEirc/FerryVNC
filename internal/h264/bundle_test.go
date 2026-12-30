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
}
