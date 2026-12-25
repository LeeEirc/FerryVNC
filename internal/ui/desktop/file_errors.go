package desktop

import (
	"errors"
	"os"
	"runtime"
	"syscall"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

// Keep paths and recovery instructions from the transfer worker intact.
func fileError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Windows file operations can return native codes instead of POSIX errno.
	const (
		writeProtect   = syscall.Errno(19)
		handleDiskFull = syscall.Errno(39)
		diskFull       = syscall.Errno(112)
	)
	switch {
	case errors.Is(err, uvft.ErrUnconfirmed):
		return msg
	case errors.Is(err, uvft.ErrExists):
		return msg + "，请换用其他文件名或目录。"
	case errors.Is(err, os.ErrExist):
		return msg + "\n目标已存在，请换用其他文件名或目录。"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT),
		runtime.GOOS == "windows" && (errors.Is(err, diskFull) || errors.Is(err, handleDiskFull)):
		return msg + "\n磁盘空间或配额不足，请释放空间或改用其他磁盘。"
	case errors.Is(err, syscall.EROFS), runtime.GOOS == "windows" && errors.Is(err, writeProtect):
		return msg + "\n目标位置只读，请选择可写目录。"
	case errors.Is(err, os.ErrPermission):
		return msg + "\n请检查文件和所在目录的访问权限。"
	default:
		return msg
	}
}
