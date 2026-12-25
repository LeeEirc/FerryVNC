package session

import (
	"context"
	"errors"
	"path"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func (s *Session) Rename(ctx context.Context, dir string, selected uvft.Entry, newName string) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	err := s.files.Rename(ctx, dir, selected, newName)
	return s.checkEdit(dir, selected.Name, newName, err)
}

func (s *Session) Delete(ctx context.Context, dir string, selected uvft.Entry) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	err := s.files.Delete(ctx, dir, selected)
	return s.checkEdit(dir, selected.Name, "", err)
}

// Keep the paths before releasing the file slot. The old panel may be
// disposed before it can display an error from an interrupted command.
func (s *Session) checkEdit(dir, name, newName string, err error) error {
	if errors.Is(err, uvft.ErrUnconfirmed) {
		s.mu.Lock()
		s.editTarget = path.Join(dir, name)
		s.editNote = "删除结果待确认，请核对 " + s.editTarget
		if newName != "" {
			s.editNote = "重命名结果待确认，请核对 " + s.editTarget + " 和 " + path.Join(dir, newName)
		}
		s.mu.Unlock()
	}
	return err
}

func (s *Session) EditReview() (target, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.editTarget, s.editNote
}
