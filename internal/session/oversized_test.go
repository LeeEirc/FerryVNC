package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestOversizedDownloadKeepsDesktop(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	// A file can grow past 4 GiB between the directory listing and download.
	job := s.Enqueue(File{Local: filepath.Join(dir, "growing.bin"), Remote: "/growing.bin", Size: uvft.MaxSize})
	name := p.Request(uvft.Request)
	p.FT(uvft.Header, 0, 0, name)
	p.Send([]byte{0, 0, 0, 1})
	p.Request(uvft.Abort)
	st := folderStatus(t, job, Failed)
	if !errors.Is(st.Err, uvft.ErrDisabled) || !strings.Contains(st.Err.Error(), "超过") || s.FilesAvailable() {
		t.Fatal(st)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("unexpected local files", files, err)
	}
	s.Key('x', true)
	s.Key('x', false)
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'x', 4, 0, 0, 0, 0, 0, 0, 'x'})
	p.frame(s)
}
