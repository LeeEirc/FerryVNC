package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func listReport(p testpeer.Peer, size byte) {
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	meta := make([]byte, 44)
	meta[32] = size
	p.FT(2, 1, 0, string(meta)+"report")
	p.FT(2, 0, 0, "")
}

func selectReport(t *testing.T) (*nsgotest.App, testpeer.Peer) {
	t.Helper()
	a, p := mockDesktop(t)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	listReport(p, 0)
	a.WaitFor("role:button report", 3*time.Second)
	a.Press("role:button report")
	return a, p
}

func TestPathDraftLocksDirectory(t *testing.T) {
	a, p := selectReport(t)
	a.Press("id:delete")
	a.Press("id:location")
	a.Clear("id:path")
	a.Type("id:path", "/other")
	checkLocked := func() {
		t.Helper()
		if a.Exists("id:confirm-delete") || a.Exists("id:rename") || a.Exists("id:delete") {
			t.Fatal(a.Dump())
		}
		for _, control := range []string{"role:button report", "id:download", "id:upload", "id:mkdir", "id:refresh"} {
			if !a.Find(control).Props.Disabled {
				t.Fatal("old directory still active", control)
			}
		}
	}
	checkLocked()
	a.Press("id:go")
	if got := p.Request(1); got != "C:\\other" {
		t.Fatal(got)
	}
	if !a.Find("id:back").Props.Disabled || !a.Find("id:go").Props.Disabled {
		t.Fatal("navigation already in flight")
	}
	p.FT(2, 1, 0, "")
	a.WaitFor("id:file-error", 3*time.Second)
	checkLocked()
	a.Press("id:back")
	if !a.Exists("id:location") || !a.Exists("id:rename") || a.Find("id:download").Props.Disabled || a.Exists("id:confirm-delete") {
		t.Fatal(a.Dump())
	}
}

func TestChangedEntryInvalidatesSelection(t *testing.T) {
	for _, op := range []string{"delete", "rename"} {
		t.Run(op, func(t *testing.T) {
			a, p := selectReport(t)
			a.Press("id:" + op)
			if op == "rename" {
				a.Type("id:child", "-new")
			}
			a.Press("id:confirm-" + op)
			if op == "delete" {
				emptyDirectory(t, p, "C:\\")
			} else {
				listReport(p, 3)
			}
			a.WaitFor("id:file-error", 3*time.Second)
			if !strings.Contains(a.Find("id:file-error").Text, "远端项目已发生变化") ||
				a.Exists("role:button report") || a.Exists("id:delete") || a.Exists("id:rename") ||
				!a.Find("id:download").Props.Disabled || a.Find("id:count").Text != "0 项" {
				t.Fatal(a.Dump())
			}
			a.Press("id:refresh")
			listReport(p, 3)
			a.WaitFor("role:button report", 3*time.Second)
			if a.Exists("id:file-error") || !a.Find("id:download").Props.Disabled {
				t.Fatal("refresh reused old selection")
			}
		})
	}
}

func TestFilePanelUnsupportedNames(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless save dialog")
	}
	a, p := mockDesktop(t)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	for _, name := range []string{"first", "a*b", "c\\d", "e\nf", "\xff", "last"} {
		p.FT(2, 1, 0, string(make([]byte, 44))+name)
	}
	p.FT(2, 0, 0, "")
	const warning = "text:已隐藏 4 个名称不受支持的项目"
	a.WaitFor(warning, 3*time.Second)
	if a.Exists("id:file-error") || a.Find("id:count").Text != "2 项" ||
		!a.Exists("role:button first") || a.Find("id:upload").Props.Disabled {
		t.Fatal(a.Dump())
	}
	dst := filepath.Join(t.TempDir(), "last")
	a.SaveFile = func(nsgotest.FileSave) string { return dst }
	a.Press("role:button last")
	a.Press("id:download")
	if name := p.Request(3); name != "C:\\last" {
		t.Fatal(name)
	}
	p.FT(4, 0, 0, "C:\\last")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(6, 0, 0, "")
	a.WaitFor("text:已完成", 3*time.Second)
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
	a.Press("id:refresh")
	emptyDirectory(t, p, "C:\\")
	a.WaitUntil(3*time.Second, func() bool { return !a.Exists(warning) && !a.Find("id:upload").Props.Disabled })
	if !a.Exists("text:此目录为空") || !a.Exists("text:已完成") {
		t.Fatal("empty directory must leave completed transfers available", a.Dump())
	}
}

