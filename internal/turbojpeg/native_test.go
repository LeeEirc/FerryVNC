//go:build !no_turbojpeg && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package turbojpeg

import "testing"

func TestLegacyDecoder(t *testing.T) {
	// 3.x also exports the 2.x ABI. Exercise both against the same runtime.
	lib := loadNative(bindLegacy)
	if lib == nil {
		t.Skip("legacy TurboJPEG API not installed")
	}
	d, err := newDecoder(lib)
	if err != nil {
		t.Fatal(err)
	}
	checkDecoder(t, d)
}

func TestMissingSymbols(t *testing.T) {
	missing := func(string) (uintptr, error) { return 0, ErrUnavailable }
	if bind3(missing) != nil || bindLegacy(missing) != nil {
		t.Fatal("missing symbols should disable the native decoder")
	}
}
