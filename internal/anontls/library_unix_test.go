//go:build linux || darwin

package anontls

import (
	"slices"
	"testing"
)

func TestMacLibraryPaths(t *testing.T) {
	const bundle = "/Applications/Ferry VNC.app/Contents/"
	const runtime = "libgnutls.30.dylib"
	dev := macLibraryPaths("/tmp/dev/FerryVNC")
	if len(dev) == 0 || dev[0] != "/opt/homebrew/opt/gnutls/lib/"+runtime {
		t.Fatal(dev)
	}
	if got := macLibraryPaths(bundle + "MacOS/FerryVNC"); !slices.Equal(got, append([]string{bundle + "Frameworks/" + runtime}, dev...)) {
		t.Fatal(got)
	}
	for _, exe := range []string{"", "Contents/MacOS/FerryVNC", "/tmp/MacOS/FerryVNC"} {
		if got := macLibraryPaths(exe); !slices.Equal(got, dev) {
			t.Fatal(got)
		}
	}
}
