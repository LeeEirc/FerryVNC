package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTransferLimitDialog(t *testing.T) {
	a, p := selectReport(t)
	defer p.Close()
	open := func() {
		a.Press("id:transfer-limits")
		a.WaitFor("id:upload-limit", 2*time.Second)
	}
	open()
	a.Type("id:upload-limit", "-2")
	if !a.Find("id:apply-limits").Props.Disabled {
		t.Fatal("negative speed accepted")
	}
	a.Press("id:upload-limit-256")
	a.Type("id:download-limit", "1.5")
	if !a.Find("id:apply-limits").Props.Disabled {
		t.Fatal("fractional speed accepted")
	}
	a.Press("id:download-limit-1024")
	if nsgotest.Target() != "" {
		a.Screenshot("file-limits")
	}
	a.Press("id:apply-limits")
	a.Press("id:close-files")
	a.Press("id:files")
	open()
	if a.Find("id:upload-limit").Text != "256" || a.Find("id:download-limit").Text != "1024" {
		t.Fatal("panel lost limits")
	}
	a.Press("id:upload-limit-off")
	a.Press("id:cancel-limits")
	open()
	if a.Find("id:upload-limit").Text != "256" {
		t.Fatal("canceled limit applied")
	}
	a.Clear("id:upload-limit")
	a.Type("id:upload-limit", "0")
	a.Press("id:download-limit-off")
	a.Press("id:apply-limits")
	open()
	if a.Find("id:upload-limit").Text != "" || a.Find("id:download-limit").Text != "" {
		t.Fatal("could not reset to unlimited")
	}
	a.Press("id:cancel-limits")
}

func TestParseTransferLimit(t *testing.T) {
	for in, want := range map[string]int{"": 0, " 0 ": 0, "1024": 1024, " 42  ": 42, "2.5": -1, "-1": -1, "2147483648": -1} {
		if got := parseTransferLimit(in); got != want {
			t.Errorf("parseTransferLimit(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestApplyLimitDuringDownload(t *testing.T) {
	requireDesktopPicker(t)
	a, p := selectReport(t)
	defer p.Close()
	p.SetDeadline(time.Now().Add(25 * time.Second))
	dst := filepath.Join(t.TempDir(), "download.bin")
	a.SaveFile = func(nsgotest.FileSave) string { return dst }
	a.Press("id:transfer-limits")
	a.Type("id:download-limit", "1")
	a.Press("id:apply-limits")
	a.Press("id:download")
	name := p.Request(3)
	data := strings.Repeat("d", 8192)
	p.FT(4, 0, uint32(len(data)), name)
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	p.FT(5, 0, 0, data)
	p.FT(6, 0, 0, "")
	a.WaitFor("text:0 B / 8.0 KiB", 2*time.Second)
	a.Press("id:transfer-limits")
	if a.Exists("text:已完成") || a.Find("id:download-limit").Text != "1" {
		t.Fatal("limit not active")
	}
	a.Press("id:download-limit-off")
	a.Press("id:apply-limits")
	a.WaitFor("text:已完成", 2*time.Second)
	if b, err := os.ReadFile(dst); err != nil || string(b) != data {
		t.Fatal("incomplete download", err)
	}
}
