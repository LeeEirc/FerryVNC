package uvft

import (
	"errors"
	"testing"
)

func TestRenameAndDelete(t *testing.T) {
	var c *Client
	var commands []string
	c = mockClient(t, func(m Message) error {
		switch m.Kind {
		case DirectoryRequest:
			c.Deliver(Message{Kind: DirectoryEntry, Data: m.Data})
			for _, name := range []string{"a", "exists"} {
				c.Deliver(Message{Kind: DirectoryEntry, Data: append(make([]byte, 44), name...)})
			}
			c.Deliver(Message{Kind: DirectoryEntry})
		case Command:
			commands = append(commands, string(m.Data))
			reply := Message{Kind: CommandReturn, Data: m.Data}
			switch m.Param {
			case 4:
				reply.Param = 7
			case 5:
				reply.Param = 8
			default:
				t.Fatal(m)
			}
			c.Deliver(reply)
		default:
			t.Fatal(m)
		}
		return nil
	})
	ctx := t.Context()
	a := Entry{Name: "a"}
	for _, bad := range []string{"", "/", "../b", "missing", ".hidden"} {
		if err := c.Delete(ctx, "/", Entry{Name: bad}); err == nil {
			t.Fatal("deleted", bad)
		}
	}
	for _, bad := range []string{"", "..", "a/b", ".hidden", "new*old"} {
		if err := c.Rename(ctx, "/", a, bad); err == nil {
			t.Fatal("renamed", bad)
		}
	}
	for _, stale := range []Entry{{Name: "a", Dir: true}, {Name: "a", Size: 1}} {
		if c.Delete(ctx, "/", stale) == nil || c.Rename(ctx, "/", stale, "new") == nil {
			t.Fatal("modified replaced entry", stale)
		}
	}
	if err := c.Rename(ctx, "/", a, "exists"); !errors.Is(err, ErrExists) || len(commands) != 0 {
		t.Fatal(err, commands)
	}
	if err := c.Rename(ctx, "/d", a, "中, 文"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "/d", a); err != nil {
		t.Fatal(err)
	}
	if len(commands) != 2 || commands[0] != "C:\\d\\a*C:\\d\\中, 文" || commands[1] != "C:\\d\\a" {
		t.Fatal(commands)
	}
}
