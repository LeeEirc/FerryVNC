package session

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestInputWhileUploadLimited(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a")
	data := strings.Repeat("a", uvft.BlockSize)
	if err := os.WriteFile(src, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		s, server := frameSession(t)
		server.SetDeadline(time.Now().Add(45 * time.Second))
		p := peer{server, t}
		browse(t, s, p)
		s.SetTransferLimits(1, 0)
		task := s.Enqueue(File{Upload: true, Remote: "/a", Local: src, Size: uvft.BlockSize})
		p.listDir("C:\\")
		part := strings.TrimSuffix(p.Request(uvft.Offer), ",")
		p.ReadN(4)
		start := time.Now()
		p.FT(uvft.Accept, 0, 0, "")
		synctest.Wait()
		s.Key('x', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'x'})
		p.frame(s)
		if time.Since(start) != 0 {
			t.Fatal("upload throttled desktop input", time.Since(start))
		}
		if p.Request(uvft.Block) != data || time.Since(start) != 8*time.Second {
			t.Fatal("wrong rate", time.Since(start))
		}
		p.Request(uvft.End)
		p.Request(uvft.DirectoryRequest)
		p.FT(uvft.DirectoryEntry, 1, 0, "C:\\")
		meta := make([]byte, 44)
		binary.LittleEndian.PutUint32(meta[32:], uvft.BlockSize)
		p.FT(uvft.DirectoryEntry, 1, 0, string(meta)+strings.TrimPrefix(part, "C:\\"))
		p.FT(uvft.DirectoryEntry, 0, 0, "")
		p.FT(uvft.CommandReturn, 8, 0, p.Request(uvft.Command))
		folderStatus(t, task, Completed)
	})
}

func TestLiveSeparateDownloadLimit(t *testing.T) {
	s, desktop, files, err := dialSeparate(t, testpeer.DesktopName)
	if err != nil {
		t.Fatal(err)
	}
	browse(t, s, desktop)
	s.SetTransferLimits(0, 1)
	dst := filepath.Join(t.TempDir(), "a")
	task := s.Enqueue(File{Remote: "/a", Local: dst, Size: uvft.BlockSize})
	beginDownload(t, files, uvft.BlockSize)
	data := strings.Repeat("b", uvft.BlockSize)
	files.FT(uvft.Block, 0, 0, data)
	files.FT(uvft.End, 0, 0, "")
	desktop.frame(s)
	if st := task.Status(); st.Done != 0 || st.State != Running {
		t.Fatal("missed auxiliary limit", st)
	}
	s.SetTransferLimits(0, 0)
	folderStatus(t, task, Completed)
	if got, err := os.ReadFile(dst); err != nil || string(got) != data {
		t.Fatal("download changed", err)
	}
}