func TestUploadRefreshesDirectory(t *testing.T) {
	requireDesktopPicker(t)
	for _, state := range []string{"visible", "hidden", "editing", "navigate", "rename", "conflict", "changed", "failed"} {
		t.Run(state, func(t *testing.T) {
			const timeout = 3 * time.Second
			a, p := selectReport(t)
			list := func(names ...string) {
				t.Helper()
				if dir := p.Request(1); dir != "C:\\" {
					t.Fatalf("listed %q instead of the upload directory", dir)
				}
				p.FT(2, 1, 0, "C:\\")
				for _, name := range names {
					p.FT(2, 1, 0, string(make([]byte, 44))+name)
				}
				p.FT(2, 0, 0, "")
			}
			var files []core.File
			for _, name := range []string{"first", "second"} {
				src := filepath.Join(t.TempDir(), name)
				if err := os.WriteFile(src, nil, 0600); err != nil {
					t.Fatal(err)
				}
				files = append(files, core.File{Path: src})
			}
			a.PickFiles = func(nsgotest.FilePick) []core.File { return files }
			a.Press("id:upload")
			a.Press("id:upload-file")
			switch state {
			case "hidden":
				a.Press("id:close-files")
			case "editing", "navigate":
				a.Press("id:location")
				a.Clear("id:path")
				a.Type("id:path", "/other")
			case "rename", "conflict":
				a.Press("id:rename")
				a.Clear("id:child")
				a.Type("id:child", "first")
			}
			names := []string{"report"}
			for _, f := range files {
				list(names...)
				part := strings.TrimPrefix(strings.TrimSuffix(p.Request(8), ","), "C:\\")
				p.ReadN(4)
				p.FT(9, 0, 0, "")
				p.Request(6)
				list(append(names, part)...)
				p.FT(11, 8, 0, p.Request(10))
				names = append(names, filepath.Base(f.Path))
			}
			if state == "hidden" {
				a.WaitForGone("id:file-activity", timeout)
				a.Press("id:files")
			}
			a.WaitUntil(timeout, func() bool { return len(a.Query("text:已完成")) == len(files) })
			switch state {
			case "editing":
				if a.Find("id:path").Text != "/other" || a.Find("id:back").Props.Disabled {
					t.Fatal("refresh interrupted a path draft")
				}
				a.Press("id:back")
			case "navigate":
				a.Press("id:go")
				emptyDirectory(t, p, "C:\\other")
				a.WaitFor("text:此目录为空", timeout)
				a.Press("id:refresh")
				emptyDirectory(t, p, "C:\\other")
				return
			case "rename", "conflict":
				if a.Find("id:child").Text != "first" {
					t.Fatal("refresh interrupted a rename")
				}
				if state == "conflict" {
					a.Press("id:confirm-rename")
					list(names...) // The rename checks for conflicts before making any change.
					a.WaitFor("id:file-error", timeout)
				} else {
					a.Press("id:cancel-edit")
				}
			case "changed":
				listReport(p, 3)
				a.WaitUntil(timeout, func() bool { return a.Find("id:count").Text == "1 项" })
				if !a.Find("id:download").Props.Disabled || a.Exists("id:delete") {
					t.Fatal("refresh retained a selection with a different size")
				}
				return
			case "failed":
				p.Request(1)
				p.FT(2, 1, 0, "")
				a.WaitFor("id:file-error", timeout)
				if !strings.Contains(a.Find("id:file-error").Text, "目录刷新失败") || a.Exists("role:button report") {
					t.Fatal("failed refresh left a stale listing")
				}
				a.Press("id:refresh")
				list(names...)
				a.WaitFor("role:button second", timeout)
				return
			}
			list(names...)
			a.WaitFor("role:button second", timeout)
			if got := a.Find("id:count").Text; got != "3 项 · 已选 1" {
				t.Fatal("refresh lost the existing selection", got)
			}
			if state == "conflict" && !strings.Contains(a.Find("id:file-error").Text, "同名") {
				t.Fatal("refresh hid the rename failure")
			}
			desktopFrame(p) // No further directory request for this batch.
		})
	}
}

