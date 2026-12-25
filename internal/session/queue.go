package session

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

type File struct {
	Upload, Dir   bool
	Local, Remote string
	Size          int64
}

type State string

const (
	Queued     State = "排队中"
	Running    State = "传输中"
	Confirming State = "正在确认"
	Completed  State = "已完成"
	Skipped    State = "已跳过"
	Canceled   State = "已取消"
	Failed     State = "失败"
	Unknown    State = "结果待确认"
	Paused     State = "已暂停"
)

type Status struct {
	File
	State         State
	Done          int64
	Err           error
	Temporary     string
	Ignored       int // hidden files, links and special files excluded from an upload tree
	CanCancel     bool
	FolderCreated bool // preserve partial trees, never retry into them
}

// A Task retains its final status even while the file panel is hidden.
type Task struct {
	mu      sync.Mutex
	status  Status
	ctx     context.Context
	cancel  context.CancelFunc
	session *Session
}

func (t *Task) Status() Status { t.mu.Lock(); defer t.mu.Unlock(); return t.status }

// Cancel reports whether the task was still queued and can be removed
// from the UI. A running transfer keeps its status until cleanup finishes.
func (t *Task) Cancel() bool {
	t.mu.Lock()
	if !t.status.CanCancel {
		t.mu.Unlock()
		return false
	}
	queued := t.status.State == Queued
	t.status.CanCancel = false
	if queued {
		t.status.State = Canceled
	}
	t.cancel()
	t.mu.Unlock()

	s := t.session
	if queued {
		// The worker may already have popped this task. run checks
		// Canceled under the same task lock before starting any I/O.
		s.mu.Lock()
		if i := slices.Index(s.pending, t); i >= 0 {
			s.pending = slices.Delete(s.pending, i, i+1)
		}
		s.mu.Unlock()
	}
	s.notify()
	return queued
}

func (s *Session) Changes() <-chan struct{} { return s.changed }
func (s *Session) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *Session) Enqueue(file File) *Task {
	ctx, cancel := context.WithCancel(s.ctx)
	t := &Task{status: Status{File: file, State: Queued, CanCancel: true}, ctx: ctx, cancel: cancel, session: s}
	s.mu.Lock()
	if !s.FilesAvailable() {
		t.status.State = Paused
		t.status.CanCancel = false
		t.status.Err = uvft.ErrDisabled
		cancel()
	} else {
		s.pending = append(s.pending, t)
		select {
		case s.queued <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	s.notify()
	return t
}

func (s *Session) runQueue() {
	for {
		select {
		case <-s.ctx.Done():
		case <-s.queued:
		}
		for {
			s.mu.Lock()
			if len(s.pending) == 0 {
				s.mu.Unlock()
				break
			}
			task := s.pending[0]
			s.pending[0] = nil
			s.pending = s.pending[1:]
			s.mu.Unlock()
			task.run()
		}
		if s.ctx.Err() != nil {
			return
		}
	}
}

func (t *Task) run() {
	s := t.session
	defer t.cancel()
	defer s.notify()
	t.mu.Lock()
	if t.status.State == Canceled {
		t.mu.Unlock()
		return
	}
	if !s.FilesAvailable() {
		t.status.State = Paused
		t.status.Err = uvft.ErrDisabled
		t.status.CanCancel = false
		t.mu.Unlock()
		return
	}
	t.status.State = Running
	file := t.status.File
	t.mu.Unlock()
	s.notify()
	var last time.Time
	progress := func(done, total int64) {
		t.mu.Lock()
		t.status.Done, t.status.Size = done, total
		t.mu.Unlock()
		if time.Since(last) >= 100*time.Millisecond {
			last = time.Now()
			s.notify()
		}
	}
	var err error
	if file.Dir {
		err = t.copyFolder(file, progress)
	} else {
		err = t.copyFile(file, progress)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.CanCancel = false
	t.status.Err = err
	switch {
	case err == nil:
		t.status.State = Completed
	case errors.Is(err, uvft.ErrUnconfirmed):
		t.status.State = Unknown
	case errors.Is(err, uvft.ErrExists) && !t.status.FolderCreated:
		t.status.State = Skipped
	case errors.Is(err, context.Canceled):
		t.status.State = Canceled
	default:
		t.status.State = Failed
	}
}

func (t *Task) copyFile(file File, progress uvft.Progress) error {
	if file.Size < 0 || file.Size > uvft.MaxSize {
		return errors.New("文件长度超出支持范围（0 到 4,294,967,294 字节）")
	}
	s := t.session
	if !file.Upload {
		return s.Download(t.ctx, file.Remote, file.Local, progress)
	}
	err := s.Upload(t.ctx, file.Local, file.Remote, uvft.UploadHooks{
		Progress: progress,
		Confirm: func() {
			t.mu.Lock()
			t.status.State = Confirming
			t.mu.Unlock()
			s.notify()
		},
		Commit: func(tempPath string) bool {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.status.Temporary = tempPath
			t.status.CanCancel = false
			s.notify()
			return t.ctx.Err() == nil
		},
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	if errors.Is(err, uvft.ErrUnconfirmed) {
		// A directory task must retain the exact child pending review.
		t.status.Remote = file.Remote
	} else if err == nil && t.status.Dir {
		t.status.State = Running
		t.status.CanCancel = true
		t.status.Temporary = ""
	}
	return err
}
