package uvft

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

var ErrUnconfirmed = errors.New("结果待确认，请重连后刷新目录，不要直接重传")
var ErrLocalChanged = errors.New("本机源文件类型或大小已改变，请重新选择")

func (c *Client) Mkdir(ctx context.Context, dir, child string) error {
	if !c.allowed {
		return ErrDisabled
	}
	if err := CheckNewName(child); err != nil {
		return err
	}
	if _, err := wirePath(dir); err != nil {
		return err
	}
	name, err := c.wirePath(path.Join(dir, child))
	if err != nil {
		return err
	}
	return c.command(ctx, 1, 4, name)
}

func (c *Client) command(ctx context.Context, action, reply byte, payload string) error {
	if err := c.write(ctx, Message{Kind: Command, Param: action, Data: []byte(payload)}); err != nil {
		return err
	}
	m, err := c.reply(ctx, CommandReturn)
	if err != nil {
		return err
	}
	if m.Param != reply || strings.TrimRight(string(m.Data), "\x00") != payload {
		return c.stop(fmt.Errorf("命令回执不符 %d %q", m.Param, m.Data))
	}
	if m.Size != 0 {
		if action == 4 {
			return errors.New("远端删除失败，请检查写权限和目录是否为空")
		}
		return errors.New("远端操作失败，请检查目录权限和重名文件")
	}
	return nil
}

func (c *Client) lookup(entries []Entry, name string) *Entry {
	for i := range entries {
		if entries[i].Name == name || c.ultra && strings.EqualFold(entries[i].Name, name) {
			return &entries[i]
		}
	}
	return nil
}

// PendingUpload identifies an offer until it is rejected or the rename succeeds.
type PendingUpload struct {
	Remote, Temporary string
}

// UploadHooks run on the transfer worker. Commit atomically closes the
// cancellation window before the rename is written.
type UploadHooks struct {
	// ExpectedSize pins a single user-selected file, including an empty
	// file. Folder scans supply estimates and leave this nil.
	ExpectedSize *int64
	Progress     Progress
	Offered      func(PendingUpload)
	Rejected     func() // The server explicitly refused the latest offer.
	Confirm      func()
	Commit       func(tempPath string) bool
	Committed    func()
}

type UploadFile struct {
	pending              PendingUpload
	local, dest, offered string
	size                 int64
}

// PrepareUpload checks both wire paths before a folder starts creating entries.
func PrepareUpload(local, remote string, size int64) (UploadFile, error) {
	dest, err := wirePath(remote)
	if err != nil {
		return UploadFile{}, err
	}
	if strings.HasPrefix(path.Base(remote), ".") || remote == "/" {
		return UploadFile{}, errors.New("不支持上传点文件或目录")
	}
	temp := path.Join(path.Dir(remote), "FerryVNC-"+rand.Text()+".part")
	offered, err := wirePath(temp)
	if err != nil {
		return UploadFile{}, fmt.Errorf("临时文件路径：%w", err)
	}
	return UploadFile{pending: PendingUpload{remote, temp}, local: local, dest: dest, offered: offered, size: size}, nil
}

func (c *Client) Upload(ctx context.Context, local, remote string, h UploadHooks) error {
	file, err := PrepareUpload(local, remote, 0)
	if err != nil {
		return err
	}
	return c.UploadBatch(ctx, []UploadFile{file}, h)
}

// A confirmation reads the entire directory. Keep small batches for recovery
// but bound re-listing to 32 passes even for a 100,000-item directory.
func uploadBatchSize(n int) int {
	const maxPasses = 32
	return max(512, (n+maxPasses-1)/maxPasses)
}

