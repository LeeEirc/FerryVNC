package h264

import (
	_ "embed"
	"testing"
)

// The fixtures encode a single solid-red 128x64 picture (libx265,
// zerolatency, info=0). No captured session traffic is used.
//
//go:embed testdata/red-yuv444p.hevc
var red444 []byte

//go:embed testdata/red-yuv420p.hevc
var red420 []byte

func checkHEVC(t *testing.T, create factory) {
	t.Helper()
	for format, data := range map[string][]byte{"yuv444p": red444, "yuv420p": red420} {
		d, err := create(128, 64, nil)
		if err != nil {
			t.Fatal(err)
		}
		dst := make([]byte, 128*64*4)
		err = d.Decode(data, dst)
		d.Close()
		if err != nil {
			t.Fatal(format, err)
		}
		for i := 0; i < len(dst); i += 4 {
			if dst[i] > 12 || dst[i+1] > 12 || dst[i+2] < 240 {
				t.Fatalf("%s BGR %v", format, dst[i:i+3])
			}
		}
	}
}
func TestHEVC(t *testing.T) {
	if !HEVCAvailable() {
		t.Skip("no local HEVC decoder")
	}
	checkHEVC(t, backend().hevc)
}
