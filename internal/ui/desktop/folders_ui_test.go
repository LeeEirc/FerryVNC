package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestFilePanelRejectsHiddenName(t *testing.T) {
	a, p := selectReport(t)
	for _, action := range []string{"rename", "mkdir"} {
		a.Press("id:" + action)
		a.Clear("id:child")
		a.Type("id:child", ".hidden")
		if action == "rename" {
			a.Press("id:confirm-rename")
		} else {
			a.Press("id:create")
		}
		a.WaitFor("text:名称不能以点号开头，x11vnc 不显示隐藏项", 3*time.Second)
		if !a.Exists("id:child") {
			t.Fatal("expected local validation without closing the editor", a.Dump())
		}
		if action == "rename" {
			a.Press("id:cancel-edit")
		}
	}
	// Only the corrected name should reach the server.
	a.Clear("id:child")
	a.Type("id:child", "release.1")
	a.Press("id:create")
	if cmd := p.Request(10); cmd != "C:\\release.1" {
		t.Fatalf("unexpected command %q", cmd)
	} else {
		p.FT(11, 4, 0, cmd)
	}
	p.Request(1)
	p.FT(2, 1, 0, "C:\\")
	meta := make([]byte, 44)
	meta[0] = 16
	p.FT(2, 1, 0, string(meta)+"release.1")
	p.FT(2, 0, 0, "")
	a.WaitFor("role:button 选择 release.1", 3*time.Second)
	if a.Exists("id:file-error") {
		t.Fatal(a.Dump())
	}
}

func TestFilePanelFoldersAndEdits(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless folder picker")
	}
	a, p := mockDesktop(t)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	list := func(dir, child string) {
		t.Helper()
		if got := p.Request(1); got != dir {
			t.Fatalf("listed %q, want %q", got, dir)
		}
		p.FT(2, 1, 0, dir)
		if child != "" {
			meta := make([]byte, 44)
			meta[0] = 16
			p.FT(2, 1, 0, string(meta)+child)
		}
		p.FT(2, 0, 0, "")
	}
	list("C:\\", "folder")
	a.WaitFor("role:button 选择 folder", 2*time.Second)
	a.Press("role:button 选择 folder")
	dst := t.TempDir()
	a.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Path: dst}}
	}
	a.Press("id:download")
	list("C:\\folder", "")
	a.WaitFor("text:已完成", 2*time.Second)
	if _, err := os.ReadDir(filepath.Join(dst, "folder")); err != nil {
		t.Fatal(err)
	}

	a.Press("id:delete")
	a.Press("id:cancel-edit")
	a.Press("id:delete")
	a.Press("id:confirm-delete")
	list("C:\\", "folder")
	list("C:\\folder", "child*") // A child with an unsupported name still prevents deletion.
	a.WaitFor("text:只能删除空目录", 2*time.Second)
	a.Press("id:rename")
	a.Clear("id:child")
	a.Type("id:child", "new")
	a.Press("id:confirm-rename")
	list("C:\\", "folder")
	if cmd := p.Request(10); cmd != "C:\\folder*C:\\new" {
		t.Fatal(cmd)
	} else {
		p.FT(11, 8, 0, cmd)
	}
	list("C:\\", "new")
	a.WaitFor("role:button 选择 new", 2*time.Second)
	a.Press("role:button 选择 new")
	a.Press("id:delete")
	a.Press("id:confirm-delete")
	list("C:\\", "new")
	list("C:\\new", "")
	if cmd := p.Request(10); cmd != "C:\\new" {
		t.Fatal(cmd)
	} else {
		p.FT(11, 7, 0, cmd)
	}
	list("C:\\", "")
	a.WaitUntil(2*time.Second, func() bool { return !a.Exists("role:button 选择 new") })
	a.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Path: filepath.Join(dst, "folder")}}
	}
	a.Press("id:upload")
	a.Press("id:upload-folder")
	list("C:\\", "")
	if cmd := p.Request(10); cmd != "C:\\folder" {
		t.Fatal(cmd)
	} else {
		p.FT(11, 4, 0, cmd)
	}
	a.WaitUntil(2*time.Second, func() bool { return len(a.Query("text:已完成")) == 2 })
}
