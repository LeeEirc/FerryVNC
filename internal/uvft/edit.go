package uvft

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

var ErrEntryChanged = errors.New("远端项目已发生变化，请刷新目录后重新确认")

// x11vnc omits hidden names from the listing. Only edit visible entries
// and check the destination again immediately before a rename.
func (c *Client) editTarget(ctx context.Context, dir string, selected Entry) (string, []Entry, error) {
	if err := CheckPath(dir); err != nil {
		return "", nil, err
	}
	if err := CheckName(selected.Name); err != nil {
		return "", nil, err
	}
	if strings.HasPrefix(selected.Name, ".") {
		return "", nil, errors.New("不能修改根目录或隐藏项")
	}
	name, err := c.wirePath(path.Join(dir, selected.Name))
	if err != nil {
		return "", nil, err
	}
	entries, err := c.List(ctx, dir)
	if err != nil {
		return "", nil, err
	}
	if current := c.lookup(entries, selected.Name); current == nil || *current != selected {
		return "", nil, ErrEntryChanged
	}
	return name, entries, nil
}

func (c *Client) Rename(ctx context.Context, dir string, selected Entry, newName string) error {
	if err := CheckNewName(newName); err != nil {
		return err
	}
	dst, err := c.wirePath(path.Join(dir, newName))
	if err != nil {
		return err
	}
	src, entries, err := c.editTarget(ctx, dir, selected)
	if err != nil {
		return err
	}
	if c.lookup(entries, newName) != nil {
		return ErrExists
	}
	return c.edit(ctx, 5, 8, src+"*"+dst)
}

// WinVNC deletes recursively, even if the directory changed after List.
func (c *Client) CanDelete(selected Entry) bool {
	return !(c.ultra && selected.Dir) && !strings.HasPrefix(selected.Name, ".")
}

// LibVNCServer uses the same command for unlink and rmdir. Check for
// visible children first. The server also rejects nonempty directories.
func (c *Client) Delete(ctx context.Context, dir string, selected Entry) error {
	if c.ultra && selected.Dir {
		return errors.New("UltraVNC 会递归删除目录，已停用此操作")
	}
	src, _, err := c.editTarget(ctx, dir, selected)
	if err != nil {
		return err
	}
	if selected.Dir {
		children, err := c.List(ctx, path.Join(dir, selected.Name))
		if err != nil {
			return err
		}
		if len(children) != 0 {
			return errors.New("只能删除空目录")
		}
	}
	return c.edit(ctx, 4, 7, src)
}

func (c *Client) edit(ctx context.Context, action, reply byte, payload string) error {
	err := c.command(ctx, action, reply, payload)
	if err != nil && c.Disabled() {
		return fmt.Errorf("%w：%w", ErrUnconfirmed, err)
	}
	return err
}
