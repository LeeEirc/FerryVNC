package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

// A folder is one queue item. Scan names and lengths first, keeping parents
// ahead of their children. Never merge into an existing destination tree.
func (t *Task) copyFolder(root File, progress uvft.Progress) error {
	if err := uvft.CheckPath(root.Remote); err != nil {
		return err
	}
	if root.Remote == "/" || strings.HasPrefix(path.Base(root.Remote), ".") {
		return errors.New("请选择非隐藏的子目录")
	}
	s := t.session
	if root.Upload {
		entries, err := s.List(t.ctx, path.Dir(root.Remote))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Name == path.Base(root.Remote) {
				return uvft.ErrExists
			}
		}
	} else if _, err := os.Lstat(root.Local); err == nil {
		return uvft.ErrExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	type item struct {
		File
		uploads []uvft.UploadFile
	}
	root.Size = 0 // For directories, Size tracks the sum of direct uploads.
	items := []item{{File: root}}
	count := 1
	var total int64
	var skipped int
	for i := 0; i < len(items); i++ {
		dir := items[i]
		if !dir.Dir {
			continue
		}
		var children []uvft.Entry
		var err error
		if dir.Upload {
			var ignored int
			children, ignored, err = localChildren(t.ctx, dir.Local)
			skipped += ignored
		} else {
			children, err = s.List(t.ctx, dir.Remote)
		}
		if err != nil {
			return err
		}
		// A server can expose a link as a directory. Bound both total
		// work and depth (CheckPath enforces the wire path length).
		count += len(children)
		if count > 100000 {
			return errors.New("文件夹项目超过 100000 项，请分批传输")
		}
		for _, e := range children {
			if err := t.ctx.Err(); err != nil {
				return err
			}
			if err := s.CheckFileName(e.Name); err != nil {
				return fmt.Errorf("%s：%w", dir.Remote, err)
			}
			if !filepath.IsLocal(e.Name) || filepath.Base(e.Name) != e.Name {
				return fmt.Errorf("本机不支持文件名 %q", e.Name)
			}
			f := File{Upload: root.Upload, Dir: e.Dir, Local: filepath.Join(dir.Local, e.Name), Remote: path.Join(dir.Remote, e.Name)}
			if !f.Dir {
				if e.Size < 0 || e.Size > uvft.MaxSize {
					return fmt.Errorf("%s 文件长度超出支持范围", f.Remote)
				}
				f.Size = e.Size
				total += f.Size
				if f.Upload {
					file, err := uvft.PrepareUpload(f.Local, f.Remote, f.Size)
					if err != nil {
						return fmt.Errorf("%s：%w", f.Remote, err)
					}
					items[i].uploads = append(items[i].uploads, file)
					items[i].Size += f.Size
					continue
				}
			}
			if err := uvft.CheckPath(f.Remote); err != nil {
				return fmt.Errorf("%s：%w", f.Remote, err)
			}
			items = append(items, item{File: f})
		}
	}
	t.mu.Lock()
	t.status.Ignored = skipped
	t.mu.Unlock()
	progress(0, total)
	var done int64
	for i, f := range items {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		var err error
		switch {
		case f.Dir && f.Upload:
			err = s.Mkdir(t.ctx, path.Dir(f.Remote), path.Base(f.Remote))
		case f.Dir:
			err = os.Mkdir(f.Local, 0700)
		}
		if i == 0 && err == nil {
			t.mu.Lock()
			t.status.FolderCreated = true
			t.mu.Unlock()
		}
		if err == nil && (!f.Dir || len(f.uploads) > 0) {
			// Source lengths can change between the listing and the open.
			total -= f.Size
			report := func(n, size int64) {
				progress(done+n, total+size)
				f.Size = size
			}
			if f.Upload {
				err = t.uploadBatch(f.uploads, report)
			} else {
				err = t.copyFile(f.File, report)
			}
			done += f.Size
			total += f.Size
		}
		if err != nil {
			return fmt.Errorf("文件夹传输中止，已写入的项目保留。%s：%w", f.Remote, err)
		}
	}
	return nil
}

func (t *Task) uploadBatch(files []uvft.UploadFile, progress uvft.Progress) error {
	s := t.session
	if err := s.acquire(t.ctx); err != nil {
		return err
	}
	defer s.release()
	return s.files.UploadBatch(t.ctx, files, t.uploadHooks(progress))
}

func localChildren(ctx context.Context, dir string) ([]uvft.Entry, int, error) {
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, 0, err
	}
	if !info.IsDir() {
		return nil, 0, errors.New("请选择实际文件夹，不能是符号链接")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var children []uvft.Entry
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if strings.HasPrefix(e.Name(), ".") || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, 0, err
		}
		if info.IsDir() || info.Mode().IsRegular() {
			children = append(children, uvft.Entry{Name: e.Name(), Dir: info.IsDir(), Size: info.Size()})
		}
	}
	return children, len(entries) - len(children), nil
}
