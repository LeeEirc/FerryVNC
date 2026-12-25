package session

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

func TestFolderDownloadUnsupportedName(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dst := filepath.Join(t.TempDir(), "tree")
	for _, name := range []string{"unsupported*", "a\nb", "invalid\xff"} {
		job := s.Enqueue(File{Dir: true, Local: dst, Remote: "/tree"})
		p.listDir("C:\\tree", "valid", name)
		st := folderStatus(t, job, Failed)
		msg := st.Err.Error()
		if st.FolderCreated || !strings.Contains(msg, strconv.Quote(name)) || !utf8.ValidString(msg) || strings.Contains(msg, "\n") {
			t.Fatal(st)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("download created a partial tree", err)
		}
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

func TestFolderUploadBatch(t *testing.T) {
	for _, scenario := range []string{"ok", "conflict", "interrupted", "rejected", "cancel", "lost reply"} {
		t.Run(scenario, func(t *testing.T) {
			s, p := connect(t, true, 6)
			browse(t, s, p)
			src := t.TempDir()
			names := []string{"a", "c", "中文"}
			for _, name := range names {
				if err := os.WriteFile(filepath.Join(src, name), []byte("abc"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(src, "b"), 0700); err != nil {
				t.Fatal(err)
			}
			job := s.Enqueue(File{Dir: true, Upload: true, Local: src, Remote: "/tree"})
			p.listDir("C:\\")
			if dir := p.Request(10); dir != "C:\\tree" {
				t.Fatal(dir)
			}
			p.FT(11, 4, 0, "C:\\tree")

			// All siblings share one initial listing and one confirmation.
			p.listDir("C:\\tree")
			var parts []string
			for i, name := range names {
				part := strings.TrimSuffix(strings.TrimPrefix(p.Request(8), "C:\\tree\\"), ",")
				p.ReadN(4)
				parts = append(parts, part)
				st := job.Status()
				if st.Remote != "/tree/"+name || st.Temporary != "/tree/"+part || len(st.Pending) != i+1 {
					t.Fatal(st)
				}
				if i == 1 {
					p.frame(s)
					if scenario == "interrupted" {
						p.Close()
						s.Close()
						st = job.Status()
						if !st.Interrupted || len(st.Pending) != 2 || st.Pending[0].Remote != "/tree/a" || st.Temporary != "/tree/"+part {
							t.Fatal(st)
						}
						return
					}
					if scenario == "rejected" {
						p.FT(9, 0, 0xffffffff, "")
						st = folderStatus(t, job, Failed)
						if len(st.Pending) != 1 || st.Pending[0].Temporary != "/tree/"+parts[0] ||
							st.Remote != "/tree/a" || st.Temporary != st.Pending[0].Temporary ||
							!strings.Contains(st.Err.Error(), "/tree/c") || strings.Contains(st.Err.Error(), part) {
							t.Fatal(st)
						}
						p.frame(s)
						return
					}
				}
				p.FT(9, 0, 0, "")
				if data := p.Request(5); data != "abc" {
					t.Fatal(data)
				}
				p.Request(6)
			}
			if scenario == "conflict" {
				p.listDir("C:\\tree", append(parts, "中文")...)
				st := folderStatus(t, job, Failed)
				if len(st.Pending) != len(names) || !strings.Contains(st.Err.Error(), "/tree/中文") {
					t.Fatal(st)
				}
				p.frame(s)
				return
			}
			p.listDir("C:\\tree", parts...)
			for i, name := range names {
				cmd := p.Request(10)
				if cmd != "C:\\tree\\"+parts[i]+"*C:\\tree\\"+name {
					t.Fatal(cmd)
				}
				st := job.Status()
				if st.CanCancel != (i < len(names)-1) || st.State != Confirming || st.Remote != "/tree/"+name {
					t.Fatal(st)
				}
				if scenario == "lost reply" && i == 1 {
					p.Close()
					st = folderStatus(t, job, Unknown)
					if st.Remote != "/tree/c" || len(st.Pending) != 2 || st.Temporary != st.Pending[0].Temporary {
						t.Fatal(st)
					}
					return
				}
				if scenario == "cancel" {
					job.Cancel()
					p.FT(11, 8, 0, cmd)
					st = folderStatus(t, job, Canceled)
					if !s.FilesAvailable() || len(st.Pending) != 2 || st.Remote != "/tree/c" || st.Interrupted {
						t.Fatal(st)
					}
					p.frame(s)
					return
				}
				if i == len(names)-1 {
					select {
					case <-s.Changes():
					default:
					}
				}
				p.FT(11, 8, 0, cmd)
			}
			if dir := p.Request(10); dir != "C:\\tree\\b" {
				t.Fatal(dir)
			}
			select {
			case <-s.Changes():
			case <-time.After(time.Second):
				t.Fatal("no notification restoring cancellation")
			}
			if st := job.Status(); !st.CanCancel || st.State != Running || len(st.Pending) != 0 || st.Remote != "/tree" {
				t.Fatal(st)
			}
			p.FT(11, 4, 0, "C:\\tree\\b")
			st := folderStatus(t, job, Completed)
			if st.Size != 9 || st.Done != 9 || st.Temporary != "" {
				t.Fatal(st)
			}
			p.frame(s)
		})
	}
}

func TestFolderPreflightTemporaryPath(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	job := s.Enqueue(File{Dir: true, Upload: true, Local: src, Remote: "/" + strings.Repeat("x", 230)})
	p.listDir("C:\\")
	st := folderStatus(t, job, Failed)
	if st.FolderCreated || !strings.Contains(st.Err.Error(), "临时文件路径") {
		t.Fatal(st)
	}
	p.frame(s)
}
