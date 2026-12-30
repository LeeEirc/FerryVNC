package session

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestDownloadProbeWhileMeasuring(t *testing.T) {
	// x11vnc can send a queued scroll followed by its rate measurement
	// rectangle while the key is still waiting for a desktop scan.
	marker := image.Rect(0, 0, 16, 16)
	scroll := image.Rect(640, 417, 704, 478)
	for _, tc := range []struct {
		name   string
		frames [][]image.Rectangle
		want   int
	}{
		{"measurement only", [][]image.Rectangle{{marker}}, 1},
		{"queued scroll then measurement", [][]image.Rectangle{{scroll}, {marker}}, 1},
		{"repeated measurement", [][]image.Rectangle{{marker}, {marker}}, 1},
		{"pixels resume", [][]image.Rectangle{{scroll}, {marker}, {scroll}}, 0},
		{"regular update", [][]image.Rectangle{{scroll}}, 0},
		{"same size elsewhere", [][]image.Rectangle{{marker.Add(image.Pt(1, 0))}}, 0},
		{"pixels in same frame", [][]image.Rectangle{{marker, scroll}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := make(chan time.Time, 2)
				s := &Session{ctx: t.Context(), downloading: true, answerProbe: func() { calls <- time.Now() }}
				s.Pointer(5, 5, 0)
				s.invalidate(rfb.UpdateEvent{Rects: []image.Rectangle{marker}}, true)
				if s.probeTimer != nil {
					t.Fatal("a marker without a key or button edge armed a probe")
				}
				deadline := time.Now().Add(550 * time.Millisecond)
				s.Key('z', true)
				for _, rects := range tc.frames {
					time.Sleep(5 * time.Millisecond)
					s.invalidate(rfb.UpdateEvent{Rects: rects}, true)
				}
				time.Sleep(time.Until(deadline))
				synctest.Wait()
				if len(calls) != tc.want {
					t.Fatalf("rate probes at original deadline = %d, want %d", len(calls), tc.want)
				}
				// Neither a late marker nor a second key after a fired
				// probe should cause an extra request.
				if tc.want > 0 {
					if got := <-calls; !got.Equal(deadline) {
						t.Fatalf("probe fired %v before deadline", deadline.Sub(got))
					}
					s.Key('z', false)
				}
				s.invalidate(rfb.UpdateEvent{Rects: []image.Rectangle{marker}}, true)
				time.Sleep(time.Second)
				synctest.Wait()
				if len(calls) != 0 {
					t.Fatal("late or duplicate probe")
				}
			})
		})
	}
}

func TestDownloadProgressAfterBurst(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "test")
	synctest.Test(t, func(t *testing.T) {
		s, p := frameSession(t)
		browse(t, s, peer{p, t})
		task := s.Enqueue(File{Remote: "/test", Local: dst})
		p.Request(uvft.Request)
		p.FT(uvft.Header, 0, 5, "C:\\test")
		p.Send([]byte{0, 0, 0, 0})
		p.Request(uvft.Header)
		check := func(changed bool, done int64) {
			t.Helper()
			synctest.Wait()
			select {
			case <-s.Changes():
				if !changed {
					t.Fatal("unexpected extra progress notification")
				}
			default:
				if changed {
					t.Fatal("missing progress notification")
				}
			}
			if got := task.Status().Done; got != done {
				t.Fatalf("progress = %d, want %d", got, done)
			}
		}
		check(true, 0)
		p.FT(uvft.Block, 0, 0, "a")
		time.Sleep(90 * time.Millisecond)
		p.FT(uvft.Block, 0, 0, "b")
		check(false, 2)
		time.Sleep(10 * time.Millisecond)
		check(true, 2)
		p.FT(uvft.Block, 0, 0, "c")
		time.Sleep(100 * time.Millisecond)
		check(true, 3)
		p.FT(uvft.Block, 0, 0, "de")
		p.FT(uvft.End, 0, 0, "")
		check(true, 5)
		if st := task.Status(); st.State != Completed {
			t.Fatal(st)
		}
		time.Sleep(time.Second)
		check(false, 5)
	})
}

func TestDesktopDuringStalledDownload(t *testing.T) {
	for _, tc := range []struct {
		name     string
		blocks   int
		overflow bool
	}{
		{"burst", 32, false}, {"overflow", 1100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := connect(t, true, 6)
			browse(t, s, p)
			dst := filepath.Join(t.TempDir(), "a")
			done := make(chan error, 1)
			blocked := make(chan struct{})
			resume := make(chan struct{})
			go func() {
				done <- s.Download(t.Context(), "/a", dst, func(n, _ int64) {
					if n == uvft.BlockSize {
						close(blocked)
						select {
						case <-s.Done():
						case <-resume:
						}
					}
				})
			}()
			p.Request(uvft.Request)
			p.FT(uvft.Header, 0, uint32(tc.blocks*uvft.BlockSize), "C:\\a")
			p.Send([]byte{0, 0, 0, 0})
			p.Request(uvft.Header)
			data := strings.Repeat("x", uvft.BlockSize)
			p.FT(uvft.Block, 0, 0, data)
			select {
			case <-blocked:
			case <-time.After(time.Second):
				t.Fatal("missing first block")
			}
			for i := 1; i < tc.blocks; i++ {
				p.FT(uvft.Block, 0, 0, data)
			}
			p.FT(uvft.End, 0, 0, "")
			s.Key('z', true)
			s.Pointer(1, 0, 1)
			p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z', 5, 1, 0, 1, 0, 0})
			p.frame(s)
			if s.FilesAvailable() == tc.overflow {
				t.Fatal("unexpected file channel state")
			}
			close(resume)
			if tc.overflow {
				p.Request(uvft.Abort)
				if err := <-done; !errors.Is(err, uvft.ErrDisabled) {
					t.Fatal(err)
				}
				if files, err := os.ReadDir(filepath.Dir(dst)); err != nil || len(files) != 0 {
					t.Fatal(files, err)
				}
			} else {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(dst); err != nil || string(b) != strings.Repeat(data, tc.blocks) {
					t.Fatal("download corrupted", err)
				}
			}
			p.frame(s)
		})
	}
}

func TestDownloadProbeRetired(t *testing.T) {
	for _, recovered := range []bool{true, false} {
		s, p, aux, err := dialSeparate(t, testpeer.DesktopName)
		if err != nil {
			t.Fatal(err)
		}
		browse(t, s, p)
		dst := filepath.Join(t.TempDir(), "a")
		done := make(chan error, 1)
		go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
		beginDownload(t, aux, 0)
		aux.FT(uvft.End, 0, 0, "")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if recovered {
			p.frame(s)
		} else {
			s.mu.Lock()
			s.probeUntil = time.Now().Add(-time.Second)
			s.mu.Unlock()
		}
		s.Key(0xffe1, true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0xff, 0xe1})
		s.mu.Lock()
		armed := s.probeTimer != nil
		s.mu.Unlock()
		if armed {
			t.Fatal("modifier armed a stale auxiliary probe")
		}
		s.Close()
	}
}
