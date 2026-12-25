package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func folderStatus(t *testing.T, task *Task, want State) Status {
	t.Helper()
	for {
		st := task.Status()
		switch st.State {
		case Queued, Running, Confirming:
			select {
			case <-task.session.Changes():
			case <-time.After(2 * time.Second):
				t.Fatalf("task stalled: %+v", st)
			}
		default:
			if st.State != want {
				t.Fatalf("want %s, got %+v", want, st)
			}
			return st
		}
	}
}

func (p peer) listDir(dir string, entries ...string) {
	p.t.Helper()
	if got := p.Request(1); got != dir {
		p.t.Fatalf("list %q, want %q", got, dir)
	}
	p.FT(2, 1, 0, dir)
	for _, name := range entries {
		data := make([]byte, 44)
		if strings.HasSuffix(name, "/") {
			data[0] = 16
		} else {
			data[32] = 3
		}
		p.FT(2, 1, 0, string(data)+strings.TrimSuffix(name, "/"))
	}
	p.FT(2, 0, 0, "")
}

func TestFolderDownload(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dst := filepath.Join(t.TempDir(), "tree")
	f := File{Dir: true, Local: dst, Remote: "/tree"}
	job := s.Enqueue(f)
	p.listDir("C:\\tree", "sub/", "empty/")
	p.listDir("C:\\tree\\empty")
	p.listDir("C:\\tree\\sub", "中文.txt")
	name := "C:\\tree\\sub\\中文.txt"
	if got := p.Request(3); got != name {
		t.Fatal(got)
	}
	// Withhold the file header while the desktop completes a frame. The
	// file request and a frame request may arrive in either order otherwise.
	p.frame(s)
	p.FT(4, 0, 3, name)
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(5, 0, 0, "abc")
	p.FT(6, 0, 0, "")
	st := folderStatus(t, job, Completed)
	if st.Done != 3 || st.Size != 3 {
		t.Fatal(st)
	}
	folderStatus(t, s.Enqueue(f), Skipped)
	if dir, err := os.ReadDir(filepath.Join(dst, "empty")); err != nil || len(dir) != 0 {
		t.Fatal(err, dir)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "sub", "中文.txt")); err != nil || string(data) != "abc" {
		t.Fatal(err, string(data))
	}
	p.frame(s)
}

func TestFolderUpload(t *testing.T) {
	for _, lost := range []bool{false, true} {
		s, p := connect(t, true, 6)
		browse(t, s, p)
		src := t.TempDir()
		if err := os.Mkdir(filepath.Join(src, "sub"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{".hidden", "sub/data"} {
			if err := os.WriteFile(filepath.Join(src, name), []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		ignored := 1
		if os.Symlink(src, filepath.Join(src, "cycle")) == nil {
			ignored++
		}
		f := File{Dir: true, Upload: true, Local: src, Remote: "/tree"}
		job := s.Enqueue(f)
		p.listDir("C:\\")
		for _, dir := range []string{"C:\\tree", "C:\\tree\\sub"} {
			if got := p.Request(10); got != dir {
				t.Fatal(got)
			}
			p.FT(11, 4, 0, dir)
		}
		p.listDir("C:\\tree\\sub")
		part := strings.TrimSuffix(p.Request(8), ",")
		p.ReadN(4)
		p.FT(9, 0, 0, "")
		if data := p.Request(5); data != "abc" {
			t.Fatal(data)
		}
		p.Request(6)
		p.listDir("C:\\tree\\sub", strings.TrimPrefix(part, "C:\\tree\\sub\\"))
		command := p.Request(10)
		if command != part+"*C:\\tree\\sub\\data" {
			t.Fatal(command)
		}
		if lost {
			p.Close()
			st := folderStatus(t, job, Unknown)
			if st.Remote != "/tree/sub/data" || st.Temporary == "" {
				t.Fatal(st)
			}
		} else {
			p.FT(11, 8, 0, command)
			if st := folderStatus(t, job, Completed); st.Ignored != ignored || st.Done != 3 || st.CanCancel {
				t.Fatal(st)
			}
			again := s.Enqueue(f)
			p.listDir("C:\\", "tree/")
			folderStatus(t, again, Skipped)
			p.frame(s)
		}
		s.Close()
	}
}

func TestCancelFolderDownload(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dst := filepath.Join(t.TempDir(), "tree")
	job := s.Enqueue(File{Dir: true, Local: dst, Remote: "/tree"})
	p.listDir("C:\\tree", "a", "b")
	if got := p.Request(3); got != "C:\\tree\\a" {
		t.Fatal(got)
	}
	job.Cancel()
	p.Request(7)
	folderStatus(t, job, Canceled)
	if children, err := os.ReadDir(dst); err != nil || len(children) != 0 {
		t.Fatal(children, err)
	}
	p.frame(s)
}

func TestFolderConflictAfterCreation(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dst := filepath.Join(t.TempDir(), "tree")
	job := s.Enqueue(File{Dir: true, Local: dst, Remote: "/tree"})
	p.listDir("C:\\tree", "a", "b")
	name := p.Request(3)
	if name != "C:\\tree\\a" {
		t.Fatal(name)
	}
	// A second writer creates the next file after the folder has been made.
	if err := os.WriteFile(filepath.Join(dst, "b"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	p.FT(4, 0, 3, name)
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(5, 0, 0, "abc")
	p.FT(6, 0, 0, "")
	st := folderStatus(t, job, Failed)
	if !st.FolderCreated || !strings.Contains(st.Err.Error(), "/tree/b") {
		t.Fatal(st)
	}
	for name, want := range map[string]string{"a": "abc", "b": "keep"} {
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != want {
			t.Fatal(name, err, string(got))
		}
	}
	p.frame(s)
}
