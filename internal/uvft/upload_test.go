package uvft

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUploadConfirmation(t *testing.T) {
	for _, scenario := range []string{"ok", "reject", "wrong length", "exists", "rename failed", "lost", "wrong path", "cancel", "changed", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			local := filepath.Join(t.TempDir(), "name")
			if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			var c *Client
			var temp string
			var sent, renamed, aborted bool
			entry := func(name string, size uint32) {
				data := make([]byte, 44)
				binary.LittleEndian.PutUint32(data[32:], size)
				c.Deliver(Message{Kind: DirectoryEntry, Data: append(data, name...)})
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			life, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			c = mockClient(t, func(m Message) error {
				switch m.Kind {
				case DirectoryRequest:
					c.Deliver(Message{Kind: DirectoryEntry, Data: m.Data})
					if temp != "" {
						size := uint32(3)
						if scenario == "wrong length" {
							size++
						}
						entry(temp, size)
						if scenario == "exists" {
							entry("name", 5)
						}
					}
					c.Deliver(Message{Kind: DirectoryEntry})
				case Offer:
					if !strings.HasSuffix(string(m.Data), ".part,") || !strings.HasPrefix(string(m.Data), "C:\\FerryVNC-") || m.Size != 3 {
						t.Fatal(m)
					}
					temp = string(m.Data[3 : len(m.Data)-1])
					size := uint32(0)
					if scenario == "reject" {
						size = Failure
					}
					c.Deliver(Message{Kind: Accept, Size: size, Data: []byte("ignored\x00")})
				case Block:
					if string(m.Data) != "abc" {
						t.Fatal("wrong block")
					}
					sent = true
					if scenario == "cancel" {
						cancel()
					}
					if scenario == "changed" {
						if err := os.Truncate(local, 1); err != nil {
							t.Fatal(err)
						}
					}
				case Abort:
					aborted = true
				case Command:
					renamed = true
					if string(m.Data) != "C:\\"+temp+"*C:\\name" || m.Param != 5 {
						t.Fatal(m)
					}
					reply := Message{Kind: CommandReturn, Param: 8, Data: m.Data}
					switch scenario {
					case "lost":
						disconnect()
						return nil
					case "wrong path":
						reply.Data = []byte("other")
					case "timeout":
						return nil
					case "rename failed":
						reply.Size = Failure
					}
					c.Deliver(reply)
				}
				return nil
			})
			c.life = life
			if scenario == "timeout" {
				c.timeout = time.Millisecond
			}
			err := c.Upload(ctx, local, "/name", UploadHooks{})
			if (err == nil) != (scenario == "ok") {
				t.Fatal(err)
			}
			if (scenario == "reject") == sent {
				t.Fatal("unexpected data")
			}
			if (scenario == "cancel" || scenario == "changed") != aborted {
				t.Fatal("unexpected abort")
			}
			if (scenario == "lost" || scenario == "wrong path" || scenario == "timeout") != errors.Is(err, ErrUnconfirmed) {
				t.Fatal(err)
			}
			if (scenario == "exists" || scenario == "wrong length" || scenario == "reject" || aborted) == renamed {
				t.Fatal("unexpected commit")
			}
		})
	}
}

func TestRejectDotAndCommands(t *testing.T) {
	c := mockClient(t, func(m Message) error { t.Fatal(m); return nil })
	if c.Upload(t.Context(), "ignored", "/.a", UploadHooks{}) == nil {
		t.Fatal("dot file")
	}
	if c.Mkdir(t.Context(), "/a", "../b") == nil {
		t.Fatal("traversal")
	}
}
