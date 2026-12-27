package anontls

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDLLLoadError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "libgnutls-30.dll")
	check := func(cause error, want string) {
		t.Helper()
		err := dllLoadError(path, cause)
		if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), dir) {
			t.Errorf("load error %v: got %q, want ErrUnavailable with %q and no local path", cause, err, want)
		}
	}
	check(windows.ERROR_MOD_NOT_FOUND, "libgnutls-30.dll")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(windows.ERROR_MOD_NOT_FOUND, "依赖 DLL")
	check(windows.ERROR_BAD_EXE_FORMAT, "架构")
	check(windows.ERROR_ACCESS_DENIED, "权限")
	check(windows.ERROR_INVALID_IMAGE_HASH, "安全策略")
	check(windows.ERROR_PROC_NOT_FOUND, "不兼容")
	check(windows.ERROR_DLL_INIT_FAILED, "不兼容")
	check(windows.ERROR_INVALID_PARAMETER, "加载失败")
}
