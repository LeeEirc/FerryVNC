package uvft

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestPaths(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", "a\\b", "a\x00b", "a\n", "a*b", "\xff"} {
		if CheckName(name) == nil {
			t.Fatal(name)
		}
	}
	for _, p := range []string{"tmp", "/tmp/..", "/a//b", "/a/*", "/" + strings.Repeat("中", 86)} {
		if _, err := wirePath(p); err == nil {
			t.Fatal(p)
		}
	}
	for p, want := range map[string]string{
		"/":            "C:\\",
		"/tmp/中文, 测试":  "C:\\tmp\\中文, 测试",
		"/.cache/data": "C:\\.cache\\data",
	} {
		if got, err := wirePath(p); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	b := make([]byte, 44)
	b[0] = 0x10
	binary.LittleEndian.PutUint32(b[28:], 1)
	binary.LittleEndian.PutUint32(b[32:], 3)
	for _, malformed := range []string{"", "\x00", "a/b", "a\x00b"} {
		if _, err := entry(append(b, malformed...)); err == nil {
			t.Fatalf("accepted malformed directory entry %q", malformed)
		}
	}
	e, err := entry(append(b, []byte("目录\x00\x00")...))
	if err != nil || !e.Dir || e.Name != "目录" || e.Size != (1<<32)+3 {
		t.Fatal(e, err)
	}
}
