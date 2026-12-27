//go:build !no_turbojpeg && (amd64 || arm64) && (linux || darwin) && !android && !ios

package turbojpeg

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/ebitengine/purego"
)

type ulong = uintptr

func libraryPaths(exe string) []string {
	var paths []string
	if filepath.IsAbs(exe) {
		dir := filepath.Dir(exe)
		if runtime.GOOS == "linux" {
			paths = append(paths, filepath.Join(dir, "libturbojpeg.so"), filepath.Join(dir, "libturbojpeg.so.0"))
		} else if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
			frameworks := filepath.Join(filepath.Dir(dir), "Frameworks")
			paths = append(paths, filepath.Join(frameworks, "libturbojpeg.dylib"), filepath.Join(frameworks, "libturbojpeg.0.dylib"))
		}
	}
	if runtime.GOOS == "darwin" {
		return append(paths, "/opt/homebrew/opt/jpeg-turbo/lib/libturbojpeg.0.dylib",
			"/usr/local/opt/jpeg-turbo/lib/libturbojpeg.0.dylib", "/opt/local/lib/libturbojpeg.0.dylib",
			"/opt/libjpeg-turbo/lib/libturbojpeg.0.dylib")
	}
	arch := "x86_64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	return append(paths, "/usr/lib/"+arch+"-linux-gnu/libturbojpeg.so.0",
		"/usr/lib64/libturbojpeg.so.0", "/usr/lib/libturbojpeg.so.0",
		"/usr/local/lib/libturbojpeg.so.0", "/opt/libjpeg-turbo/lib64/libturbojpeg.so.0")
}

func loadNative(bind func(symbols) *library) *library {
	exe, _ := os.Executable()
	for _, path := range libraryPaths(exe) {
		lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			continue
		}
		if api := bind(func(name string) (uintptr, error) { return purego.Dlsym(lib, name) }); api != nil {
			return api
		}
		purego.Dlclose(lib)
	}
	return nil
}
