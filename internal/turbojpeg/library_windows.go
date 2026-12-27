//go:build !no_turbojpeg && (amd64 || arm64)

package turbojpeg

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

type ulong = uint32

func loadNative(bind func(symbols) *library) *library {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return nil
	}
	// Never search PATH or the working directory for the DLL or dependencies.
	path := filepath.Join(filepath.Dir(exe), "turbojpeg.dll")
	lib, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil
	}
	api := bind(func(name string) (uintptr, error) { return windows.GetProcAddress(lib, name) })
	if api == nil {
		windows.FreeLibrary(lib)
	}
	return api
}
