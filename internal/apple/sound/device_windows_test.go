//go:build amd64 || arm64

package sound

import (
	"os"
	"testing"
	"time"
)

func TestWASAPIEndpointRefresh(t *testing.T) {
	if os.Getenv("FERRY_TEST_AUDIO_DEVICE") != "1" {
		t.Skip("requires a default output device")
	}
	d, err := openDevice(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	silence := make([]int16, frameCount*channels)
	for range 3 {
		if err := d.write(silence, nil); err != nil {
			t.Fatal(err)
		}
	}
	if !d.started || d.id == "" {
		t.Fatal("no active audio endpoint")
	}
	// Simulate a stale endpoint ID without changing the user's system
	// settings. The real default client must be reopened and primed again.
	d.id = "stale test endpoint"
	d.nextCheck = time.Time{}
	if err := d.write(silence, nil); err != nil {
		t.Fatal(err)
	}
	if d.started || d.id == "stale test endpoint" || d.id == "" {
		t.Fatal("did not rebind the endpoint")
	}
	for range 2 {
		if err := d.write(silence, nil); err != nil {
			t.Fatal(err)
		}
	}
	if !d.started {
		t.Fatal("new client did not start")
	}
}
