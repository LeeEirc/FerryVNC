package session

import (
	"context"
	"errors"
	"image"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

type peer struct {
	testpeer.Peer
	t *testing.T
}

func (p peer) frame(s *Session) {
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 11, 22, 33, 0})
	if p.ReadN(10)[0] != 3 {
		p.t.Fatal("missing frame request")
	}
	select {
	case <-s.Frames():
	case <-time.After(time.Second):
		p.t.Fatal("no frame")
	}
}

func connect(t *testing.T, files bool, minor int) (*Session, peer) {
	t.Helper()
	return connectWith(t, Options{Files: files}, minor)
}

func connectWith(t *testing.T, opt Options, minor int) (*Session, peer) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	result := make(chan *Session, 1)
	go func() {
		s, err := Dial(t.Context(), ln.Addr().String(), opt)
		if err != nil {
			t.Error(err)
		}
		result <- s
	}()
	p := peer{testpeer.Accept(t, ln, minor), t}
	s := <-result
	if s == nil {
		t.FailNow()
	}
	t.Cleanup(s.Close)
	p.frame(s)
	return s, p
}

func TestViewOnlySession(t *testing.T) {
	s, p := connectWith(t, Options{ViewOnly: true, Files: true, SeparateDownloads: true}, 6)
	defer p.Close()
	if s.FilesAvailable() || s.SetClipboard("local") == nil {
		t.Fatal("view-only session allowed file access or clipboard writes")
	}
	s.Key('a', true)
	s.Pointer(1, 1, 1)
	// A frame request drains the input queue. No input may precede it.
	p.frame(s)
}

func TestDesktopOnly(t *testing.T) {
	for i := range 20 {
		minor := 6
		if i%2 == 1 {
			minor = 3
		}
		s, p := connect(t, i%2 == 1, minor)
		if _, err := s.List(t.Context(), "/"); err == nil {
			t.Fatal("opened FT")
		}
		s.Key(97, true)
		s.Key(97, false)
		s.Pointer(0, 1, 1)
		s.Pointer(0, 1, 0)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 97, 4, 0, 0, 0, 0, 0, 0, 97, 5, 1, 0, 0, 0, 1, 5, 0, 0, 0, 0, 1})
		if s.SetClipboard("你好") == nil {
			t.Fatal("lossy clipboard")
		}
		s.Close()
		s.Close()
		p.Close()
	}
}

func TestClipboardWithoutNotify(t *testing.T) {
	s, p := connect(t, false, 3)
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 23, 0, 0, 1, 0, 16, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	if s.SetClipboard("中文") == nil {
		t.Fatal("lossy clipboard")
	}
	if err := s.SetClipboard("café"); err != nil {
		t.Fatal(err)
	}
	p.Want([]byte{6, 0, 0, 0, 0, 0, 0, 4, 'c', 'a', 'f', 0xe9})
	p.frame(s)
}

func TestX11VNCClipboard(t *testing.T) {
	s, p := connect(t, true, 6)
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 23, 0, 0, 1, 0, 16, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	const text = "中文,VNC"
	if err := s.SetClipboard(text); err != nil {
		t.Fatal(err)
	}
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, byte(len(text))}, text...))
	for wire, want := range map[string]string{text: text, "caf\xe9": "café"} {
		p.Send(append([]byte{3, 0, 0, 0, 0, 0, 0, byte(len(wire))}, wire...))
		p.frame(s)
		if s.Clipboard() != want {
			t.Fatalf("got %q, want %q", s.Clipboard(), want)
		}
	}
}

