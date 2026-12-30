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
	recheck       bool // retained by manual retries of a recovered task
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
	Pending       []uvft.PendingUpload // read-only snapshot of unconfirmed uploads
	Interrupted   bool
	Ignored       int // hidden files, links and special files excluded from an upload tree
	CanCancel     bool
	FolderCreated bool // preserve partial trees, never retry into them
}

// A Task retains its final status even while the file panel is hidden.
type Task struct {
	mu             sync.Mutex
	status         Status
	source         File // status.Remote can point at a child while uploading a folder
	canceledByUser bool
	ctx            context.Context
	cancel         context.CancelFunc
	session        *Session
}

// Destination remains the original top-level target while the status
// tracks individual children and temporary uploads.
func (t *Task) Destination() string {
	if t.source.Upload {
		return t.source.Remote
	}
	return t.source.Local
}

func (t *Task) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.status
	// Published entries are immutable. Limit capacity so appending to a
	// snapshot never overwrites a later Offer on the worker.
	st.Pending = slices.Clip(st.Pending)
	return st
}

// Cancel reports whether the task was still queued and can be removed
// from the UI. A running transfer keeps its status until cleanup finishes.
func (t *Task) Cancel() bool {
	t.mu.Lock()
	if !t.status.CanCancel {
		t.mu.Unlock()
		return false
	}
	queued := t.status.State == Queued
	t.canceledByUser = true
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
	t := &Task{status: Status{File: file, State: Queued, CanCancel: true}, source: file, ctx: ctx, cancel: cancel, session: s}
	s.mu.Lock()
	if !s.FilesAvailable() {
		t.status.State = Paused
		t.status.Interrupted = s.ctx.Err() != nil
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
		t.status.Interrupted = s.ctx.Err() != nil
		t.status.Err = uvft.ErrDisabled
		t.status.CanCancel = false
		t.mu.Unlock()
		return
	}
	t.status.State = Running
	file := t.status.File
	t.mu.Unlock()
	s.notify()
	var notifyAt time.Time
	var pending *time.Timer
	progress := func(done, total int64) {
		t.mu.Lock()
		t.status.Done, t.status.Size = done, total
		t.mu.Unlock()
		// A burst can stop between ticks. Schedule one trailing update so
		// the UI sees the latest progress even if no more blocks arrive.
		const interval = 100 * time.Millisecond
		now := time.Now()
		if now.Before(notifyAt) {
			return
		}
		if now.Sub(notifyAt) >= interval {
			notifyAt = now
			s.notify()
			return
		}
		notifyAt = notifyAt.Add(interval)
		if pending == nil {
			pending = time.AfterFunc(time.Until(notifyAt), s.notify)
		} else if pending.Reset(time.Until(notifyAt)) {
			// The previous deadline passed before the timer ran.
			s.notify()
		}
	}
	var err error
	if file.recheck {
		err = s.checkRecovery(t.ctx, file)
	}
	if err == nil {
		if file.Dir {
			err = t.copyFolder(file, progress)
		} else {
			err = t.copyFile(file, progress)
		}
	}
	if pending != nil {
		pending.Stop()
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.CanCancel = false
	t.status.Err = err
	t.status.Interrupted = !t.canceledByUser && s.transferInterrupted(err)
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

func (s *Session) transferInterrupted(err error) bool {
	// A refusal or a changed source needs a new selection. Rejecting a
	// header on x11vnc also disables that channel, but is not a disconnect.
	if err == nil || errors.Is(err, uvft.ErrAccessDenied) ||
		errors.Is(err, uvft.ErrLocalChanged) || errors.Is(err, uvft.ErrRemoteChanged) {
		return false
	}
	// A separate connection can retire while the desktop is still usable.
	return s.ctx.Err() != nil || errors.Is(err, uvft.ErrDisabled) && (!s.FilesAvailable() || s.DownloadFallback())
}

func (t *Task) copyFile(file File, progress uvft.Progress) error {
	if file.Size < 0 || file.Size > uvft.MaxSize {
		return errors.New("文件长度超出支持范围（0 到 4,294,967,294 字节）")
	}
	s := t.session
	if !file.Upload {
		var expectedSize *int64
		if file.recheck {
			expectedSize = &file.Size
		}
		return s.download(t.ctx, file.Remote, file.Local, expectedSize, progress)
	}
	hooks := t.uploadHooks(progress)
	hooks.ExpectedSize = &file.Size
	return s.Upload(t.ctx, file.Local, file.Remote, hooks)
}

func (t *Task) uploadHooks(progress uvft.Progress) uvft.UploadHooks {
	s := t.session
	root := t.Status().Remote
	return uvft.UploadHooks{
		Progress: progress,
		Offered: func(file uvft.PendingUpload) {
			t.mu.Lock()
			t.status.Pending = append(t.status.Pending, file)
			t.status.Remote, t.status.Temporary = file.Remote, file.Temporary
			t.mu.Unlock()
		},
		Rejected: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			n := len(t.status.Pending) - 1
			t.status.Pending = t.status.Pending[:n]
			if n == 0 {
				t.status.Remote, t.status.Temporary = root, ""
				return
			}
			file := t.status.Pending[n-1]
			t.status.Remote, t.status.Temporary = file.Remote, file.Temporary
		},
		Confirm: func() {
			t.mu.Lock()
			t.status.State = Confirming
			file := t.status.Pending[0]
			t.status.Remote, t.status.Temporary = file.Remote, file.Temporary
			t.mu.Unlock()
			s.notify()
		},
		Commit: func(string) bool {
			t.mu.Lock()
			defer t.mu.Unlock()
			// A cancellation during an earlier rename stops the next one.
			// The in-flight command always waits for its own reply.
			if len(t.status.Pending) == 1 {
				t.status.CanCancel = false
				s.notify()
			}
			return t.ctx.Err() == nil
		},
		Committed: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.status.Pending = t.status.Pending[1:]
			if len(t.status.Pending) > 0 {
				file := t.status.Pending[0]
				t.status.Remote, t.status.Temporary = file.Remote, file.Temporary
				return
			}
			t.status.Pending = nil
			t.status.Remote, t.status.Temporary = root, ""
			if t.status.Dir {
				t.status.State = Running
				t.status.CanCancel = t.ctx.Err() == nil
				s.notify()
			}
		},
	}
}
