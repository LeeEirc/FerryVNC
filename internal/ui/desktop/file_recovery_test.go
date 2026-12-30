package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestRecoveryStaleWindow(t *testing.T) {
	key := app.Profile{Host: "test", Files: true}
	item := session.Recovery{File: session.File{Local: filepath.Join(t.TempDir(), "report"), Remote: "/report"}}
	old := &fileReview{unfinished: 1, recoveries: []session.Recovery{item}}
	newer := &fileReview{target: "/other", note: "new review"}
	reviews := map[app.Profile]*fileReview{key: old}
	a := startUI(t, func(cx *core.Scope) core.Node {
		v := newViewer(cx)
		v.reviews = reviews
		p := &filePanel{cx: cx, s: &session.Session{}, blur: func() {}, revision: core.NewSignal(cx, 0)}
		n, _ := v.recoveryView(key, p, old)
		return n
	})
	a.Press("id:open-recovery")
	a.WaitFor("id:remove-recovery", 2*time.Second)
	a.Post(func() { reviews[key] = newer })
	a.Press("id:remove-recovery")
	a.WaitFor("text:其他窗口已更新恢复记录，请在该窗口查看。", 2*time.Second)
	a.Press("id:dismiss-reminder")
	if reviews[key] != newer {
		t.Fatal("a stale dialog consumed newer entries")
	}
}

func TestRecoverInterruptedDownload(t *testing.T) {
	requireDesktopPicker(t)
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:auto-reconnect")
	a.Press("id:advanced")
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	p.SetDeadline(time.Now().Add(25 * time.Second))
	desktopFrame(p)
	a.WaitFor("id:files", 3*time.Second)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	listReport(p, 3)
	a.WaitFor("role:button report", 3*time.Second)
	a.Press("id:transfer-limits")
	a.Press("id:upload-limit-256")
	a.Press("id:download-limit-1024")
	a.Press("id:apply-limits")
	a.Press("role:button report")
	dir := t.TempDir()
	orig := filepath.Join(dir, "report")
	a.SaveFile = func(nsgotest.FileSave) string { return orig }
	a.Press("id:download")
	begin := func(p testpeer.Peer) {
		t.Helper()
		if name := p.Request(3); name != "C:\\report" {
			t.Fatal(name)
		}
		p.FT(4, 0, 3, "C:\\report")
		p.Send([]byte{0, 0, 0, 0})
		p.Request(4)
	}
	begin(p)
	p.FT(5, 0, 0, "x")
	a.WaitFor("text:1 B / 3 B", 3*time.Second)
	p.Close()
	a.WaitFor("id:connection-stage", 3*time.Second)
	p = testpeer.Accept(t, ln, 6)
	p.SetDeadline(time.Now().Add(25 * time.Second))
	desktopFrame(p)
	a.WaitFor("id:open-recovery", 3*time.Second)
	if a.Exists("id:panel") {
		t.Fatal("unsolicited file operation")
	}
	a.Press("id:open-recovery")
	a.WaitFor("id:restart-transfer", 3*time.Second)
	if got := a.Find("id:recovery-name").Text; got != "report" {
		t.Fatal(got)
	}
	a.Press("id:cancel-recovery")
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("partial local download", files, err)
	}
	a.Press("id:open-recovery")
	a.Clear("id:recovery-name")
	a.Type("id:recovery-name", "../other")
	if !a.Find("id:restart-transfer").Props.Disabled {
		t.Fatal("path traversal accepted as a file name")
	}
	a.Clear("id:recovery-name")
	a.Type("id:recovery-name", "copy.txt")
	if nsgotest.Target() != "" {
		a.Screenshot("file-recovery")
	}
	a.Press("id:restart-transfer")
	p.Request(7)
	p.FT(14, 0, 1, "")
	listReport(p, 3)
	begin(p)
	p.FT(5, 0, 0, "abc")
	p.FT(6, 0, 0, "")
	a.WaitFor("text:已完成", 3*time.Second)
	listReport(p, 3)
	a.WaitFor("role:button report", 3*time.Second)
	if a.Exists("id:open-recovery") {
		t.Fatal("duplicate recovery offered")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "copy.txt")); err != nil || string(got) != "abc" {
		t.Fatal(err, string(got))
	}
	if _, err := os.Stat(orig); !os.IsNotExist(err) {
		t.Fatal("recovery wrote old target")
	}
	a.Press("id:transfer-limits")
	if a.Find("id:upload-limit").Text != "256" || a.Find("id:download-limit").Text != "1024" {
		t.Fatal("limits lost on automatic reconnect")
	}
	a.Press("id:cancel-limits")
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	if a.Exists("id:error") {
		t.Fatal("stale reminder")
	}
}

