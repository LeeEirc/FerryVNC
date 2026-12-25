package uvft

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Entry struct {
	Name string
	Dir  bool
	Size int64
}

func CheckName(name string) error {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "/\\*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("无效远端文件名 %q", name)
	}
	return nil
}

// CheckNewName keeps created and renamed entries visible in x11vnc listings.
// An explicit path may still refer to an existing hidden directory.
func CheckNewName(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if strings.HasPrefix(name, ".") {
		return errors.New("名称不能以点号开头，x11vnc 不显示隐藏项")
	}
	return nil
}

func CheckPath(p string) error {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return errors.New("请使用绝对路径，不含 . 或 ..")
	}
	if p != "/" {
		for _, part := range strings.Split(p[1:], "/") {
			if err := CheckName(part); err != nil {
				return err
			}
		}
	}
	if len(p)+2 >= 260 {
		return errors.New("远端路径须短于 260 字节（含盘符）")
	}
	return nil
}

func wirePath(p string) (string, error) {
	if err := CheckPath(p); err != nil {
		return "", err
	}
	return "C:" + strings.ReplaceAll(p, "/", "\\"), nil
}

func entry(b []byte) (Entry, error) {
	if len(b) <= 44 {
		return Entry{}, errors.New("目录项不完整")
	}
	name := string(bytes.TrimRight(b[44:], "\x00"))
	if name == "." || name == ".." {
		return Entry{}, nil
	}
	// Preserve all real directory entries for collision and emptiness checks,
	// including names that cannot be used in a file transfer command.
	if name == "" || strings.ContainsAny(name, "/\x00") {
		return Entry{}, fmt.Errorf("无效远端文件名 %q", name)
	}
	le := binary.LittleEndian
	size := int64(le.Uint32(b[28:]))<<32 | int64(le.Uint32(b[32:]))
	return Entry{Name: name, Dir: le.Uint32(b)&0x10 != 0, Size: size}, nil
}
