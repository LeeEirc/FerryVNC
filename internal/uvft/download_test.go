package uvft

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func mockClient(t *testing.T, send func(Message) error) *Client {
	c := NewClient(t.Context(), nil, new(Limits), nil)
	c.allowed = true
	c.send = send
	c.timeout = 100 * time.Millisecond
	return c
}

func TestBacklogBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient(t.Context(), nil, new(Limits), func() error { return nil })
		packet := Message{Kind: Block, Data: []byte("x")}
		fill := func() {
			for range cap(c.inbox) {
				if c.Deliver(packet) {
					t.Fatal("premature overflow")
				}
			}
		}
		fill()
		// A short burst recovers. The next burst gets a fresh budget.
		go func() {
			time.Sleep(80 * time.Millisecond)
			<-c.inbox
		}()
		if c.Deliver(packet) {
			t.Fatal("short stall disabled transfer")
		}
		for range cap(c.inbox) {
			<-c.inbox
		}
		fill()
		start := time.Now()
		go func() {
			time.Sleep(80 * time.Millisecond)
			<-c.inbox
		}()
		if c.Deliver(packet) || !c.Deliver(packet) || time.Since(start) != 100*time.Millisecond {
			t.Fatal("full queue must share one grace period")
		}
		if !c.Disabled() || len(c.inbox) != 0 {
			t.Fatal("failed transfer retained the backlog")
		}
	})
}

func TestDownload(t *testing.T) {
	for _, tc := range []struct {
		name string
		size uint32
		data string
		ok   bool
	}{
		{"empty", 0, "", true}, {"short", 3, "ab", false}, {"extra", 2, "abc", false},
		{"refused", Failure, "", false}, {"limit", Failure - 1, "", false}, {"ok", 2, "ab", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []Message
			c := mockClient(t, func(m Message) error { sent = append(sent, m); return nil })
			c.Deliver(Message{Kind: Header, Size: tc.size, Data: []byte("C:\\a,b,01/01/2025 01:00")})
			if tc.data != "" {
				c.Deliver(Message{Kind: Block, Data: []byte(tc.data)})
			}
			c.Deliver(Message{Kind: End})
			dir := t.TempDir()
			dst := filepath.Join(dir, "local")
			err := c.Download(t.Context(), "/a,b", dst, nil, nil)
			if (err == nil) != tc.ok {
				t.Fatal(err)
			}
			if tc.size != Failure && (len(sent) < 2 || sent[1].Kind != Header || sent[1].Size != tc.size || len(sent[1].Data) != 0) {
				t.Fatal(sent)
			}
			entries, _ := os.ReadDir(dir)
			if !tc.ok {
				if len(entries) != 0 {
					t.Fatal(entries)
				}
				return
			}
			b, err := os.ReadFile(dst)
			if err != nil || string(b) != tc.data {
				t.Fatal(err, string(b))
			}
			if !errors.Is(c.Download(t.Context(), "/a", dst, nil, nil), ErrExists) {
				t.Fatal("overwrite")
			}
		})
	}
}

func TestDownloadReviewedSize(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ultra    bool
		reviewed int64
		actual   uint32
	}{
		{"still empty", false, 0, 0},
		{"empty file grew", false, 0, 3},
		{"file shrank", true, 3, 0},
		{"empty file grew on WinVNC", true, 0, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []Message
			c := mockClient(t, func(m Message) error { sent = append(sent, m); return nil })
			c.ultra = tc.ultra
			c.Deliver(Message{Kind: Header, Size: tc.actual, Data: []byte("C:\\a")})
			c.Deliver(Message{Kind: End})
			dir := t.TempDir()
			dst := filepath.Join(dir, "a")
			err := c.Download(t.Context(), "/a", dst, &tc.reviewed, nil)
			if len(sent) != 2 || sent[0].Kind != Request {
				t.Fatal(sent)
			}
			reply := sent[1]
			if tc.reviewed == int64(tc.actual) {
				info, statErr := os.Stat(dst)
				if err != nil || statErr != nil || info.Size() != 0 || reply.Kind != Header || reply.Size != 0 {
					t.Fatal(err, statErr, reply)
				}
				return
			}
			if !errors.Is(err, ErrRemoteChanged) {
				t.Fatal(err)
			}
			if tc.ultra {
				if reply.Kind != Header || reply.Size != Failure || !c.Allowed() {
					t.Fatal("WinVNC requires a negative header", reply)
				}
			} else if reply.Kind != Abort || !c.Disabled() {
				t.Fatal("x11vnc requires abort and channel retirement", reply)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatal(files, err)
			}
		})
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func TestDiskAndTimeout(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		var aborted bool
		c := mockClient(t, func(m Message) error { aborted = m.Kind == Abort; return nil })
		want := io.ErrShortWrite
		if timeout {
			c.timeout = time.Millisecond
			want = context.DeadlineExceeded
		} else {
			c.Deliver(Message{Kind: Header, Size: 3, Data: []byte("a")})
			c.Deliver(Message{Kind: Block, Data: []byte("a")})
		}
		if err := c.receive(t.Context(), "a", fullDisk{}, nil, nil); !errors.Is(err, want) || !aborted || !c.Disabled() {
			t.Fatal(err)
		}
	}
}
func TestCommitRace(t *testing.T) {
	c := mockClient(t, func(m Message) error { return nil })
	c.Deliver(Message{Kind: Header, Data: []byte("C:\\a")})
	c.Deliver(Message{Kind: End})
	dst := filepath.Join(t.TempDir(), "a")
	err := c.Download(t.Context(), "/a", dst, nil, func(_, _ int64) {
		if err := os.WriteFile(dst, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	b, _ := os.ReadFile(dst)
	if !errors.Is(err, ErrExists) || !bytes.Equal(b, []byte("before")) {
		t.Fatal(err, string(b))
	}
	if matchesHeader([]byte("a,b,invalid"), "a,b") || matchesHeader([]byte("a,01/31/2025 05:99"), "a") {
		t.Fatal("bad time accepted")
	}
}
