package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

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
