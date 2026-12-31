//go:build !android && (amd64 || arm64)

package sound

import (
	"os"
	"testing"
	"time"
)

// Only use a dedicated virtual PulseAudio server. Start capturing the sink's
// monitor before the test, stop the server at +8 s and restart at +10 s.
// The first six seconds provide full, half and muted signal for comparison.
func TestVirtualVolumeRecovery(t *testing.T) {
	if os.Getenv("FERRY_TEST_VIRTUAL_RECOVERY") != "1" {
		t.Skip("requires an isolated virtual sink and external server restart")
	}
	packet := leftPacket(t)
	p := NewResilient()
	defer p.Close()
	started := time.Now()
	t.Logf("start_unix_ms=%d", started.UnixMilli())
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	firstFailure, recovered := false, false
	var atFailure uint64
	for _, phase := range []struct {
		until  time.Duration
		volume int
		muted  bool
	}{{2 * time.Second, 100, false}, {4 * time.Second, 50, false}, {6 * time.Second, 50, true}, {15 * time.Second, 100, false}} {
		p.SetVolume(phase.volume, phase.muted)
		t.Logf("elapsed_ms=%d volume=%d muted=%t submitted=%d", time.Since(started).Milliseconds(), phase.volume, phase.muted, p.Played())
		before := p.Played()
		for time.Since(started) < phase.until {
			if err := p.Push(packet); err != nil {
				t.Fatal(err)
			}
			<-ticker.C
			p.mu.Lock()
			down, played := p.unavailable, p.played
			p.mu.Unlock()
			switch {
			case down && !firstFailure:
				t.Logf("elapsed_ms=%d disconnected submitted=%d", time.Since(started).Milliseconds(), played)
				if time.Since(started) < 6*time.Second {
					t.Fatal("device failed before volume sampling completed")
				}
				firstFailure = true
				atFailure = played
			case down && !recovered && played != atFailure:
				t.Fatal("packets counted while disconnected")
			case !down && firstFailure && !recovered:
				t.Logf("elapsed_ms=%d recovered submitted=%d", time.Since(started).Milliseconds(), played)
				recovered = true
			}
		}
		if p.Played()-before < 100 {
			t.Fatal("too few packets delivered in phase")
		}
	}
	t.Logf("elapsed_ms=%d submitted=%d", time.Since(started).Milliseconds(), p.Played())
	if !recovered || p.Unavailable() || p.Played() < atFailure+100 {
		t.Fatal("expected a server restart followed by sustained playback")
	}
}
