package anontls

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func load() (func(string) (uintptr, error), error) {
	// Never search PATH or the working directory for the DLL or its dependencies.
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return nil, unavailable("无法定位程序目录，请重新启动 FerryVNC 以加载 GnuTLS")
	}
	path := filepath.Join(filepath.Dir(exe), "libgnutls-30.dll")
	lib, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, dllLoadError(path, err)
	}
	return func(name string) (uintptr, error) { return windows.GetProcAddress(lib, name) }, nil
}

func dllLoadError(path string, err error) error {
	switch err {
	case windows.ERROR_MOD_NOT_FOUND, windows.ERROR_DLL_NOT_FOUND, windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		// Windows reports the same error for a missing top-level DLL and a
		// missing transitive dependency. Inspect the app directory only.
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			return unavailable("程序目录缺少 GnuTLS 库 libgnutls-30.dll，请重新安装完整的 FerryVNC")
		}
		return unavailable("GnuTLS 缺少依赖 DLL，请重新安装完整的 FerryVNC")
	case windows.ERROR_BAD_EXE_FORMAT, windows.ERROR_EXE_MACHINE_TYPE_MISMATCH:
		return unavailable("GnuTLS 库已损坏或架构不匹配，请重新安装对应架构的 FerryVNC")
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_INVALID_IMAGE_HASH:
		return unavailable("Windows 阻止了 GnuTLS 加载，请检查文件权限和系统安全策略")
	case windows.ERROR_PROC_NOT_FOUND, windows.ERROR_DLL_INIT_FAILED:
		return unavailable("GnuTLS 或依赖 DLL 不兼容，请重新安装完整的 FerryVNC")
	default:
		return unavailable("GnuTLS 加载失败，请重新安装完整的 FerryVNC")
	}
}