func TestRejectedUploadNoReviewAfterReconnect(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless file picker")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	emptyDirectory(t, p, "C:\\")
	a.WaitUntil(3*time.Second, func() bool { return !a.Find("id:upload").Props.Disabled })
	src := filepath.Join(t.TempDir(), "report")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: src}} }
	a.Press("id:upload")
	a.Press("id:upload-file")
	emptyDirectory(t, p, "C:\\")
	p.Request(8)
	p.ReadN(4)
	p.FT(9, 0, 0xffffffff, "")
	a.WaitFor("text:失败", 3*time.Second)
	if dump := a.Dump(); !strings.Contains(dump, "服务器拒绝上传") || strings.Contains(dump, ".part") {
		t.Fatal(dump)
	}
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	if a.Exists("id:error") {
		t.Fatal(a.Dump())
	}
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	if a.Exists("id:panel") {
		t.Fatal("explicit refusal left a pending upload")
	}
}

func TestCanceledUploadReviewAfterReconnect(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless file picker")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	first, second := beginFolderUpload(t, a, p)
	a.WaitFor("text:传输中", 3*time.Second)
	a.Press("role:button 取消排队")
	a.WaitUntil(3*time.Second, func() bool { return a.Find("id:tasks").Text == "传输任务  1" })
	a.Press("id:panel >> role:button 取消")
	p.Request(7)
	a.WaitFor("text:已取消", 3*time.Second)
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	a.Press("id:connect")
	next := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:upload-review", 3*time.Second)
	next.Request(7)
	next.FT(14, 0, 1, "")
	emptyDirectory(t, next, "C:\\docs")
	note := a.Find("id:upload-review").Text
	if !strings.Contains(note, "/docs/"+second) || strings.Contains(note, "结果待确认") ||
		!strings.Contains(a.Dump(), first) || a.Find("id:tasks").Text != "操作待核对" {
		t.Fatal(a.Dump())
	}
	a.Press("id:dismiss-review")
	if a.Exists("id:open-recovery") {
		t.Fatal("user-canceled upload offered for recovery")
	}
}

func TestLostRenamePreservesEarlierTemporaryFile(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless file picker")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:files", 3*time.Second)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	emptyDirectory(t, p, "C:\\")
	a.WaitUntil(3*time.Second, func() bool { return !a.Find("id:upload").Props.Disabled })
	var files []core.File
	for _, name := range []string{"first", "second"} {
		src := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(src, nil, 0600); err != nil {
			t.Fatal(err)
		}
		files = append(files, core.File{Path: src})
	}
	a.PickFiles = func(nsgotest.FilePick) []core.File { return files }
	a.Press("id:upload")
	a.Press("id:upload-file")
	var temps []string
	for i := range files {
		emptyDirectory(t, p, "C:\\")
		part := strings.TrimPrefix(strings.TrimSuffix(p.Request(8), ","), "C:\\")
		temps = append(temps, part)
		p.ReadN(4)
		p.FT(9, 0, 0, "")
		p.Request(6)
		p.Request(1)
		p.FT(2, 1, 0, "C:\\")
		for _, name := range temps {
			p.FT(2, 1, 0, string(make([]byte, 44))+name)
		}
		p.FT(2, 0, 0, "")
		cmd := p.Request(10)
		if i == 0 {
			p.FT(11, 8, 1, cmd) // First rename rejected. Second reply lost.
		}
	}
	p.Close()
	a.WaitFor("id:connect", 3*time.Second)
	a.Press("id:connect")
	next := testpeer.Accept(t, ln, 6)
	a.WaitFor("id:upload-review", 3*time.Second)
	next.Request(7)
	next.FT(14, 0, 1, "")
	emptyDirectory(t, next, "C:\\")
	note := a.Find("id:upload-review").Text
	if !strings.Contains(note, "改名结果待确认") || !strings.Contains(note, temps[1]) ||
		!strings.Contains(a.Dump(), temps[0]) || a.Find("id:tasks").Text != "操作待核对" {
		t.Fatal(a.Dump())
	}
}
