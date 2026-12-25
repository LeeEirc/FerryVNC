package desktop

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestFileError(t *testing.T) {
	if fileError(nil) != "" {
		t.Fatal("unexpected message on success")
	}
	for _, tc := range []struct {
		err  error
		hint string
	}{
		{fmt.Errorf("%w（可能残留临时文件 /tmp/upload.part）", uvft.ErrExists), "换用其他文件名"},
		{os.ErrExist, "换用其他文件名"},
		{fmt.Errorf("%w（%w）", uvft.ErrDisabled, &os.PathError{Op: "write", Path: "下载.part", Err: syscall.ENOSPC}), "释放空间"},
		{syscall.EDQUOT, "配额"},
		{syscall.EROFS, "可写目录"},
		{&os.PathError{Op: "open", Path: "报告", Err: syscall.EACCES}, "访问权限"},
	} {
		got := fileError(tc.err)
		if !strings.Contains(got, tc.err.Error()) || !strings.Contains(got, tc.hint) {
			t.Errorf("missing context or guidance in %q", got)
		}
	}
	for _, err := range []error{
		fmt.Errorf("%w：%w", uvft.ErrUnconfirmed, os.ErrPermission),
		errors.New("服务器拒绝上传，请检查写权限"),
	} {
		if got := fileError(err); got != err.Error() {
			t.Errorf("unexpected extra guidance in %q", got)
		}
	}
}
