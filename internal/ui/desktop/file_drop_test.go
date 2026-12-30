package desktop

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func dropPanel(t *testing.T) (*nsgotest.App, testpeer.Peer, func(...string)) {
	t.Helper()
	if nsgotest.Target() == "" {
		a, p := selectReport(t)
		return a, p, func(uris ...string) { a.DropFiles("role:button report", uris...) }
	}
	// NSGo's DropFiles dispatch is headless only. Call the actual view
	// callbacks on the native graph, then use native controls throughout.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	var s *session.Session
	ready := make(chan error, 1)
	go func() {
		var err error
		s, err = session.Dial(t.Context(), ln.Addr().String(), session.Options{Files: true})
		ready <- err
	}()
	p := testpeer.Accept(t, ln, 6)
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	var v core.View
	a := startUI(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(ferryTheme())
		panel := newPanel(cx, s, func() {}, core.NewSignal(cx, transferLimits{}))
		v = panel.view(cx).(core.View)
		cx.Post(panel.toggle)
		return core.View{Class: "bg-surface", Style: core.Style{FlexGrow: 1, AlignItems: core.AlignEnd}, Children: []core.Node{v}}
	})
	p.Request(7)
	p.FT(14, 0, 1, "")
	listReport(p, 0)
	a.WaitFor("role:button report", 3*time.Second)
	a.Press("role:button report")
	return a, p, func(uris ...string) {
		a.Post(func() {
			v.OnFileDragEnter()
			v.OnFileDrop(uris)
		})
	}
}

func dropURL(local string) string {
	p := filepath.ToSlash(local)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func TestDropUpload(t *testing.T) {
	requireDesktopPicker(t)
	a, p, deliver := dropPanel(t)
	defer p.Close()
	src := t.TempDir()
	local := filepath.Join(src, "a #1.txt")
	folder := filepath.Join(src, "docs")
	if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	drop := func() {
		deliver(dropURL(local), dropURL(folder)+"/")
		a.WaitFor("id:confirm-drop", 3*time.Second)
		if a.Exists("id:tasks") || !a.Exists("text:a #1.txt") || !a.Exists("text:docs") {
			t.Fatal("missing preview, or upload started before confirmation", a.Dump())
		}
	}
	drop()
	a.Press("id:cancel-drop")
	a.WaitForGone("id:confirm-drop", 2*time.Second)
	drop()
	if nsgotest.Target() != "" {
		a.Screenshot("file-drop")
	}
	a.Press("id:confirm-drop")
	emptyDirectory(t, p, "C:\\")
	part := strings.TrimSuffix(p.Request(8), ",")
	p.ReadN(4)
	p.FT(9, 0, 0, "")
	if got := p.Request(5); got != "abc" {
		t.Fatal(got)
	}
	p.Request(6)
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	meta := make([]byte, 44)
	meta[32] = 3
	p.FT(2, 1, 0, string(meta)+strings.TrimPrefix(part, "C:\\"))
	p.FT(2, 0, 0, "")
	if got := p.Request(10); got != part+"*C:\\a #1.txt" {
		t.Fatal(got)
	} else {
		p.FT(11, 8, 0, got)
	}
	emptyDirectory(t, p, "C:\\")
	if got := p.Request(10); got != "C:\\docs" {
		t.Fatal(got)
	} else {
		p.FT(11, 4, 0, got)
	}
	a.WaitUntil(3*time.Second, func() bool { return len(a.Query("text:已完成")) == 2 })
	emptyDirectory(t, p, "C:\\")
}

func TestDropUploadSizeChanged(t *testing.T) {
	requireDesktopPicker(t)
	a, p, deliver := dropPanel(t)
	defer p.Close()
	local := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	deliver(dropURL(local))
	a.WaitFor("id:confirm-drop", 3*time.Second)
	a.WaitFor("text:3 B", 3*time.Second)
	if err := os.WriteFile(local, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	a.Press("id:confirm-drop")
	emptyDirectory(t, p, "C:\\")
	a.WaitFor("text:本机源文件类型或大小已改变，请重新选择", 3*time.Second)
	a.WaitFor("text:失败", 3*time.Second)
	if a.Exists("text:已完成") {
		t.Fatal("sent an unconfirmed version")
	}
}

func TestDropInvalidBatchAndDraft(t *testing.T) {
	a, p, deliver := dropPanel(t)
	defer p.Close()
	src := filepath.Join(t.TempDir(), "good")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	expectError := func(hint string) {
		t.Helper()
		a.WaitUntil(3*time.Second, func() bool {
			return a.Exists("id:file-error") && strings.Contains(a.Find("id:file-error").Text, hint)
		})
	}
	for _, invalid := range []struct{ url, hint string }{
		{"https://example.invalid/file", "只能拖入"}, {dropURL(src + ".missing"), "无法读取"},
		{"file://remote-host/share/file", "只能拖入"}, {dropURL(src), "重名"},
	} {
		deliver(dropURL(src), invalid.url)
		expectError(invalid.hint)
		if a.Exists("id:confirm-drop") || a.Exists("id:tasks") {
			t.Fatal("invalid drop queued a partial upload")
		}
	}
	a.Press("id:location")
	a.Clear("id:path")
	a.Type("id:path", "/other")
	deliver(dropURL(src))
	expectError("编辑")
	if a.Exists("id:confirm-drop") || a.Exists("id:tasks") {
		t.Fatal("uploaded to a stale directory")
	}
}

func TestDropRejectsLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	if _, _, err := localDrop(dropURL(link) + "/"); err == nil {
		t.Fatal("directory link accepted")
	}
}
