//go:build !no_h264 && (amd64 || arm64)

package h264

import (
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"
)

func directories(exe string) []string {
	if !filepath.IsAbs(exe) {
		return nil
	}
	return []string{filepath.Dir(exe)}
}

func filename(name string, major int) string {
	return name + "-" + strconv.Itoa(major) + ".dll"
}

// Match the other optional native decoders. Do not look on PATH or in CWD.
func openLibrary(path string) (uintptr, error) {
	lib, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	return uintptr(lib), err
}
func symbol(lib uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(lib), name)
}
func unload(lib uintptr) { windows.FreeLibrary(windows.Handle(lib)) }
