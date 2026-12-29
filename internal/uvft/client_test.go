package uvft

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDirectoryLimit(t *testing.T) {
	// The complete reply is queued before List starts. A busy runner can
	// pause between NewTimer and select for longer than the mock timeout.
	synctest.Test(t, checkDirectoryLimit)
}

func checkDirectoryLimit(t *testing.T) {
	const limit = 100_000
	c := mockClient(t, func(m Message) error {
		if m.Kind != DirectoryRequest {
			t.Fatal(m)
		}
		return nil
	})
	// Feed a complete reply, including a pseudo-entry after the last real one.
	c.inbox = make(chan Message, limit+4) // echo, one extra file, ".." and terminator
	file := Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), "file"...)}
	list := func(dir string, n int) ([]Entry, error) {
		t.Helper()
		c.Deliver(Message{Kind: DirectoryEntry, Data: []byte("C:\\" + dir)})
		for range n {
			c.Deliver(file)
		}
		c.Deliver(Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), ".."...)})
		c.Deliver(Message{Kind: DirectoryEntry})
		return c.List(t.Context(), "/"+dir)
	}
	if got, err := list("full", limit); err != nil || len(got) != limit {
		t.Fatalf("at limit: got %d entries, %v", len(got), err)
	}
	if got, err := list("large", limit+1); got != nil || err == nil ||
		!strings.Contains(err.Error(), "100000") || errors.Is(err, ErrDisabled) || !c.Allowed() {
		t.Fatalf("over limit: got %d entries, %v (allowed=%v)", len(got), err, c.Allowed())
	}
	if got, err := list("other", 1); err != nil || len(got) != 1 || got[0].Name != "file" {
		t.Fatalf("next directory: got %v, %v", got, err)
	}
}

func TestDirectoryDrainTerminator(t *testing.T) {
	for _, last := range []byte{DirectoryEntry, End} {
		c := mockClient(t, func(Message) error { return nil })
		c.Deliver(Message{Kind: DirectoryEntry, Data: []byte("C:\\")})
		c.Deliver(Message{Kind: DirectoryEntry, Data: []byte("short")})
		c.Deliver(Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), "tail"...)})
		c.Deliver(Message{Kind: last})
		got, err := c.List(t.Context(), "/")
		// A file End is also empty but cannot terminate a directory reply.
		if got != nil || err == nil || c.Disabled() != (last == End) || len(c.inbox) != 0 {
			t.Fatalf("terminator %d: got %v, %v (disabled=%v)", last, got, err, c.Disabled())
		}
	}
}

func TestDirectoryDrainDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := mockClient(t, func(Message) error { return nil })
		c.Deliver(Message{Kind: DirectoryEntry, Data: []byte("C:\\")})
		c.Deliver(Message{Kind: DirectoryEntry, Data: []byte("short")})
		// A rejected listing must not hold the file slot indefinitely just
		// because more entries arrive before each per-message timeout.
		go func() {
			for range 2 {
				time.Sleep(40 * time.Millisecond)
				c.Deliver(Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), "tail"...)})
			}
		}()
		start := time.Now()
		got, err := c.List(t.Context(), "/")
		if got != nil || !errors.Is(err, context.DeadlineExceeded) || !c.Disabled() || time.Since(start) != c.timeout {
			t.Fatalf("expected a bounded drain, got %v after %v", err, time.Since(start))
		}
	})
}
