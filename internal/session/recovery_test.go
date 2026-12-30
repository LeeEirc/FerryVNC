package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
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

func TestRecoveryUploadSizeAtOffer(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	local := filepath.Join(t.TempDir(), "report")
	for _, initial := range []string{"abc", ""} {
		f := File{Upload: true, Local: local, Remote: "/report", Size: int64(len(initial)), recheck: true}
		for range 2 { // the failed task's retry must keep the original size
			if err := os.WriteFile(local, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			job := s.Enqueue(f)
			dir := p.Request(uvft.DirectoryRequest) // after the local preflight
			if err := os.WriteFile(local, []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
			p.FT(uvft.DirectoryEntry, 1, 0, dir)
			p.FT(uvft.DirectoryEntry, 0, 0, "")
			p.frame(s) // no Offer, not even a remote temporary file
			st := folderStatus(t, job, Failed)
			if !strings.Contains(st.Err.Error(), "已改变") || len(st.Pending) != 0 || st.Size != int64(len(initial)) || st.Interrupted {
				t.Fatal(st)
			}
			f = st.File
		}
	}
}

func TestRecoveryDownloadSizeAtHeader(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	job := s.Enqueue(File{Local: filepath.Join(dir, "report"), Remote: "/report", Size: 3, recheck: true})
	p.listDir("C:\\", "report")
	name := p.Request(uvft.Request)
	p.FT(uvft.Header, 0, 7, name)
	p.Send([]byte{0, 0, 0, 0})
	p.Request(uvft.Abort)
	st := folderStatus(t, job, Failed)
	if !strings.Contains(st.Err.Error(), "已改变") || st.Size != 3 || st.Done != 0 || st.Interrupted {
		t.Fatal(st)
	}
	if items, err := os.ReadDir(dir); err != nil || len(items) != 0 {
		t.Fatal("changed download left local files", items, err)
	}
	p.frame(s)
}

func TestRecoverInterruptedAuxiliaryFolder(t *testing.T) {
	s, desktop, aux, err := dialSeparate(t, testpeer.DesktopName)
	if err != nil {
		t.Fatal(err)
	}
	browse(t, s, desktop)
	dir := filepath.Join(t.TempDir(), "tree")
	job := s.Enqueue(File{Dir: true, Local: dir, Remote: "/tree"})
	desktop.listDir("C:\\tree", "a", "b")
	aux.Request(uvft.Abort)
	aux.FT(uvft.Access, 0, 1, "")
	for _, name := range []string{"a", "b"} {
		file := aux.Request(uvft.Request)
		if file != "C:\\tree\\"+name {
			t.Fatal(file)
		}
		aux.FT(uvft.Header, 0, 3, file)
		aux.Send([]byte{0, 0, 0, 0})
		aux.Request(uvft.Header)
		if name == "a" {
			aux.FT(uvft.Block, 0, 0, "abc")
			aux.FT(uvft.End, 0, 0, "")
		} else {
			aux.FT(uvft.Block, 0, 0, "x")
			aux.Close()
		}
	}
	st := folderStatus(t, job, Failed)
	desktop.frame(s)
	if !s.FilesAvailable() || !s.DownloadFallback() || !st.Interrupted || !st.FolderCreated {
		t.Fatal("lost interruption while the desktop survived", st)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "a")); err != nil || string(data) != "abc" {
		t.Fatal("lost completed child", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("left incomplete child", entries, err)
	}
	s.Close()
	if item, ok := job.Recovery(); !ok || !item.PartialFolder || item.Local != dir || item.Remote != "/tree" {
		t.Fatal("missing folder recovery", item)
	}
}

func TestAuxiliaryDownloadNotRecoverable(t *testing.T) {
	for _, mode := range []string{"access denied", "file denied", "source changed", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			s, desktop, aux, err := dialSeparate(t, testpeer.DesktopName)
			if err != nil {
				t.Fatal(err)
			}
			browse(t, s, desktop)
			f := File{Remote: "/a", Local: filepath.Join(t.TempDir(), "a"), Size: 3, recheck: true}
			job := s.Enqueue(f)
			desktop.listDir("C:\\", "a")
			aux.Request(uvft.Abort)
			want := Failed
			if mode == "access denied" {
				aux.FT(uvft.Access, 0, 0, "")
			} else {
				aux.FT(uvft.Access, 0, 1, "")
				name := aux.Request(uvft.Request)
				switch mode {
				case "file denied":
					aux.FT(uvft.Header, 0, uvft.Failure, name)
				case "source changed":
					aux.FT(uvft.Header, 0, 7, name)
					aux.Send([]byte{0, 0, 0, 0})
					aux.Request(uvft.Abort)
				case "canceled":
					job.Cancel()
					aux.Request(uvft.Abort)
					want = Canceled
				}
			}
			st := folderStatus(t, job, want)
			if _, ok := job.Recovery(); ok || st.Interrupted {
				t.Fatal("unexpected recovery reminder", st)
			}
			desktop.frame(s)
		})
	}
}
