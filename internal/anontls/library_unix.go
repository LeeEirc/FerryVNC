//go:build linux || darwin

package anontls

import (
	"runtime"

	"github.com/ebitengine/purego"
)

func load() (func(string) (uintptr, error), error) {
	paths := []string{"libgnutls.so.30"}
	if runtime.GOOS == "darwin" {
		paths = []string{"@executable_path/../Frameworks/libgnutls.30.dylib", "/opt/homebrew/opt/gnutls/lib/libgnutls.30.dylib", "/usr/local/opt/gnutls/lib/libgnutls.30.dylib", "/opt/local/lib/libgnutls.30.dylib"}
	}
	for _, path := range paths {
		lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err == nil {
			return func(name string) (uintptr, error) { return purego.Dlsym(lib, name) }, nil
		}
	}
	return nil, ErrUnavailable
}
