package anontls

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func load() (func(string) (uintptr, error), error) {
	// Never search the working directory for DLLs or their dependencies.
	exe, err := os.Executable()
	if err != nil {
		return nil, ErrUnavailable
	}
	path := filepath.Join(filepath.Dir(exe), "libgnutls-30.dll")
	lib, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, ErrUnavailable
	}
	return func(name string) (uintptr, error) { return windows.GetProcAddress(lib, name) }, nil
}
