package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestRecoverableTasks(t *testing.T) {
	f := File{Upload: true, Dir: true, Local: filepath.Join(t.TempDir(), "docs"), Remote: "/docs"}
	job := &Task{source: f, status: Status{File: f, State: Failed, Interrupted: true, FolderCreated: true, Done: 20}}
	job.status.Remote = "/docs/incomplete.txt"
	job.status.Size = 75
	item, ok := job.Recovery()
	if !ok || item.Remote != "/docs" || item.Local != f.Local || !item.PartialFolder || !item.recheck || item.Size != 75 || item.Done != 20 {
		t.Fatal(item)
	}
	for _, st := range []State{Unknown, Completed, Skipped} {
		job.status.State = st
		if _, ok := job.Recovery(); ok {
			t.Fatalf("unsafe restart %v", st)
		}
	}
	job.status = Status{State: Paused}
	if _, ok := job.Recovery(); !ok {
		t.Fatal("lost queued item")
	}
	job.status = Status{State: Canceled, Interrupted: true}
	job.canceledByUser = true
	if _, ok := job.Recovery(); ok {
		t.Fatal("user cancellation must win over disconnect")
	}
	job.canceledByUser = false
	if _, ok := job.Recovery(); !ok {
		t.Fatal("lost canceled worker on disconnect")
	}
	job.status = Status{State: Failed}
	if _, ok := job.Recovery(); ok {
		t.Fatal("repeated an ordinary failure")
	}
}

func TestRecoveryRechecksSource(t *testing.T) {
	s, p := connect(t, true, 6)
	local := filepath.Join(t.TempDir(), "report")
	f := File{Remote: "/report", Local: local, Size: 4, recheck: true}
	job := s.Enqueue(f)
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.listDir("C:\\", "report")
	if st := folderStatus(t, job, Failed); !strings.Contains(st.Err.Error(), "已改变") {
		t.Fatal(st)
	}
	// Even the retry button must repeat the check after a failed recovery.
	job = s.Enqueue(job.Status().File)
	p.listDir("C:\\", "different")
	if st := folderStatus(t, job, Failed); !strings.Contains(st.Err.Error(), "不存在") {
		t.Fatal(st)
	}
	if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if st := folderStatus(t, s.Enqueue(f), Skipped); !errors.Is(st.Err, uvft.ErrExists) {
		t.Fatal(st)
	}
	f.Upload = true
	if st := folderStatus(t, s.Enqueue(f), Failed); !strings.Contains(st.Err.Error(), "已改变") {
		t.Fatal(st)
	}
	f.Size = 3
	job = s.Enqueue(f)
	p.listDir("C:\\", "report")
	if st := folderStatus(t, job, Skipped); !errors.Is(st.Err, uvft.ErrExists) {
		t.Fatal(st)
	}
	if b, err := os.ReadFile(local); err != nil || string(b) != "abc" {
		t.Fatal(err, string(b))
	}
	p.frame(s)
}

func TestRecoverAfterFilePause(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	first := s.Enqueue(File{Remote: "/a", Local: filepath.Join(dir, "a"), Size: 3})
	queued := s.Enqueue(File{Remote: "/b", Local: filepath.Join(dir, "b"), Size: 3})
	p.Request(uvft.Request)
	p.FT(uvft.Header, 0, 3, "C:\\a")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(uvft.Header)
	p.FT(uvft.Block, 0, 0, "long")
	p.Request(uvft.Abort)
	folderStatus(t, first, Failed)
	folderStatus(t, queued, Paused)
	p.frame(s)
	for _, job := range []*Task{first, queued} {
		if item, ok := job.Recovery(); !ok || item.Remote != job.Status().Remote {
			t.Fatal("lost a transfer while the desktop survived", item)
		}
	}
}