func TestRecoverAuxiliaryFolder(t *testing.T) {
	recoverAuxiliaryFolder(t, false)
}

func TestRecoverAuxiliaryFolderAfterReconnect(t *testing.T) {
	recoverAuxiliaryFolder(t, true)
}

func recoverAuxiliaryFolder(t *testing.T, reconnect bool) {
	t.Helper()
	requireDesktopPicker(t)
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:separate-downloads")
	if reconnect {
		a.Press("id:auto-reconnect")
	}
	a.Press("id:connect")
	p := testpeer.Accept(t, ln, 6)
	aux := testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
	p.SetDeadline(time.Now().Add(25 * time.Second))
	aux.SetDeadline(time.Now().Add(25 * time.Second))
	desktopFrame(p)
	a.WaitFor("id:files", 3*time.Second)
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	list := func(parent bool) {
		t.Helper()
		dir, name := "C:\\docs", "a"
		meta := make([]byte, 44)
		if parent {
			dir, name, meta[0] = "C:\\", "docs", 16
		} else {
			meta[32] = 3
		}
		if got := p.Request(1); got != dir {
			t.Fatal(got)
		}
		p.FT(2, 1, 0, dir)
		p.FT(2, 1, 0, string(meta)+name)
		p.FT(2, 0, 0, "")
	}
	begin := func(peer testpeer.Peer) {
		t.Helper()
		name := peer.Request(3)
		if name != "C:\\docs\\a" {
			t.Fatal(name)
		}
		peer.FT(4, 0, 3, name)
		peer.Send([]byte{0, 0, 0, 0})
		peer.Request(4)
	}
	list(true)
	a.WaitFor("role:button 选择 docs", 3*time.Second)
	a.Press("role:button 选择 docs")
	dir := t.TempDir()
	a.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: dir}} }
	a.Press("id:download")
	list(false)
	aux.Request(7)
	aux.FT(14, 0, 1, "")
	begin(aux)
	aux.FT(5, 0, 0, "x")
	aux.Close()
	a.WaitFor("text:独立下载不可用，后续下载使用桌面连接", 3*time.Second)
	a.WaitFor("role:button 恢复下载", 3*time.Second)
	a.Press("role:button 恢复下载")
	a.WaitFor("id:restart-transfer", 3*time.Second)
	a.Press("id:cancel-recovery")
	a.WaitForGone("id:restart-transfer", 3*time.Second)
	if reconnect {
		p.Close()
		a.WaitFor("id:connection-stage", 3*time.Second)
		p = testpeer.Accept(t, ln, 6)
		aux = testpeer.AcceptInit(t, ln, 6, testpeer.DesktopName)
		p.SetDeadline(time.Now().Add(25 * time.Second))
		aux.SetDeadline(time.Now().Add(25 * time.Second))
		desktopFrame(p)
		a.WaitFor("id:open-recovery", 3*time.Second)
		a.Press("id:open-recovery")
	} else {
		a.Press("role:button 恢复下载")
	}
	a.WaitFor("id:restart-transfer", 3*time.Second)
	if got := a.Find("id:recovery-name").Text; got != "docs (2)" {
		t.Fatal(got)
	}
	if !reconnect && nsgotest.Target() != "" {
		a.Screenshot("file-recovery-folder")
	}
	a.Clear("id:recovery-name")
	a.Type("id:recovery-name", "docs")
	if !a.Find("id:restart-transfer").Props.Disabled {
		t.Fatal("would reuse a partial folder")
	}
	a.Clear("id:recovery-name")
	a.Type("id:recovery-name", "again")
	a.Press("id:restart-transfer")
	if reconnect {
		p.Request(7)
		p.FT(14, 0, 1, "")
	}
	list(true) // review the source
	list(false)
	dataPeer := p // fallback on the surviving desktop, after explicit consent
	if reconnect {
		dataPeer = aux
		aux.Request(7)
		aux.FT(14, 0, 1, "")
	}
	begin(dataPeer)
	dataPeer.FT(5, 0, 0, "abc")
	dataPeer.FT(6, 0, 0, "")
	a.WaitFor("text:已完成", 3*time.Second)
	if reconnect {
		list(true) // first refresh of the new panel
	}
	if data, err := os.ReadFile(filepath.Join(dir, "again", "a")); err != nil || string(data) != "abc" {
		t.Fatal(err, string(data))
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "docs")); err != nil || len(entries) != 0 {
		t.Fatal("original folder changed", entries, err)
	}
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	if a.Exists("id:error") {
		t.Fatal("superseded attempt left a recovery reminder")
	}
}

