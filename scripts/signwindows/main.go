// Command signwindows signs the two executables inside an unsigned NSGo
// installer and then the installer itself. Keep dist intact for CI fallback.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/cmd/nsgo/windowsinstaller"
)

const (
	mainEXE      = "FerryVNC.exe"
	uninstallEXE = "Uninstall.exe"
)

func main() {
	if len(os.Args) != 2 || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`).MatchString(os.Args[1]) {
		log.Fatal("usage: signwindows <version>")
	}
	version := os.Args[1]
	name := "ferryvnc-" + version + "-windows-x64-setup.exe"
	app := filepath.Join("build", "signed", "FerryVNC-"+version+"-windows_x64")
	if err := repackage(filepath.Join("dist", "releases", name), app, filepath.Join("build", "signed", "releases", name), sign); err != nil {
		log.Fatal(err)
	}
}

func sign(path string) error {
	cmd := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-File", "scripts/sign-windows.ps1", "-InputFile", path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sign %s: %w", filepath.Base(path), err)
	}
	return nil
}

// NSGo exposes the archive but not the size of the original installer stub.
// Only accept its unsigned format with the 32-byte footer exactly at EOF.
func installerStub(data []byte) ([]byte, error) {
	if len(data) < 32 || string(data[len(data)-32:len(data)-16]) != "NSGoInstaller\x00\x00\x01" {
		return nil, fmt.Errorf("expected an unsigned NSGo installer")
	}
	end := uint64(len(data) - 32)
	offset := binary.LittleEndian.Uint64(data[end+16:])
	size := binary.LittleEndian.Uint64(data[end+24:])
	if offset == 0 || offset >= end || size != end-offset {
		return nil, fmt.Errorf("invalid NSGo payload extent")
	}
	return data[:offset], nil
}

func repackage(source, app, setup string, signFile func(string) error) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	stub, err := installerStub(data)
	if err != nil {
		return err
	}
	archive, input, err := windowsinstaller.OpenPayload(source)
	if err != nil {
		return err
	}
	defer input.Close()
	// All FerryVNC payload files live at the root of the install directory.
	names := make(map[string]bool)
	for _, f := range archive.File {
		key := strings.ToLower(f.Name)
		if !filepath.IsLocal(f.Name) || strings.ContainsAny(f.Name, "/\\:") || names[key] || !f.Mode().IsRegular() {
			return fmt.Errorf("unexpected or duplicate installer entry %q", f.Name)
		}
		if f.Name != mainEXE && f.Name != uninstallEXE && !strings.HasSuffix(key, ".dll") && f.Name != "THIRD_PARTY_NOTICES.txt" {
			return fmt.Errorf("unexpected payload file %q", f.Name)
		}
		names[key] = true
	}
	if !names[strings.ToLower(mainEXE)] || !names[strings.ToLower(uninstallEXE)] {
		return fmt.Errorf("missing main program or uninstaller")
	}
	if err := os.MkdirAll(filepath.Dir(setup), 0755); err != nil {
		return err
	}
	if err := os.Mkdir(app, 0755); err != nil {
		return err
	}
	var payload bytes.Buffer
	w := zip.NewWriter(&payload)
	for _, f := range archive.File {
		path := filepath.Join(app, f.Name)
		content, err := fs.ReadFile(archive, f.Name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			return err
		}
		if f.Name != mainEXE && f.Name != uninstallEXE {
			// Copy the original compressed DLLs and notices without re-encoding.
			if err := w.Copy(f); err != nil {
				return err
			}
			continue
		}
		if err := signFile(path); err != nil {
			return err
		}
		signed, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		header := f.FileHeader
		entry, err := w.CreateHeader(&header)
		if err != nil {
			return err
		}
		if _, err := entry.Write(signed); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := os.WriteFile(setup, stub, 0644); err != nil {
		return err
	}
	if err := windowsinstaller.AppendPayload(setup, &payload); err != nil {
		return err
	}
	if err := signFile(setup); err != nil {
		return err
	}
	// Read through the same API the installer uses, after signing the outer PE.
	final, file, err := windowsinstaller.OpenPayload(setup)
	if err != nil {
		return err
	}
	defer file.Close()
	if len(final.File) != len(archive.File) {
		return fmt.Errorf("installer file count changed")
	}
	for i, f := range final.File {
		if f.Name != archive.File[i].Name {
			return fmt.Errorf("installer file list changed at %q", f.Name)
		}
		expected, err := os.ReadFile(filepath.Join(app, f.Name))
		if err != nil {
			return err
		}
		actual, err := fs.ReadFile(final, f.Name)
		if err != nil || !bytes.Equal(actual, expected) {
			return fmt.Errorf("installer content mismatch for %q", f.Name)
		}
	}
	fmt.Printf("Verified all %d payload files against the staged application\n", len(final.File))
	signed, err := os.ReadFile(setup)
	if err != nil {
		return err
	}
	checksum := fmt.Sprintf("%x  %s\n", sha256.Sum256(signed), filepath.Base(setup))
	return os.WriteFile(setup+".sha256", []byte(checksum), 0644)
}
