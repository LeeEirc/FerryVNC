//go:build linux || darwin

package anontls

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/ebitengine/purego"
)

func macLibraryPaths(exe string) []string {
	const name = "libgnutls.30.dylib"
	var paths []string
	dir := filepath.Dir(exe)
	if filepath.IsAbs(exe) && filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		paths = append(paths, filepath.Join(filepath.Dir(dir), "Frameworks", name))
	}
	// Plain go builds and developer bundles may lack the packaged runtime.
	return append(paths, "/opt/homebrew/opt/gnutls/lib/"+name, "/usr/local/opt/gnutls/lib/"+name, "/opt/local/lib/"+name)
}

func load() (func(string) (uintptr, error), error) {
	paths := []string{"libgnutls.so.30"}
	if runtime.GOOS == "darwin" {
		exe, _ := os.Executable()
		paths = macLibraryPaths(exe)
	}
	found := false
	for _, path := range paths {
		lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err == nil {
			return func(name string) (uintptr, error) { return purego.Dlsym(lib, name) }, nil
		}
		if runtime.GOOS == "darwin" {
			if _, err := os.Stat(path); err == nil {
				found = true
			}
		}
	}
	if found {
		return nil, unavailable("macOS 无法加载 GnuTLS，请检查动态库的签名、架构和依赖，或安装包含 GnuTLS 的 FerryVNC")
	}
	return nil, ErrUnavailable
}
