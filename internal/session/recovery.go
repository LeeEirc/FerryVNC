package session

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

// Recovery is an in-memory description of a transfer, never a live task,
// connection or open file. Done is for display only. UVFT restarts at zero.
type Recovery struct {
	File
	Done          int64
	PartialFolder bool
}

// Recovery is called after the session workers have stopped. A lost rename
// reply requires a human review and must never turn into a new upload.
func (t *Task) Recovery() (Recovery, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.status
	if t.canceledByUser || st.State == Unknown || st.State == Completed || st.State == Skipped ||
		!st.Interrupted && st.State != Paused {
		return Recovery{}, false
	}
	f := t.source
	f.recheck = true
	f.Size = st.Size
	return Recovery{File: f, Done: st.Done, PartialFolder: st.FolderCreated}, true
}

// An explicit restart must not depend on the file panel still showing the
// old listing. Check permissions and source metadata again in queue order.
// Normal upload collision checks and exclusive download publication still
// apply after this preflight.
func (s *Session) checkRecovery(ctx context.Context, f File) error {
	if !filepath.IsAbs(f.Local) || filepath.Dir(f.Local) == f.Local || f.Remote == "/" {
		return errors.New("任务路径已失效，请重新选择文件")
	}
	if err := uvft.CheckPath(f.Remote); err != nil {
		return err
	}
	info, err := os.Lstat(f.Local)
	if f.Upload {
		if err != nil {
			return err
		}
		if f.Dir != info.IsDir() || !f.Dir && (!info.Mode().IsRegular() || info.Size() != f.Size) {
			return errors.New("本机源文件类型或大小已改变，请重新选择")
		}
	} else if err == nil {
		return uvft.ErrExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := path.Dir(f.Remote)
	// A new WinVNC connection may need an ASCII listing before it can
	// address a Unicode parent directory.
	if s.files.CheckPath(dir) != nil {
		if _, err := s.List(ctx, "/"); err != nil {
			return err
		}
	}
	if f.Upload {
		// Both UploadBatch and copyFolder list the destination before
		// writing. Avoid transferring a potentially large directory twice.
		return nil
	}
	entries, err := s.List(ctx, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name != path.Base(f.Remote) {
			continue
		}
		if e.Dir != f.Dir || !e.Dir && e.Size != f.Size {
			return errors.New("远端源文件类型或大小已改变，请重新选择")
		}
		return nil
	}
	return errors.New("远端源文件已不存在，请重新选择")
}
