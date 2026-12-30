package uvft

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

var ErrExists = errors.New("已存在同名文件")
var ErrRemoteChanged = errors.New("远端源文件类型或大小已改变，请重新选择")

const MaxSize = int64(Failure) - 1

type Progress func(done, total int64)

func matchesHeader(data []byte, requested string) bool {
	name := strings.TrimRight(string(data), "\x00")
	if name == requested {
		return true
	}
	stamp, ok := strings.CutPrefix(name, requested+",")
	if !ok {
		return false
	}
	if stamp == "" {
		return true
	}
	_, err := time.Parse("01/02/2006 15:04", stamp)
	return err == nil
}

// x11vnc doesn't promise an Abort acknowledgement. Discard all subsequent
// file replies, while the RFB loop continues to deliver frames and input.
func (c *Client) abort(err error) error {
	c.stop(err)
	if c.life.Err() == nil {
		_ = c.send(Message{Kind: Abort})
	}
	return c.failure
}

func (c *Client) rejectHeader(ctx context.Context, err error) error {
	if !c.ultra {
		return c.abort(err)
	}
	// WinVNC has opened the source and is waiting for our header.
	// Abort at this point would be treated as a permission request.
	if e := c.write(context.WithoutCancel(ctx), Message{Kind: Header, Size: Failure}); e != nil {
		return e
	}
	return err
}

// Download checks a reviewed size, when supplied, before acknowledging the
// header. A plain directory listing is only a progress estimate.
func (c *Client) Download(ctx context.Context, remote, local string, expectedSize *int64, progress Progress) error {
	if !c.allowed {
		return ErrDisabled
	}
	if c.ultra {
		// WinVNC interprets bracketed names as directory archives and
		// deletes files with its archive prefix after sending them.
		base := path.Base(remote)
		if strings.HasPrefix(base, "!UVNCDIR-") || strings.HasPrefix(base, "[ ") && strings.Contains(base, " ]") {
			return errors.New("UltraVNC 将此名称视为临时目录压缩包，已阻止下载")
		}
	}
	name, err := c.wirePath(remote)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(local); err == nil {
		return ErrExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(local), ".FerryVNC-*.part")
	if err != nil {
		return err
	}
	temp := f.Name()
	keep := false
	defer func() {
		if !keep {
			os.Remove(temp)
		}
	}()

	err = c.receive(ctx, name, f, expectedSize, progress)
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Link, unlike Rename, fails even when another writer wins after Lstat.
	if err = os.Link(temp, local); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrExists
		}
		keep = true
		return fmt.Errorf("无法安全保存，请手动取回 %s：%w", temp, err)
	}
	return nil
}

func (c *Client) receive(ctx context.Context, name string, dst io.Writer, expectedSize *int64, progress Progress) error {
	if err := c.write(ctx, Message{Kind: Request, Size: compressedFlag, Data: []byte(name)}); err != nil {
		return err
	}
	header, err := c.reply(ctx, Header)
	if err != nil {
		return c.abort(err)
	}
	if header.oversized {
		return c.rejectHeader(ctx, errors.New("远端文件超过 4,294,967,294 字节，已中止下载"))
	}
	if header.Size == Failure {
		return errors.New("下载被拒，请检查远端文件和读取权限")
	}
	if !matchesHeader(header.Data, name) {
		return c.stop(c.rejectHeader(ctx, fmt.Errorf("下载文件名不符 %q", header.Data)))
	}
	if expectedSize != nil && int64(header.Size) != *expectedSize {
		return c.rejectHeader(ctx, ErrRemoteChanged)
	}
	c.receiving.Store(&ctx)
	defer c.receiving.Store(nil)
	if err := c.write(ctx, Message{Kind: Header, Size: header.Size}); err != nil {
		return c.abort(err)
	}
	var decoder blockDecoder
	defer decoder.close()
	var done int64
	total := int64(header.Size)
	if progress != nil {
		progress(0, total)
	}
	for {
		if err := ctx.Err(); err != nil {
			return c.abort(err)
		}
		m, err := c.next(ctx)
		if err != nil {
			return c.abort(err)
		}
		switch m.Kind {
		case End:
			if done != total {
				return fmt.Errorf("下载不完整，收到 %d / %d 字节", done, total)
			}
			return nil
		case Abort:
			return errors.New("服务器中止下载")
		case Block:
			data, err := decoder.decode(m)
			if err != nil {
				return c.abort(err)
			}
			if done+int64(len(data)) > total {
				return c.abort(errors.New("下载超出声明长度"))
			}
			if m.Size == compressedFlag {
				c.receivedCompressed = true
			}
			n, err := dst.Write(data)
			if err != nil {
				return c.abort(err)
			}
			if n != len(data) {
				return c.abort(io.ErrShortWrite)
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		default:
			return c.abort(fmt.Errorf("下载期间收到意外消息 %d", m.Kind))
		}
	}
}
