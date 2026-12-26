package uvft

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf16"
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

// CheckName applies the negotiated server's restrictions to one component.
// List still returns all entries so collision checks see unsupported names.
func (c *Client) CheckName(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if c.ultra {
		return c.checkUltraPath(name)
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

func (c *Client) wirePath(p string) (string, error) {
	name, err := wirePath(p)
	if err == nil && c.ultra {
		err = c.checkUltraPath(p)
	}
	return name, err
}

// CheckPath is connection-specific: an independent download channel may not
// have confirmed UTF-8 support even when the desktop has.
func (c *Client) CheckPath(p string) error {
	_, err := c.wirePath(p)
	return err
}

// Only a confirmed WIN32_FIND_DATAW response distinguishes modern UTF-8
// commands from a legacy peer using an unspecified Windows code page.
func (c *Client) checkUltraPath(p string) error {
	if !c.unicodeDir.Load() && strings.IndexFunc(p, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return errors.New("UltraVNC 旧版目录编码不确定，当前仅支持 ASCII 路径")
	}
	for part := range strings.SplitSeq(p, "/") {
		base, ext, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		// The listing omits alternate DOS names. A generated 8.3 alias
		// could resolve to an existing file despite a clean collision check.
		if i := strings.LastIndexByte(base, '~'); i > 0 && len(base) <= 8 && len(ext) <= 3 &&
			i+1 < len(base) && strings.Trim(base[i+1:], "0123456789") == "" {
			return fmt.Errorf("无法核对 Windows 短文件名 %q", part)
		}
		if strings.ContainsAny(part, `<>:"|?`) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" ||
			len(base) == 4 && (base[:3] == "COM" || base[:3] == "LPT") && base[3] >= '0' && base[3] <= '9' {
			return fmt.Errorf("无效 Windows 文件名 %q", part)
		}
	}
	return nil
}

func entry(b []byte) (Entry, error) {
	return directoryEntry(b, false, false)
}

func directoryEntry(b []byte, ultra, wide bool) (Entry, error) {
	if len(b) <= 44 {
		return Entry{}, errors.New("目录项不完整")
	}
	raw := b[44:]
	var name string
	if wide {
		// WIN32_FIND_DATAW ends immediately after the UTF-16LE terminator.
		// Invalid surrogate pairs must never alias a real replacement rune.
		if len(raw) < 4 || len(raw)%2 != 0 || binary.LittleEndian.Uint16(raw[len(raw)-2:]) != 0 {
			return Entry{}, errors.New("UltraVNC Unicode 目录项不完整")
		}
		var decoded strings.Builder
		for len(raw) > 2 {
			r := rune(binary.LittleEndian.Uint16(raw))
			raw = raw[2:]
			if utf16.IsSurrogate(r) {
				r = utf16.DecodeRune(r, rune(binary.LittleEndian.Uint16(raw)))
				if r == utf8.RuneError {
					return Entry{}, errors.New("UltraVNC 文件名含无效 UTF-16")
				}
				raw = raw[2:]
			}
			decoded.WriteRune(r)
		}
		name = decoded.String()
	} else {
		// Shortened WIN32_FIND_DATAA can include one byte of padding after NUL.
		if n := len(raw); ultra && n >= 2 && raw[n-2] == 0 {
			raw = raw[:n-1]
		}
		name = string(bytes.TrimRight(raw, "\x00"))
	}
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