func TestBrowse(t *testing.T) {
	for _, allowed := range []uint32{0, 1} {
		s, p := connect(t, true, 6)
		done := make(chan error, 1)
		go func() { _, err := s.List(t.Context(), "/"); done <- err }()
		p.Want([]byte{7, 7, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		p.FT(14, 0, allowed, "")
		if allowed == 1 {
			if p.Request(1) != "C:\\" {
				t.Fatal("root")
			}
			p.FT(2, 1, 0, "C:\\")
			p.Send([]byte{3, 0, 0, 0, 0, 0, 0, 1, 'x'})
			p.frame(s)
			p.FT(2, 0, 0, "")
		}
		if err := <-done; (err == nil) != (allowed == 1) {
			t.Fatal(err)
		}
		if allowed == 1 && s.Clipboard() != "x" {
			t.Fatal("clipboard")
		}
		p.frame(s)
		s.Close()
	}
}

func TestCancelHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := Dial(ctx, ln.Addr().String(), Options{}); done <- err }()
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled")
	}
}

func browse(t *testing.T, s *Session, p peer) {
	done := make(chan error, 1)
	go func() { _, err := s.List(t.Context(), "/"); done <- err }()
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	p.FT(2, 0, 0, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestDownloadRecovery(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- s.Download(t.Context(), "/a", dir+"/a", nil) }()
	p.Request(3)
	p.FT(4, 0, 0xffffffff, "C:\\a")
	p.frame(s)
	if err := <-done; err == nil || !s.FilesAvailable() {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { done <- s.Download(ctx, "/a", dir+"/a", nil) }()
	p.Request(3)
	p.FT(4, 0, 9, "C:\\a")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(5, 0, 0, "aa")
	p.frame(s)
	cancel()
	p.Request(7)
	if err := <-done; !errors.Is(err, context.Canceled) || s.FilesAvailable() {
		t.Fatal(err)
	}
	for range 50 {
		p.FT(5, 0, 0, "b")
	}
	p.FT(6, 0, 0, "")
	p.frame(s)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}

func TestSerialQueue(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/b", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	var jobs []*Task
	for _, n := range []string{"a", "b", "d", "c"} {
		jobs = append(jobs, s.Enqueue(File{Remote: "/" + n, Local: dir + "/" + n}))
	}
	for _, n := range []string{"a", "c"} {
		remote := "C:\\" + n
		if got := p.Request(3); got != remote {
			t.Fatal(got)
		}
		if n == "a" {
			if !jobs[2].Cancel() || jobs[2].Cancel() {
				t.Fatal("queued task must be removed exactly once")
			}
			s.mu.Lock()
			pending := slices.Clone(s.pending)
			s.mu.Unlock()
			if !slices.Equal(pending, []*Task{jobs[1], jobs[3]}) {
				t.Fatal("cancellation must remove only the selected task immediately")
			}
		}
		p.FT(4, 0, 1, remote)
		p.Send([]byte{0, 0, 0, 0})
		p.Request(4)
		s.Key('x', true)
		s.Key('x', false)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 120, 4, 0, 0, 0, 0, 0, 0, 120})
		p.frame(s)
		p.FT(5, 0, 0, n)
		p.FT(6, 0, 0, "")
	}
	for jobs[3].Status().CanCancel {
		select {
		case <-s.Changes():
		case <-time.After(time.Second):
			t.Fatal("queue stalled")
		}
	}
	for i, want := range []State{Completed, Skipped, Canceled, Completed} {
		if st := jobs[i].Status(); st.State != want {
			t.Fatal(st)
		}
	}
}

func TestCancelRunningTask(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	job := s.Enqueue(File{Remote: "/a", Local: t.TempDir() + "/a"})
	p.Request(3)
	if job.Cancel() {
		t.Fatal("active task must remain visible")
	}
	p.Request(7)
	for job.Status().State == Running {
		select {
		case <-s.Changes():
		case <-time.After(time.Second):
			t.Fatal("cancellation stalled")
		}
	}
	if st := job.Status(); st.State != Canceled || st.CanCancel || job.Cancel() {
		t.Fatal(st)
	}
	p.frame(s)
}

func TestCancelAfterDequeue(t *testing.T) {
	// Simulate the worker having removed the item but not yet marked it running.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job := &Task{session: &Session{}, status: Status{State: Queued, CanCancel: true}, ctx: ctx, cancel: cancel}
	if !job.Cancel() {
		t.Fatal("task was not started")
	}
	job.run()
	if st := job.Status(); st.State != Canceled || st.CanCancel {
		t.Fatal(st)
	}
}

