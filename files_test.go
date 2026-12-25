package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func mockDesktop(t *testing.T) (*nsgotest.App, testpeer.Peer) {
	t.Helper()
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	return a, p
}

func mockLogin(t *testing.T) (*nsgotest.App, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(15 * time.Second))
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	a := startUI(t, Root)
	a.Type("id:host", host)
	a.Clear("id:port")
	a.Type("id:port", port)
	return a, ln
}

func TestDefaultConnectionWithoutFileAccess(t *testing.T) {
	for _, tc := range []struct {
		name  string
		minor int
	}{{"unsupported", 3}, {"denied", 6}} {
		t.Run(tc.name, func(t *testing.T) {
			a, ln := mockLogin(t)
			defer ln.Close()
			a.Press("id:connect")
			p := testpeer.Accept(t, ln, tc.minor)
			a.WaitFor("id:files", 3*time.Second)
			// The first frame must be acknowledged without a file probe.
			frame := func() {
				p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 1, 2, 3, 0})
				p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			}
			frame()
			if tc.minor == 6 {
				a.Press("id:files")
				p.Request(7)
				frame() // Still receiving updates while the permission check is pending.
				p.FT(14, 0, 0, "")
				a.WaitFor("id:file-error", 3*time.Second)
				a.Press("id:files")
			} else if !a.Find("id:files").Props.Disabled {
				t.Fatal("file transfer available on an unsupported server")
			}
			frame()
			a.WaitUntil(3*time.Second, func() bool { return strings.Contains(a.Find("id:dimensions").Text, "2 × 2") })
			a.MouseDown("id:canvas", core.MouseButtonLeft)
			a.MouseUp("id:canvas", core.MouseButtonLeft)
			if b := p.ReadN(12); b[0] != 5 || b[1] != 1 || b[6] != 5 || b[7] != 0 {
				t.Fatalf("mouse click: %x", b)
			}
			a.KeyDown("a")
			a.KeyUp("a")
			p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a', 4, 0, 0, 0, 0, 0, 0, 'a'})
		})
	}
}

func TestFilePanel(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("picker answers run headless")
	}
	a, p := mockDesktop(t)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	for _, name := range []string{"report.bin", "same.bin", "other.bin"} {
		p.FT(2, 1, 0, string(make([]byte, 44))+name)
	}
	p.FT(2, 0, 0, "")
	a.WaitFor("role:button report.bin", 3*time.Second)
	picked := false
	a.PickFiles = func(nsgotest.FilePick) []core.File { picked = true; return nil }
	a.Press("id:upload")
	if !picked || a.Find("id:tasks").Text != "传输任务  0" {
		t.Fatal(a.Dump())
	}
	a.Press("role:button report.bin")
	a.Press("id:download")
	if a.Find("id:tasks").Text != "传输任务  0" {
		t.Fatal("cancel created a task")
	}
	file := filepath.Join(t.TempDir(), "copy.bin")
	a.SaveFile = func(r nsgotest.FileSave) string {
		if !r.ChooseOnly {
			t.Error("picker must not write")
		}
		return file
	}
	a.Press("id:download")
	p.Request(3)
	p.FT(4, 0, 3, "C:\\report.bin")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(5, 0, 0, "a")
	a.WaitFor("text:传输中", 2*time.Second)
	a.Press("id:download")
	a.WaitFor("text:排队中", 2*time.Second)
	a.Press("role:button 取消排队")
	if a.Exists("text:排队中") || a.Exists("text:已取消") || a.Find("id:tasks").Text != "传输任务  1" {
		t.Fatal("queued task still visible after cancellation")
	}
	a.Press("id:files")
	if a.Exists("id:panel") {
		t.Fatal("panel remained open")
	}
	a.Press("id:files")
	if !a.Exists("text:传输中") || a.Find("id:tasks").Text != "传输任务  1" {
		t.Fatal(a.Dump())
	}
	p.FT(5, 0, 0, "bc")
	p.FT(6, 0, 0, "")
	a.WaitFor("text:已完成", 2*time.Second)
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "abc" {
		t.Fatal(string(b), err)
	}
	a.Press("role:button same.bin")
	a.Press("role:button other.bin")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "same.bin"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	a.PickDirectories = func(r nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: dir}} }
	a.Press("id:download")
	for _, name := range []string{"other.bin", "report.bin"} {
		remote := "C:\\" + name
		if got := p.Request(3); got != remote {
			t.Fatal(got)
		}
		p.FT(4, 0, 0, remote)
		p.Send([]byte{0, 0, 0, 0})
		p.Request(4)
		p.FT(6, 0, 0, "")
	}
	a.WaitFor("text:已跳过", 3*time.Second)
	if !a.Exists("text:已存在同名文件，请换用其他文件名或目录。") {
		t.Fatal("missing recovery advice for name conflict")
	}
	b, err = os.ReadFile(filepath.Join(dir, "same.bin"))
	if err != nil || string(b) != "keep" {
		t.Fatal(err, string(b))
	}
	a.Press("id:disconnect")
	a.WaitFor("id:connect", 2*time.Second)
}

