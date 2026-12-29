//go:build !no_h264 && (amd64 || arm64) && (linux || darwin) && !android && !ios

package h264

import (
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/ebitengine/purego"
)

func directories(exe string) []string {
	var paths []string
	if runtime.GOOS == "darwin" {
		dir := filepath.Dir(exe)
		if filepath.IsAbs(exe) && filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
			paths = append(paths, filepath.Join(filepath.Dir(dir), "Frameworks"))
		}
		return append(paths, "/opt/homebrew/opt/ffmpeg/lib", "/usr/local/opt/ffmpeg/lib", "/opt/local/lib")
	}
	if filepath.IsAbs(exe) {
		paths = append(paths, filepath.Dir(exe))
	}
	arch := "x86_64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	return append(paths, "/usr/lib/"+arch+"-linux-gnu", "/usr/lib64", "/usr/lib", "/usr/local/lib")
}

func filename(name string, major int) string {
	if runtime.GOOS == "darwin" {
		return "lib" + name + "." + strconv.Itoa(major) + ".dylib"
	}
	return "lib" + name + ".so." + strconv.Itoa(major)
}

func openLibrary(path string) (uintptr, error) {
	return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
}
func symbol(lib uintptr, name string) (uintptr, error) { return purego.Dlsym(lib, name) }
func unload(lib uintptr)                               { purego.Dlclose(lib) }