func TestQueueDisconnect(t *testing.T) {
	s, p := connect(t, true, 6)
	browse(t, s, p)
	dir := t.TempDir()
	a := s.Enqueue(File{Remote: "/a", Local: dir + "/a"})
	b := s.Enqueue(File{Remote: "/b", Local: dir + "/b"})
	p.Request(3)
	p.Close()
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("no disconnect")
	}
	s.Close()
	if a.Status().State == Completed || b.Status().State != Paused {
		t.Fatal(a.Status(), b.Status())
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) > 0 {
		t.Fatal(err, files)
	}
}

func TestCoalesceOnlyMoves(t *testing.T) {
	s := &Session{ctx: t.Context()}
	s.Pointer(1, 1, 1)
	s.Pointer(2, 2, 1)
	s.Pointer(3, 3, 1)
	s.Pointer(4, 4, 0)
	s.Pointer(5, 5, 0)
	if len(s.input) != 4 || s.input[0].move || !s.input[1].move || s.input[2].move || !s.input[3].move {
		t.Fatal("lost button edge")
	}
}

func TestCoalescedFrames(t *testing.T) {
	s := &Session{frames: make(chan struct{}, 1)}
	a, b := image.Rect(0, 0, 2, 2), image.Rect(511, 411, 512, 412)
	s.redraw([]image.Rectangle{a})
	s.redraw([]image.Rectangle{b})
	if len(s.Frames()) != 1 {
		t.Fatal("notifications must coalesce")
	}
	<-s.Frames()
	dirty, updates := s.TakeUpdates()
	if updates != 2 || s.pendingCost.Updates != 0 || s.combinedUpdates != 1 {
		t.Fatal("incorrect update coalescing counters")
	}
	if len(dirty) != 2 || dirty[0] != a || dirty[1] != b || len(s.TakeDamage()) != 0 {
		t.Fatal("lost or stale damage", dirty)
	}
	for range 400 {
		s.redraw([]image.Rectangle{b, a})
	}
	if dirty[0] != a || dirty[1] != b {
		t.Fatal("renderer-owned data was overwritten")
	}
	next, updates := s.TakeUpdates()
	if updates != 400 || s.combinedUpdates != 400 {
		t.Fatal("compaction changed update count")
	}
	if len(next) > 256 || !slices.Contains(next, a) || !slices.Contains(next, b) {
		t.Fatal("compaction lost or merged distant changes", next)
	}
}

func TestSparseDamage(t *testing.T) {
	// Include pending changes from before a resize and a rectangle that
	// spans multiple buckets. Leave the middle monitor unchanged.
	left := image.Rect(3, 2, 1910, 10)
	rects := []image.Rectangle{left}
	for i := range 700 {
		x := 4000 + i%16
		rects = append(rects, image.Rect(x, i, x+1, i+1))
	}
	got := appendDamage([]image.Rectangle{left}, rects[1:])
	if len(got) > 256 {
		t.Fatalf("unbounded pending damage: %d", len(got))
	}
	if slices.ContainsFunc(got, image.Rect(1920, 0, 3840, 1080).Overlaps) {
		t.Fatal("damage leaked onto unchanged monitor")
	}
	for _, r := range rects {
		if !slices.ContainsFunc(got, r.In) {
			t.Fatal("lost damage", r)
		}
	}
}

func TestOversizedExtendedClipboardKeepsDesktop(t *testing.T) {
	s, p := connect(t, false, 3)
	p.Send([]byte{3, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 248, 31, 0, 0, 1, 0, 0, 0, 0})
	if s.SetClipboard(strings.Repeat("\n", 8<<20)) == nil {
		t.Fatal("sent clipboard that expands beyond the protocol limit")
	}
	if err := s.SetClipboard("中文"); err != nil {
		t.Fatal(err)
	}
	p.Want([]byte{6, 0, 0, 0, 255, 255, 255, 252, 8, 0, 0, 1})
	p.frame(s)
}
