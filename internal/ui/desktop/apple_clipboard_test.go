package desktop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestFetchClipboard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("requires simulated clipboard")
	}
	for _, scenario := range []string{"fresh", "local change", "cancel", "error", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			stopped := make(chan struct{})
			fetch := func(ctx context.Context) (string, error) {
				close(started)
				defer close(stopped)
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-release:
				}
				switch scenario {
				case "error":
					return "", errors.New("read failed")
				case "empty":
					return "", nil
				default:
					return "远端🌊", nil
				}
			}
			var waiting *core.Signal[bool]
			a := startUI(t, func(cx *core.Scope) core.Node {
				waiting = core.NewSignal(cx, false)
				status := core.NewSignal(cx, "idle")
				cx.Effect(func() {
					if waiting.Get() {
						fetchClipboard(cx, fetch, waiting.Get, func(text string) {
							status.Set("confirm " + text)
						}, func(text, message string) {
							if text != "" {
								cx.SetClipboard(text)
								status.Set("copied")
							} else {
								status.Set(message)
							}
						})
					}
				})
				return core.Text{ContentFunc: status.Get}
			})
			a.Clipboard = "local"
			a.Post(func() { waiting.Set(true) })
			closed := func(ch <-chan struct{}) bool {
				select {
				case <-ch:
					return true
				default:
					return false
				}
			}
			a.WaitUntil(time.Second, func() bool { return closed(started) })
			status, want := "copied", "local"
			switch scenario {
			case "cancel":
				a.Post(func() { waiting.Set(false) })
				a.WaitUntil(time.Second, func() bool { return closed(stopped) })
				status = "idle"
			case "local change":
				a.ClipboardChangeCount++ // Even re-copying the same text counts.
				status = "confirm 远端🌊"
			case "error":
				status = "无法接收远端剪贴板文本"
			case "empty":
				status = "远端剪贴板没有可接收的文本"
			default:
				want = "远端🌊"
			}
			close(release)
			a.WaitFor("text:"+status, time.Second)
			if a.Clipboard != want {
				t.Fatalf("updated local clipboard to %q, expected %q", a.Clipboard, want)
			}
		})
	}
}
