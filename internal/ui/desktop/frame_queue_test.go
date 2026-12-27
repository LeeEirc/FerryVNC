package desktop

import (
	"image"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/nsgo-dev/nsgo/core"
)

func TestFrameQueueKeepsLatest(t *testing.T) {
	var q frameQueue
	var callbacks []func()
	var shown []submission
	post := func(f func()) { callbacks = append(callbacks, f) }
	present := func(s submission) { shown = append(shown, s) }
	at := time.Unix(0, 0)
	frame := &display.Frame{}
	for i := range 240 {
		frame = &display.Frame{Size: image.Pt(i+1, 2)}
		wait := q.enqueue(submission{frame: frame, updated: true, posted: at.Add(time.Duration(i) * time.Millisecond)}, post, present)
		if wait != time.Duration(i)*time.Millisecond {
			t.Fatal("queue age lost", wait)
		}
	}
	cursor := &core.CustomCursor{}
	q.enqueue(submission{frame: frame, cursor: cursor, posted: at.Add(time.Second)}, post, present)
	if len(callbacks) != 1 || len(shown) != 0 {
		t.Fatalf("queued %d callbacks", len(callbacks))
	}
	callbacks[0]()
	if len(shown) != 1 || !shown[0].updated || shown[0].merged != 239 || shown[0].frame != frame || shown[0].cursor != cursor {
		t.Fatal("did not submit the latest image and cursor", shown)
	}
	if wait := q.enqueue(submission{frame: frame, posted: at.Add(2 * time.Second)}, post, present); wait != 0 || len(callbacks) != 2 {
		t.Fatal("stalled queue did not recover")
	}
	callbacks[1]()
	if shown[1].updated || shown[1].merged != 0 {
		t.Fatal("cursor-only update counted as remote frame")
	}
}

// Measure the entire loop from the NSGo input event, through the socket,
// back to a unique colour on the canvas. This is not physical scan-out.
func TestVideoInputEcho(t *testing.T) {
	a, p := mockDesktop(t)
	p.SetDeadline(time.Now().Add(3 * time.Minute))
	// Switch to a 1080p desktop, then push Tight fills. Every reply has
	// its own marker so a stale, dropped or reordered echo fails the test.
	p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 7, 128, 4, 56, 255, 255, 255, 33})
	p.Want([]byte{3, 0, 0, 0, 0, 0, 7, 128, 4, 56})
	fill := []byte{0, 0, 0, 1, 0, 0, 0, 0, 7, 128, 4, 56, 0, 0, 0, 7, 128, 1, 21, 37}
	p.Send(append([]byte{150}, fill...))
	pull := expectVideoUpdates(t, p, 1920, 1080)
	wait := func(red byte) {
		a.WaitUntil(3*time.Second, func() bool {
			tiles := a.Find("id:canvas").Children
			if len(tiles) == 0 {
				return false
			}
			last := tiles[len(tiles)-1].Image.Source.Pixels
			return last != nil && last.Pix[len(last.Pix)-4] == red
		})
	}
	wait(1)
	// A resize snapshot can see the new pixels before their update is
	// submitted to the UI. Wait until the desktop accepts input, too.
	a.WaitForGone("id:first-frame", 3*time.Second)
	rounds := 4
	if os.Getenv("FERRY_VIDEO_BENCH") == "1" {
		rounds = 120
	}
	for _, name := range []string{"click", "key"} {
		times := make([]time.Duration, rounds)
		for i := range rounds {
			start := time.Now()
			if name == "click" {
				a.MouseDown("id:canvas", core.MouseButtonLeft)
				a.MouseUp("id:canvas", core.MouseButtonLeft)
				if msg := p.ReadN(12); msg[0] != 5 || msg[1] != 1 || msg[6] != 5 || msg[7] != 0 {
					t.Fatalf("click: %x", msg)
				}
			} else {
				a.KeyDown("z")
				a.KeyUp("z")
				p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z', 4, 0, 0, 0, 0, 0, 0, 'z'})
			}
			fill[17]++
			p.Send(fill)
			wait(fill[17])
			times[i] = time.Since(start)
			if pull != nil {
				p.Want(pull)
			}
		}
		if rounds >= 100 {
			slices.Sort(times)
			t.Logf("%s loopback events=%d median=%v p95=%v p99=%v", name, rounds, times[(rounds-1)/2], times[(95*rounds-1)/100], times[(99*rounds-1)/100])
		}
	}
}
