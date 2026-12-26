package desktop

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestFileTransferRate(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the simulated clock and save dialog")
	}
	a, p := selectReport(t)
	dst := filepath.Join(t.TempDir(), "report")
	a.SaveFile = func(nsgotest.FileSave) string { return dst }
	a.Press("id:download")
	p.Request(3)
	p.FT(4, 0, 4096, "C:\\report")
	p.Send([]byte{0, 0, 0, 0})
	p.Request(4)
	a.WaitFor("text:0 B / 4.0 KiB", time.Second)

	// The queue throttles progress notifications using real time. Ensure
	// the first block rebuilds the row halfway through the sample.
	a.Advance(500 * time.Millisecond)
	time.Sleep(110 * time.Millisecond)
	p.FT(5, 0, 0, strings.Repeat("a", 2048))
	const progress = "text:2.0 KiB / 4.0 KiB"
	a.WaitFor(progress, time.Second)
	a.Advance(500 * time.Millisecond)
	if !a.Exists(progress + " · 2.0 KiB/s") {
		t.Fatal("progress update restarted rate sampling", a.Dump())
	}
	a.Advance(time.Second)
	if !a.Exists(progress + " · 0 B/s") {
		t.Fatal("stalled transfer retained its old rate", a.Dump())
	}
	a.Press("id:close-files")
	a.Press("id:files")
	if !a.Exists(`text:"2.0 KiB / 4.0 KiB"`) {
		t.Fatal("reopening the panel must start a fresh sample", a.Dump())
	}
	a.Advance(time.Second)
	if !a.Exists(progress + " · 0 B/s") {
		t.Fatal("panel included bytes transferred before reopening", a.Dump())
	}
	p.FT(5, 0, 0, strings.Repeat("b", 2048))
	p.FT(6, 0, 0, "")
	a.WaitFor("text:已完成", time.Second)
	if !a.Exists(`text:"4.0 KiB / 4.0 KiB"`) {
		t.Fatal("completed task still shows a rate", a.Dump())
	}
}
