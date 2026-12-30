package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/cmd/nsgo/windowsinstaller"
)

// A minimal COFF header lets NSGo open the test payload on every host.
func fixture(t *testing.T, entries ...string) string {
	t.Helper()
	var stub, payload bytes.Buffer
	if err := binary.Write(&stub, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64}); err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(&payload)
	for _, name := range entries {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "unsigned.exe")
	if err := os.WriteFile(path, stub.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := windowsinstaller.AppendPayload(path, &payload); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSignExecutablesOnly(t *testing.T) {
	src := fixture(t, mainEXE, "libidn2-0.dll", "THIRD_PARTY_NOTICES.txt", uninstallEXE)
	before := read(t, src)
	dir := t.TempDir()
	out := filepath.Join(dir, "setup.exe")
	var calls []string
	err := repackage(src, filepath.Join(dir, "app"), out, func(path string) error {
		calls = append(calls, filepath.Base(path))
		if path == out {
			return nil
		}
		return os.WriteFile(path, []byte("processed "+filepath.Base(path)), 0644)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{mainEXE, uninstallEXE, "setup.exe"}) || !bytes.Equal(before, read(t, src)) {
		t.Fatalf("unexpected signing calls or changed original: %v", calls)
	}
	z, c, err := windowsinstaller.OpenPayload(out)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, name := range []string{mainEXE, "libidn2-0.dll", "THIRD_PARTY_NOTICES.txt", uninstallEXE} {
		want := name
		if name == mainEXE || name == uninstallEXE {
			want = "processed " + name
		}
		got, err := fs.ReadFile(z, name)
		if err != nil || string(got) != want {
			t.Fatalf("payload %s: %q, %v", name, got, err)
		}
	}
	if string(read(t, out+".sha256")) != fmt.Sprintf("%x  setup.exe\n", sha256.Sum256(read(t, out))) {
		t.Fatal("incorrect final checksum")
	}
}

func TestUnexpectedContentsNotSigned(t *testing.T) {
	for _, files := range [][]string{
		{mainEXE}, {mainEXE, uninstallEXE, "OTHER.exe"}, {mainEXE, uninstallEXE, "X.dll", "x.dll"}, {mainEXE, uninstallEXE, "../lib.dll"},
	} {
		dir := t.TempDir()
		err := repackage(fixture(t, files...), filepath.Join(dir, "app"), filepath.Join(dir, "setup.exe"), func(string) error { t.Fatal("unexpected signing call"); return nil })
		if err == nil {
			t.Fatalf("accepted %v", files)
		}
	}
}

func TestSignFailureLeavesOriginal(t *testing.T) {
	src := fixture(t, mainEXE, uninstallEXE)
	before := read(t, src)
	for _, fail := range []string{mainEXE, uninstallEXE, "setup.exe"} {
		dir := t.TempDir()
		out := filepath.Join(dir, "setup.exe")
		failure := errors.New("sign failed")
		err := repackage(src, filepath.Join(dir, "app"), out, func(path string) error {
			if filepath.Base(path) == fail {
				return failure
			}
			return nil
		})
		if !errors.Is(err, failure) || !bytes.Equal(before, read(t, src)) {
			t.Fatalf("failure at %s: %v", fail, err)
		}
		if _, err := os.Stat(out + ".sha256"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("checksum published after signing failure")
		}
	}
}