func TestRecoveryTargets(t *testing.T) {
	for _, up := range []bool{false, true} {
		f := session.File{Upload: up, Dir: true, Local: filepath.Join(t.TempDir(), "docs"), Remote: "/files/docs"}
		item := session.Recovery{File: f, PartialFolder: true}
		for _, name := range []string{"docs", "../else", "", ".", "..", "/other", "a/b"} {
			if _, err := recoveryTarget(item, name); err == nil {
				t.Fatalf("invalid target %q", name)
			}
		}
		next, err := recoveryTarget(item, "copy")
		if err != nil {
			t.Fatal(err)
		}
		if up && (next.Remote != "/files/copy" || next.Local != f.Local) || !up && (next.Local != filepath.Join(filepath.Dir(f.Local), "copy") || next.Remote != f.Remote) {
			t.Fatal(next)
		}
	}
}

func TestRecoverUploadAfterReview(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless drop dispatch")
	}
	a, ln := mockLogin(t)
	defer ln.Close()
	connect := func() testpeer.Peer {
		t.Helper()
		a.Press("id:connect")
		p := testpeer.Accept(t, ln, 6)
		a.WaitFor("id:files", 3*time.Second)
		return p
	}
	p := connect()
	a.Press("id:files")
	p.Request(7)
	p.FT(14, 0, 1, "")
	emptyDirectory(t, p, "C:\\")
	a.WaitFor("text:此目录为空", 3*time.Second)
	dir := t.TempDir()
	var uris []string
	for _, name := range []string{"first", "second"} {
		local := filepath.Join(dir, name)
		if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
		uris = append(uris, dropURL(local))
	}
	a.DropFiles("id:panel", uris...)
	a.WaitFor("id:confirm-drop", 3*time.Second)
	a.Press("id:confirm-drop")
	emptyDirectory(t, p, "C:\\")
	old := strings.TrimSuffix(p.Request(8), ",")
	p.ReadN(4)
	p.Close()
	a.WaitFor("id:error", 3*time.Second)

	a.Type("id:user", "another")
	other := connect()
	if a.Exists("id:panel") || a.Exists("id:open-recovery") {
		t.Fatal("another login got the recovery")
	}
	pressDesktopAction(a, "disconnect")
	a.WaitFor("id:connect", 3*time.Second)
	other.Close()
	a.Clear("id:user")

	p = connect()
	p.Request(7)
	p.FT(14, 0, 1, "")
	emptyDirectory(t, p, "C:\\")
	a.WaitFor("id:upload-review", 3*time.Second)
	a.WaitFor("text:此目录为空", 3*time.Second)
	if a.Exists("id:open-recovery") || !a.Find("id:upload").Props.Disabled {
		t.Fatal("allowed upload before review")
	}
	a.Press("id:dismiss-review")
	a.WaitFor("id:open-recovery", 3*time.Second)
	a.Press("id:open-recovery")
	if got := a.Find("id:recovery-name").Text; got != "first" {
		t.Fatal("lost order", got)
	}
	a.Press("id:recovery-next")
	if got := a.Find("id:recovery-name").Text; got != "second" {
		t.Fatal(got)
	}
	a.Press("id:remove-recovery")
	if got := a.Find("id:recovery-name").Text; got != "first" {
		t.Fatal(got)
	}
	a.Press("id:restart-transfer")
	emptyDirectory(t, p, "C:\\")
	part := strings.TrimSuffix(p.Request(8), ",")
	if part == old {
		t.Fatal("reused an unconfirmed upload")
	}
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
	rename := p.Request(10)
	if rename != part+"*C:\\first" {
		t.Fatal(rename)
	}
	p.FT(11, 8, 0, rename)
	a.WaitFor("text:已完成", 3*time.Second)
	emptyDirectory(t, p, "C:\\")
	if a.Exists("id:open-recovery") || len(a.Query("text:已完成")) != 1 {
		t.Fatal("recovery was not consumed exactly once")
	}
}