// UploadBatch checks all siblings once, then verifies each group together.
// As for a single file, x11vnc rename requires an exclusive destination:
// the protocol offers no atomic rename-if-absent command.
func (c *Client) UploadBatch(ctx context.Context, files []UploadFile, h UploadHooks) error {
	if len(files) == 0 {
		return nil
	}
	dir := path.Dir(files[0].pending.Remote)
	// WinVNC strips the first instance of its temporary prefix from the
	// entire path on completion. Reject ambiguous parent directories.
	const partialPrefix = "!UVNCPFT-"
	if c.ultra && strings.Contains(dir, partialPrefix) {
		return errors.New("UltraVNC 无法安全上传到包含 !UVNCPFT- 的目录")
	}
	entries, err := c.List(ctx, dir)
	if err != nil {
		return err
	}
	index := c.uploadIndex(entries)
	var done, total int64
	for _, file := range files {
		if path.Dir(file.pending.Remote) != dir {
			return errors.New("同批上传须在同一目录")
		}
		names := []string{path.Base(file.pending.Remote), path.Base(file.pending.Temporary)}
		if c.ultra {
			if err := c.checkUltraPath(file.pending.Remote); err != nil {
				return err
			}
			// WinVNC adds a second temporary prefix before receiving data.
			// Never start a delta transfer against an existing partial file.
			names = append(names, partialPrefix+names[1])
		}
		for _, name := range names {
			key := c.uploadKey(name)
			if _, exists := index[key]; exists {
				return fmt.Errorf("%s：%w", file.pending.Remote, ErrExists)
			}
			index[key] = Entry{} // reserve against collisions within this batch
		}
		total += file.size
	}
	// Confirmation must still be able to list the whole directory. A
	// temporary file is renamed in place, so each upload adds one entry.
	if len(files) > maxDirectoryEntries-len(entries) {
		return fmt.Errorf("上传后目录 %s 将超过 %d 项，请选择其他目录", dir, maxDirectoryEntries)
	}

	if progress := h.Progress; progress != nil {
		h.Progress = func(n, size int64) { progress(done+n, total+size) }
	}
	var buf uploadBuffer
	for batch := range slices.Chunk(files, uploadBatchSize(len(files))) {
		for i := range batch {
			file := &batch[i]
			total -= file.size
			if err := c.offer(ctx, file, &buf, h); err != nil {
				return err
			}
			done += file.size
			total += file.size
		}
		if err := c.confirmUploads(ctx, dir, batch, h); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) uploadKey(name string) string {
	if c.ultra {
		return strings.ToUpper(name)
	}
	return name
}

func (c *Client) uploadIndex(entries []Entry) map[string]Entry {
	index := make(map[string]Entry, len(entries))
	for _, e := range entries {
		index[c.uploadKey(e.Name)] = e
	}
	return index
}

func (f UploadFile) failed(err error) error {
	return fmt.Errorf("%w（目标 %s，可能残留临时文件 %s）", err, f.pending.Remote, f.pending.Temporary)
}

func (c *Client) confirmUploads(ctx context.Context, dir string, files []UploadFile, h UploadHooks) error {
	if h.Confirm != nil {
		h.Confirm()
	}
	entries, err := c.List(ctx, dir)
	if err != nil {
		return files[0].failed(err)
	}
	index := c.uploadIndex(entries)
	for _, file := range files {
		tmp := path.Base(file.pending.Temporary)
		part, exists := index[c.uploadKey(tmp)]
		if !exists || part.Name != tmp || part.Dir || part.Size != file.size {
			return file.failed(errors.New("远端临时文件不存在或长度不符"))
		}
		if _, exists := index[c.uploadKey(path.Base(file.pending.Remote))]; exists {
			return file.failed(ErrExists)
		}
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return file.failed(err)
		}
		if h.Commit != nil && !h.Commit(file.pending.Temporary) {
			return file.failed(context.Canceled)
		}
		// Never retransmit an ambiguous rename. The session context and
		// independent reply timeout still apply while waiting for the reply.
		if err := c.edit(context.WithoutCancel(ctx), 5, 8, file.offered+"*"+file.dest); err != nil {
			return file.failed(err)
		}
		if h.Committed != nil {
			h.Committed()
		}
	}
	return nil
}

// Reuse both the 8 KiB block and the zlib writer across sibling files.
type uploadBuffer struct {
	block   [BlockSize]byte
	encoder blockEncoder
}

func (c *Client) offer(ctx context.Context, file *UploadFile, buf *uploadBuffer, h UploadHooks) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(file.local)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("仅支持普通文件")
	}
	f, err := os.Open(file.local)
	if err != nil {
		return err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	// Listing the destination may have taken a long time. Validate the
	// actual open file before offering a temporary name to the server.
	if h.ExpectedSize != nil && stat.Size() != *h.ExpectedSize {
		return ErrLocalChanged
	}
	file.size = stat.Size()
	if !stat.Mode().IsRegular() || !os.SameFile(info, stat) || file.size < 0 || file.size > MaxSize {
		return errors.New("源文件已改变或超过 4,294,967,294 字节")
	}
	if h.Offered != nil {
		h.Offered(file.pending)
	}
	if err = c.write(ctx, Message{Kind: Offer, Size: uint32(file.size), Data: []byte(file.offered + ",")}); err != nil {
		return file.failed(err)
	}
	m, err := c.reply(ctx, Accept)
	if err != nil {
		return file.failed(c.abort(err))
	}
	if m.Size != 0 {
		if h.Rejected != nil {
			h.Rejected()
		}
		return fmt.Errorf("服务器拒绝上传，请检查写权限（目标 %s）", file.pending.Remote)
	}
	if err = c.stream(ctx, f, stat, buf, h.Progress); err != nil {
		return file.failed(c.abort(err))
	}
	return nil
}

func (c *Client) stream(ctx context.Context, f *os.File, source os.FileInfo, buf *uploadBuffer, progress Progress) error {
	size := source.Size()
	// A LibVNCServer built without zlib writes a compressed upload block as
	// received. Never send such a block until this session proves zlib support.
	compress := c.receivedCompressed || (c.peerZlib != nil && c.peerZlib())
	if progress != nil {
		progress(0, size)
	}
	for done := int64(0); done < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case m := <-c.inbox:
			return fmt.Errorf("上传被中断，消息 %d", m.Kind)
		default:
		}
		n, err := io.ReadFull(f, buf.block[:min(int64(len(buf.block)), size-done)])
		if err != nil {
			return fmt.Errorf("源文件读取失败：%w", err)
		}
		m := Message{Kind: Block, Data: buf.block[:n]}
		if compress {
			m = buf.encoder.encode(buf.block[:n])
		}
		if err = c.write(ctx, m); err != nil {
			return err
		}
		done += int64(n)
		// A continuously readable socket can starve x11vnc's X event loop.
		// Leave a small gap every 128 KiB for input and framebuffer updates.
		if done < size && done%(128<<10) == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-c.life.Done():
				return context.Cause(c.life)
			case <-time.After(4 * time.Millisecond):
			}
		}
		if progress != nil {
			progress(done, size)
		}
	}
	// Check the path as well as the open file's original metadata. Editors
	// can overwrite in place or replace the file with another of equal size.
	current, err := os.Lstat(f.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(source, current) || current.Size() != size || !current.ModTime().Equal(source.ModTime()) {
		return errors.New("上传期间源文件已改变，已中止上传")
	}
	return c.write(ctx, Message{Kind: End})
}