func testLivePanel(t *testing.T, a *nsgotest.App, dir string) {
	t.Helper()
	a.Press("id:files")
	a.WaitUntil(8*time.Second, func() bool { return !strings.Contains(a.Find("id:count").Text, "正在") })
	if a.Exists("id:file-error") {
		t.Fatal(a.Dump())
	}
	a.Press("id:location")
	a.Clear("id:path")
	a.Type("id:path", dir)
	a.Press("id:go")
	a.WaitFor("id:location", 5*time.Second)
	if nsgotest.Target() != "" {
		a.Screenshot("files")
		return
	}
	src := filepath.Join(t.TempDir(), "中文,测试.bin")
	if err := os.WriteFile(src, []byte("FerryVNC"), 0600); err != nil {
		t.Fatal(err)
	}
	a.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: src, Size: 8}} }
	a.Press("id:upload")
	a.WaitFor("text:已完成", 10*time.Second)
	a.Press("id:refresh")
	a.WaitFor("role:button 中文,测试.bin", 5*time.Second)
	a.Press("role:button 中文,测试.bin")
	dst := filepath.Join(t.TempDir(), "download")
	a.SaveFile = func(nsgotest.FileSave) string { return dst }
	a.Press("id:download")
	a.WaitUntil(10*time.Second, func() bool { return len(a.Query("text:已完成")) == 2 })
	b, err := os.ReadFile(dst)
	if string(b) != "FerryVNC" || err != nil {
		t.Fatal(err, string(b))
	}
}

