package uvft

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
					entry("unrelated*file", 1) // Unsupported names must not hide collisions or prevent confirmation.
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
	for _, name := range []string{"../b", ".hidden", "..backup", ".中文"} {
		if c.Mkdir(t.Context(), "/a", name) == nil {
			t.Errorf("created %q", name)
		}
	}
}

func TestUploadRejectsSameSizeChanges(t *testing.T) {
	for _, mode := range []string{"overwrite", "replace"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "replace" && runtime.GOOS == "windows" {
				t.Skip("Windows does not allow replacing this open file")
			}
			local := filepath.Join(t.TempDir(), "working.bin")
			write := func(name, data string, stamp time.Time) {
				t.Helper()
				if err := os.WriteFile(name, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(name, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			// Explicit timestamps also exercise filesystems with coarse clocks.
			before := time.Unix(1700000000, 0)
			write(local, strings.Repeat("a", 2*BlockSize), before)
			revised := strings.Repeat("b", 2*BlockSize)
			var c *Client
			var aborted, changed bool
			c = mockClient(t, func(m Message) error {
				switch m.Kind {
				case DirectoryRequest:
					c.Deliver(Message{Kind: DirectoryEntry, Data: m.Data})
					c.Deliver(Message{Kind: DirectoryEntry})
				case Offer:
					c.Deliver(Message{Kind: Accept})
				case Block:
					if !changed {
						changed = true
						if mode == "overwrite" {
							write(local, revised, before.Add(time.Hour))
						} else {
							write(local+".new", revised, before)
							if err := os.Rename(local+".new", local); err != nil {
								t.Fatal(err)
							}
						}
					}
				case Abort:
					aborted = true
				default:
					t.Fatalf("unexpected message %d after source changed", m.Kind)
				}
				return nil
			})
			err := c.Upload(t.Context(), local, "/working.bin", UploadHooks{})
			if !changed || !aborted || !errors.Is(err, ErrDisabled) || !strings.Contains(err.Error(), "源文件已改变") {
				t.Fatal("unexpected result", err)
			}
		})
	}
}

func TestUploadDirectoryCapacity(t *testing.T) {
	local := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(local, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var files []UploadFile
	for _, name := range []string{"/a", "/b"} {
		f, err := PrepareUpload(local, name, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	var c *Client
	var offers, commits int
	c = mockClient(t, func(m Message) error {
		switch m.Kind {
		case DirectoryRequest:
			c.Deliver(Message{Kind: DirectoryEntry, Data: m.Data})
			entry := func(name string) {
				c.Deliver(Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), name...)})
			}
			for i := range maxDirectoryEntries - 2 {
				entry(strconv.Itoa(i))
			}
			entry("unsupported*") // Hidden from the UI, still counts toward the limit.
			for i := range offers {
				entry(files[i].pending.Temporary[1:])
			}
			c.Deliver(Message{Kind: DirectoryEntry})
		case Offer:
			offers++
			c.Deliver(Message{Kind: Accept})
		case Command:
			commits++
			c.Deliver(Message{Kind: CommandReturn, Param: 8, Data: m.Data})
		}
		return nil
	})
	c.inbox = make(chan Message, maxDirectoryEntries+3)
	err := c.UploadBatch(t.Context(), files, UploadHooks{})
	if err == nil || !strings.Contains(err.Error(), "100000") || offers != 0 || !c.Allowed() {
		t.Fatalf("over limit: offers=%d, err=%v", offers, err)
	}
	// The temporary and final names occupy only one slot, even at the limit.
	if err := c.UploadBatch(t.Context(), files[:1], UploadHooks{}); err != nil || offers != 1 || commits != 1 {
		t.Fatalf("at limit: offers=%d, commits=%d, err=%v", offers, commits, err)
	}
}

func TestUploadBatchLimit(t *testing.T) {
	if size := uploadBatchSize(99999); size != 3125 {
		t.Fatalf("unexpected batch size for a large directory: %d", size)
	}
	// The source grew after the scan. Each open must update the aggregate.
	local := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(local, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	files := make([]UploadFile, 513)
	for i := range files {
		f, err := PrepareUpload(local, "/file"+strconv.Itoa(i), 1)
		if err != nil {
			t.Fatal(err)
		}
		files[i] = f
	}
	var c *Client
	var lists, offers, commits int
	c = mockClient(t, func(m Message) error {
		switch m.Kind {
		case DirectoryRequest:
			lists++
			c.Deliver(Message{Kind: DirectoryEntry, Data: m.Data})
			for i := range offers {
				name := files[i].pending.Temporary
				if i < commits {
					name = files[i].pending.Remote
				}
				data := make([]byte, 44)
				data[32] = 3
				c.Deliver(Message{Kind: DirectoryEntry, Data: append(data, name[1:]...)})
			}
			c.Deliver(Message{Kind: DirectoryEntry})
		case Offer:
			offers++
			if offers-commits > 512 {
				t.Fatal("too many temporary files")
			}
			c.Deliver(Message{Kind: Accept})
		case Command:
			commits++
			c.Deliver(Message{Kind: CommandReturn, Param: 8, Data: m.Data})
		}
		return nil
	})
	c.inbox = make(chan Message, len(files)+2)
	var done, total int64
	err := c.UploadBatch(t.Context(), files, UploadHooks{Progress: func(n, size int64) {
		if n < done || n > size {
			t.Fatal(n, size)
		}
		done, total = n, size
	}})
	if err != nil || commits != len(files) || lists != 3 || done != total || done != int64(len(files))*3 {
		t.Fatal(err, commits, lists, done, total)
	}
}
