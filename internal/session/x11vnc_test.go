package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/uvft"
)

func TestX11VNCRoundTrip(t *testing.T) {
	addr, dir, pw := os.Getenv("FERRY_TEST_ADDR"), os.Getenv("FERRY_TEST_REMOTE_DIR"), os.Getenv("FERRY_TEST_PASSWORD_FILE")
	if addr == "" || dir == "" || pw == "" {
		if os.Getenv("FERRY_TEST_REQUIRED") == "1" || addr != "" || dir != "" || pw != "" {
			t.Fatal("set FERRY_TEST_ADDR, FERRY_TEST_REMOTE_DIR and FERRY_TEST_PASSWORD_FILE")
		}
		t.Skip("isolated x11vnc not configured")
	}
	if dir == "/" {
		t.Fatal("need a dedicated test directory")
	}
	secret, err := os.ReadFile(pw)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	s, err := Dial(ctx, addr, Options{
		Files: true, Password: strings.TrimRight(string(secret), "\r\n"),
		SeparateDownloads: os.Getenv("FERRY_TEST_SEPARATE_DOWNLOADS") == "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.WaitForDownloads(ctx); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FERRY_TEST_SEPARATE_DOWNLOADS") == "1" && s.DownloadFallback() {
		t.Fatal("requested independent download channel unavailable")
	}
	waitForDamage(t, s, "connect")
	w, h := s.conn.Size()
	t.Logf("RFB 3.%d frame %dx%d", s.conn.AdvertisedMinor(), w, h)
	entries, err := s.List(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("listed %s (%d entries)", dir, len(entries))

	child := "FerryVNC-" + rand.Text()
	if err := s.Mkdir(ctx, dir, child); err != nil {
		t.Fatal(err)
	}
	dir = path.Join(dir, child)
	t.Log("isolated directory", dir)
	missing := filepath.Join(t.TempDir(), "missing")
	if err = s.Download(ctx, path.Join(dir, "missing"), missing, nil); err == nil || !s.FilesAvailable() {
		t.Fatal("unexpected missing-file result", err)
	}
	checkDesktop(t, s, "rejected download")
	sizes := []int64{0, 1, 8191, 8192, 8193, 1 << 20}
	if os.Getenv("FERRY_TEST_LARGE") == "1" {
		sizes = append(sizes, 100<<20)
	}
	for _, n := range sizes {
		name := fmt.Sprintf("test %d.bin", n)
		if n == 8193 {
			name = "中文,测试.bin"
		}
		remote := path.Join(dir, name)
		src, dst := filepath.Join(t.TempDir(), name), filepath.Join(t.TempDir(), name)
		f, err := os.Create(src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.CopyN(f, rand.Reader, n); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err = s.Upload(ctx, src, remote, uvft.UploadHooks{Progress: probe(t, s, "upload")}); err != nil {
			t.Fatal(err)
		}
		uploaded := time.Since(start)
		if err = s.Download(ctx, remote, dst, probe(t, s, "download")); err != nil {
			t.Fatal(err)
		}
		downloaded := time.Since(start) - uploaded
		want := hashFile(t, src)
		if hashFile(t, dst) != want {
			t.Fatal("download mismatch", name)
		}
		if os.Getenv("FERRY_TEST_SHARED") == "1" && hashFile(t, filepath.FromSlash(remote)) != want {
			t.Fatal("server mismatch", name)
		}
		t.Logf("%s SHA-256 %x upload %s download %s", name, want, uploaded, downloaded)
		if n == 8193 {
			if err = s.Upload(ctx, src, remote, uvft.UploadHooks{}); !errors.Is(err, uvft.ErrExists) {
				t.Fatalf("duplicate: %v", err)
			}
		}
	}
	// Exercise compressed blocks in both directions on a zlib-capable x11vnc,
	// while the random fixtures above cover the raw fallback.
	compressible := bytes.Repeat([]byte("FerryVNC-文件压缩\n"), 4096)
	src, dst := filepath.Join(t.TempDir(), "compressible"), filepath.Join(t.TempDir(), "downloaded")
	remote := path.Join(dir, "compressible.txt")
	if err := os.WriteFile(src, compressible, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Upload(ctx, src, remote, uvft.UploadHooks{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Download(ctx, remote, dst, nil); err != nil {
		t.Fatal(err)
	}
	if hashFile(t, src) != hashFile(t, dst) {
		t.Fatal("compressible file download mismatch")
	}
	if os.Getenv("FERRY_TEST_SHARED") == "1" && hashFile(t, filepath.FromSlash(remote)) != hashFile(t, src) {
		t.Fatal("compressible file server mismatch")
	}
	checkDesktop(t, s, "compressed file round trip")

	checkFolderRoundTrip(t, s, dir)
	// Abort has no reliable acknowledgement. Exercise it last on this connection.
	canceled, cancelDownload := context.WithCancel(ctx)
	defer cancelDownload()
	local := t.TempDir()
	err = s.Download(canceled, path.Join(dir, "test 1048576.bin"), filepath.Join(local, "canceled"), func(done, _ int64) {
		if done > 0 {
			cancelDownload()
		}
	})
	separate := os.Getenv("FERRY_TEST_SEPARATE_DOWNLOADS") == "1"
	if !errors.Is(err, context.Canceled) || s.FilesAvailable() != separate {
		t.Fatalf("cancel: %v", err)
	}
	files, err := os.ReadDir(local)
	if err != nil || len(files) != 0 {
		t.Fatal("left local data after cancellation", files, err)
	}
	checkDesktop(t, s, "canceled download")
	if separate {
		if !s.DownloadFallback() {
			t.Fatal("failed auxiliary channel still active")
		}
		if _, err := s.List(ctx, dir); err != nil {
			t.Fatal(err)
		}
		if err := s.Download(ctx, remote, filepath.Join(local, "retry"), nil); err != nil {
			t.Fatal(err)
		}
		if hashFile(t, filepath.Join(local, "retry")) != hashFile(t, src) {
			t.Fatal("single-channel retry mismatch")
		}
		t.Log("desktop channel usable after auxiliary cancellation")
	}
}

// Only mutate entries created in this test's random directory.
func checkFolderRoundTrip(t *testing.T, s *Session, dir string) {
	t.Helper()
	ctx := t.Context()
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	const name = "中文,report.txt"
	if err := os.MkdirAll(filepath.Join(src, "sub", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(src, "sub", name)
	if err := os.WriteFile(file, []byte("FerryVNC 中文"), 0600); err != nil {
		t.Fatal(err)
	}
	remote := path.Join(dir, "测试 folder")
	up := File{Dir: true, Upload: true, Local: src, Remote: remote}
	folderStatus(t, s.Enqueue(up), Completed)
	folderStatus(t, s.Enqueue(up), Skipped)
	child := path.Join(remote, "sub")
	selected := func(remote string) uvft.Entry {
		t.Helper()
		entries, err := s.List(ctx, path.Dir(remote))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name == path.Base(remote) {
				return e
			}
		}
		t.Fatalf("missing entry %s", remote)
		return uvft.Entry{}
	}
	if err := s.Rename(ctx, child, selected(path.Join(child, name)), "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	folderStatus(t, s.Enqueue(File{Dir: true, Local: dst, Remote: remote}), Completed)
	if hashFile(t, file) != hashFile(t, filepath.Join(dst, "sub", "renamed.txt")) {
		t.Fatal("folder file mismatch")
	}
	if list, err := os.ReadDir(filepath.Join(dst, "sub", "empty")); err != nil || len(list) != 0 {
		t.Fatal("empty folder", err)
	}
	if err := s.Delete(ctx, remote, selected(child)); err == nil {
		t.Fatal("deleted nonempty directory")
	}
	for _, item := range []string{path.Join(child, "renamed.txt"), path.Join(child, "empty"), child, remote} {
		if err := s.Delete(ctx, path.Dir(item), selected(item)); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("folder round trip, collisions, rename and delete passed")
}

func checkDesktop(t *testing.T, s *Session, after string) {
	t.Helper()
	s.TakeDamage()
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	waitForDamage(t, s, after)
	t.Log("frame after", after)
}

// The session test is the sole consumer of damage. A notification alone
// may be a cursor change or an already consumed, coalesced update.
func waitForDamage(t *testing.T, s *Session, after string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case <-s.Frames():
			if len(s.TakeDamage()) > 0 {
				return
			}
		case <-s.Done():
			t.Fatal(s.Err())
		case <-timeout:
			t.Fatal("no frame after", after)
		}
	}
}

func TestCursorAloneDoesNotPassDesktopCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Session{ctx: t.Context(), frames: make(chan struct{}, 1)}
		s.redraw(nil)
		ready := make(chan struct{})
		go func() {
			waitForDamage(t, s, "cursor")
			close(ready)
		}()
		synctest.Wait()
		select {
		case <-ready:
			t.Fatal("accepted a cursor as a desktop update")
		default:
		}
		s.redraw([]image.Rectangle{image.Rect(0, 0, 1, 1)})
		<-ready
	})
}

func hashFile(t *testing.T, name string) [32]byte {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return [32]byte(h.Sum(nil))
}

func probe(t *testing.T, s *Session, direction string) uvft.Progress {
	echo := os.Getenv("FERRY_TEST_ECHO") == "1"
	var before [32]byte
	snapshot := func() (out [32]byte) {
		s.Frame(func(b []byte, w, h int) { out = sha256.Sum256(b[:min(400, h)*w*4]) })
		return
	}
	var sent time.Time
	var received bool
	return func(done, total int64) {
		if total < 1<<20 || received {
			return
		}
		if sent.IsZero() {
			s.TakeDamage()
			if echo {
				before = snapshot()
			}
			sent = time.Now()
			s.Pointer(120, 120, 0)
			s.Key('x', true)
			s.Key('x', false)
			if !echo {
				s.enqueue(input{send: s.conn.Refresh})
			}
			return
		}
		if done == total {
			if total >= 100<<20 {
				t.Error("no frame during " + direction)
			}
			return
		}
		select {
		case <-s.Frames():
			if len(s.TakeDamage()) > 0 && (!echo || snapshot() != before) {
				t.Logf("%s frame after input in %s at %d/%d", direction, time.Since(sent), done, total)
				received = true
			}
		default:
		}
	}
}