// Optional on a dedicated display with a focused terminal in the top 400
// pixels. Drive the real queue while NSGo is rendering the remote desktop.
func testLargeTransfer(t *testing.T, a *nsgotest.App, p *filePanel, dir string) {
	if dir == "/" || !path.IsAbs(dir) || path.Clean(dir) != dir {
		t.Fatal("use a dedicated directory")
	}
	const size = 100 << 20
	remote := path.Join(dir, "FerryVNC-"+rand.Text()+".bin")
	src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.New()
	if _, err = io.CopyN(io.MultiWriter(f, want), rand.Reader, size); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := func() (out [32]byte) {
		p.s.Frame(func(b []byte, w, h int) { out = sha256.Sum256(b[:min(h, 400)*w*4]) })
		return
	}
	a.MouseDown("id:canvas", core.MouseButtonLeft)
	a.MouseUp("id:canvas", core.MouseButtonLeft)
	for i, file := range []session.File{{Upload: true, Local: src, Remote: remote, Size: size}, {Local: dst, Remote: remote, Size: size}} {
		start := time.Now()
		var task *session.Task
		a.Post(func() { p.enqueue(file); task = p.tasks[len(p.tasks)-1] })
		a.Settle()
		a.WaitUntil(10*time.Second, func() bool { return task.Status().Done > 0 || task.Status().Err != nil })
		before := snapshot()
		sent := time.Now()
		a.Key("z")
		dispatched := time.Since(sent)
		// WaitUntil first waits for the UI to settle. Sample the RFB pixels
		// directly so continuous scrolling doesn't inflate the input latency.
		for snapshot() == before {
			if time.Since(sent) > 5*time.Second {
				t.Fatal("no input echo in the first 400 rows")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if st := task.Status(); st.State != session.Running {
			t.Fatal("no update during transfer", st)
		}
		feedback := time.Since(sent)
		a.WaitUntil(3*time.Minute, func() bool { st := task.Status(); return st.State == session.Completed || st.Err != nil })
		if err := task.Status().Err; err != nil {
			t.Fatal(err)
		}
		if log := os.Getenv("FERRY_UI_ECHO_LOG"); log != "" {
			b, err := os.ReadFile(log)
			times := strings.Fields(string(b))
			if err != nil || len(times) != i+1 {
				t.Fatalf("terminal did not receive exactly %d keys: %q %v", i+1, b, err)
			}
			ns, err := strconv.ParseInt(times[i], 10, 64)
			if err != nil || ns < sent.UnixNano() {
				t.Fatalf("invalid terminal timestamp %q", times[i])
			}
			t.Logf("upload=%t terminal=%s", file.Upload, time.Duration(ns-sent.UnixNano()))
		}
		t.Logf("upload=%t dispatch=%s feedback=%s elapsed=%s", file.Upload, dispatched, feedback, time.Since(start))
	}
	files := []string{dst}
	if os.Getenv("FERRY_TEST_SHARED") == "1" {
		files = append(files, remote)
	}
	for _, file := range files {
		got := sha256.New()
		copyFile, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(got, copyFile)
		copyFile.Close()
		if err != nil || !bytes.Equal(want.Sum(nil), got.Sum(nil)) {
			t.Fatal("hash mismatch", file, err)
		}
	}
	t.Logf("remote %s SHA-256 %x", remote, want.Sum(nil))
}

// Only the original profile may reopen the destination after a lost rename reply.
func TestReviewAfterReconnect(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless file picker")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	connect := func() testpeer.Peer {
		a.Press("id:connect")
		p := testpeer.Accept(t, ln, 6)
		a.WaitFor("id:files", 3*time.Second)
		return p
	}
	list := func(p testpeer.Peer, dir, name string) {
		t.Helper()
		if got := p.Request(1); got != dir {
			t.Fatalf("listed %q, want %q", got, dir)
		}
		p.FT(2, 1, 0, dir)
		if name != "" {
			p.FT(2, 1, 0, string(make([]byte, 44))+name)
		}
		p.FT(2, 0, 0, "")
	}

	p := connect()
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	list(p, "C:\\", "")
	a.WaitUntil(3*time.Second, func() bool { return !strings.Contains(a.Find("id:count").Text, "正在") })
	a.Press("id:location")
	a.Clear("id:path")
	a.Type("id:path", "/docs")
	a.Press("id:go")
	list(p, "C:\\docs", "")
	a.WaitFor("id:location", 3*time.Second)

	const name = "中文,report.txt"
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: src}} }
	a.Press("id:upload")
	list(p, "C:\\docs", "")
	part := strings.TrimSuffix(p.Request(8), ",")
	p.ReadN(4)
	p.FT(9, 0, 0, "")
	p.Request(6)
	tempName := strings.TrimPrefix(part, "C:\\docs\\")
	list(p, "C:\\docs", tempName)
	if p.Request(10) != part+"*C:\\docs\\"+name {
		t.Fatal("unexpected rename")
	}
	p.Close()
	a.WaitFor("id:error", 3*time.Second)
	msg := a.Find("id:error").Text
	if !strings.Contains(msg, "结果待确认") || !strings.Contains(msg, tempName) || !strings.Contains(msg, name) {
		t.Fatal(msg)
	}

	a.Type("id:user", "different")
	other := connect()
	if a.Exists("id:panel") {
		t.Fatal("opened another user's directory")
	}
	a.Press("id:files")
	other.Request(7)
	other.FT(14, 0, 1, "")
	list(other, "C:\\", "")
	a.Press("id:disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	a.Clear("id:user")

	retry := connect()
	retry.Request(7)
	retry.FT(14, 0, 1, "")
	list(retry, "C:\\docs", name)
	a.WaitFor("role:button "+name, 3*time.Second)
	note := a.Find("id:upload-review").Text
	if !strings.Contains(note, "/docs/"+name) || !strings.Contains(note, "/docs/"+tempName) || a.Find("id:tasks").Text != "传输任务  0" {
		t.Fatal("lost paths or resubmitted upload", note)
	}
	// Reopening a directory is not confirmation. A second disconnect must
	// preserve the same paths, even if the user changes the retry policy.
	retry.Close()
	a.WaitFor("id:connect", 3*time.Second)
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	retry = connect()
	a.WaitFor("id:upload-review", 3*time.Second)
	if a.Find("id:upload-review").Text != note {
		t.Fatal("upload review changed before acknowledgement")
	}
	retry.Request(7)
	retry.FT(14, 0, 1, "")
	list(retry, "C:\\docs", name)
	a.WaitFor("role:button "+name, 3*time.Second)
	a.Press("id:dismiss-review")
	a.Press("id:refresh")
	list(retry, "C:\\docs", name)
	a.Press("id:disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	connect()
	if a.Exists("id:panel") {
		t.Fatal("acknowledged upload reopened")
	}
	a.Press("id:disconnect")
	a.WaitFor("id:connect", 3*time.Second)
}

func TestDeleteReviewAfterReconnect(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	connect := func() testpeer.Peer {
		a.Press("id:connect")
		p := testpeer.Accept(t, ln, 6)
		a.WaitFor("id:files", 3*time.Second)
		return p
	}
	list := func(p testpeer.Peer, visible bool) {
		t.Helper()
		if p.Request(1) != "C:\\" {
			t.Fatal("expected listing, not an edit")
		}
		p.FT(2, 1, 0, "C:\\")
		if visible {
			p.FT(2, 1, 0, string(make([]byte, 44))+"report")
		}
		p.FT(2, 0, 0, "")
	}
	p := connect()
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	list(p, true)
	a.WaitFor("role:button report", 3*time.Second)
	a.Press("role:button report")
	a.Press("id:delete")
	a.Press("id:confirm-delete")
	list(p, true)
	if p.Request(10) != "C:\\report" {
		t.Fatal("wrong deletion")
	}
	p.Close()
	a.WaitFor("id:connect", 3*time.Second)
	p = connect()
	p.Request(7)
	p.FT(14, 0, 1, "")
	list(p, false)
	a.WaitFor("id:upload-review", 3*time.Second)
	note := a.Find("id:upload-review").Text
	if !strings.Contains(note, "删除结果待确认") || !strings.Contains(note, "/report") {
		t.Fatal(note)
	}
	a.Press("id:dismiss-review")
	a.Press("id:disconnect")
}
