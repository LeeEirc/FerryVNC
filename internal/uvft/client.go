package uvft

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

var ErrDisabled = errors.New("当前文件传输通道已停用")
var ErrAccessDenied = errors.New("服务器拒绝文件访问")

const maxDirectoryEntries = 100_000

// Client is used by one operation at a time. Deliver is called only by the
// session's RFB reader. Once the reply boundary is lost we never reuse inbox.
type Client struct {
	life               context.Context
	send               func(Message) error
	inbox              chan Message
	shared             bool
	limits             *Limits
	receiving          atomic.Pointer[context.Context] // only while awaiting download blocks
	ultra              bool                            // WinVNC Type 17 uses a different dialect from x11vnc
	unicodeDir         atomic.Bool                     // published after a complete Unicode directory listing
	stall              <-chan time.Time                // reader only
	stopOnce           sync.Once
	stopped            chan struct{}
	timeout            time.Duration
	allowed            bool
	failure            error
	peerZlib           func() bool
	receivedCompressed bool
}

// beforeBlock gives interactive traffic priority between upload packets.
func NewClient(life context.Context, c *rfb.Conn, limits *Limits, beforeBlock func() error) *Client {
	// Writes are synchronous and there is only one file worker.
	buf := make([]byte, 0, 12+BlockSize)
	send := func(m Message) error {
		if m.Kind == Block && beforeBlock != nil {
			if err := beforeBlock(); err != nil {
				return err
			}
		}
		return m.send(c, buf)
	}
	// Buffer only the message descriptors up front. A shared stream needs
	// room for a disk stall, while an auxiliary reader can wait for disk.
	depth := 16
	if beforeBlock != nil {
		depth = 1024 // 8 MiB of raw blocks, at most 9 MiB on the wire
	}
	return &Client{life: life, send: send, limits: limits, shared: beforeBlock != nil, inbox: make(chan Message, depth), stopped: make(chan struct{}), timeout: 30 * time.Second,
		ultra:    c != nil && c.Negotiated().UltraVNC && c.AdvertisedMinor() != 6,
		peerZlib: func() bool { return c != nil && c.ZlibEncodingSeen() }}
}

// Deliver reports when the desktop reader has had to retire file transfer.
// Never discard a block and continue the same transfer.
func (c *Client) Deliver(m Message) bool {
	if c.Disabled() {
		return false
	}
	// Pace the reader, before the disk backlog. Sleeping in the file worker
	// would fill the inbox and trip the shared-channel disk stall watchdog.
	if m.Kind == Block {
		if ctx := c.receiving.Load(); ctx != nil {
			if err := c.limits.download.wait(*ctx, c, len(m.Data)); err != nil {
				c.stop(err)
				return true
			}
		}
	}
	var limit <-chan time.Time
	if c.shared {
		// One grace period per backlog, not per packet. A disk that drains
		// a single block every 90 ms must not stall the reader indefinitely.
		if len(c.inbox) < cap(c.inbox)/2 {
			c.stall = nil
		} else if len(c.inbox) == cap(c.inbox) {
			if c.stall == nil {
				c.stall = time.After(100 * time.Millisecond)
			}
			limit = c.stall
		}
	}
	select {
	case c.inbox <- m:
	case <-c.stopped:
	case <-c.life.Done():
	case <-limit:
		c.stop(errors.New("文件接收积压，已停止传输以保持桌面响应"))
		return true
	}
	return false
}

func (c *Client) Disabled() bool {
	select {
	case <-c.stopped:
		return true
	case <-c.life.Done():
		return true
	default:
		return false
	}
}

func (c *Client) stop(err error) error {
	c.stopOnce.Do(func() {
		c.failure = fmt.Errorf("%w（%w）", ErrDisabled, err)
		close(c.stopped)
		// The session may remain open long after a failed download.
		for {
			select {
			case <-c.inbox:
			default:
				return
			}
		}
	})
	return c.failure
}

func (c *Client) write(ctx context.Context, m Message) error {
	if m.Kind == Block {
		if err := c.limits.upload.wait(ctx, c, len(m.Data)); err != nil {
			return err
		}
	}
	select {
	case <-c.stopped:
		return c.failure
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := context.Cause(c.life); err != nil {
		return c.stop(err)
	}
	if err := c.send(m); err != nil {
		return c.stop(err)
	}
	return nil
}

func (c *Client) next(ctx context.Context) (Message, error) {
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return Message{}, c.stop(ctx.Err())
	case <-c.life.Done():
		return Message{}, c.stop(context.Cause(c.life))
	case <-c.stopped:
		return Message{}, c.failure
	case <-timer.C:
		return Message{}, c.stop(context.DeadlineExceeded)
	case m := <-c.inbox:
		return m, nil
	}
}

func (c *Client) reply(ctx context.Context, kind byte) (Message, error) {
	m, err := c.next(ctx)
	if err == nil && m.Kind != kind {
		err = c.stop(fmt.Errorf("等待消息 %d，收到 %d", kind, m.Kind))
	}
	return m, err
}

// Allowed reports whether Open succeeded. Like Open, it requires the file slot.
func (c *Client) Allowed() bool { return c.allowed && !c.Disabled() }

// Open probes the server once per connection.
func (c *Client) Open(ctx context.Context) error {
	if c.allowed {
		return nil
	}
	if err := c.write(ctx, Message{Kind: Abort, Param: 3}); err != nil {
		return err
	}
	m, err := c.reply(ctx, Access)
	if err != nil {
		return err
	}
	if m.Size != 1 {
		return c.stop(ErrAccessDenied)
	}
	c.allowed = true
	return nil
}

// List includes names unsupported by file commands. Use CheckName before
// presenting an entry as selectable, and CheckPath before transferring it.
func (c *Client) List(ctx context.Context, dir string) ([]Entry, error) {
	if !c.allowed {
		return nil, ErrDisabled
	}
	name, err := c.wirePath(dir)
	if err != nil {
		return nil, err
	}
	// WinVNC appends '*' directly to this path and echoes it verbatim.
	if c.ultra && !strings.HasSuffix(name, `\`) {
		name += `\`
	}
	if err = c.write(ctx, Message{Kind: DirectoryRequest, Param: 1, unicodeDir: c.ultra, Data: []byte(name)}); err != nil {
		return nil, err
	}
	echo, err := c.reply(ctx, DirectoryEntry)
	if err != nil {
		return nil, err
	}
	if len(echo.Data) == 0 {
		return nil, errors.New("无法列出目录，请检查路径和权限")
	}
	if strings.TrimRight(string(echo.Data), "\x00") != name {
		return nil, c.stop(fmt.Errorf("目录应答不匹配 %q", echo.Data))
	}
	// Older servers ignore the flag. Never silently mix the two encodings
	// after a path or selected item has been checked against a Unicode list.
	if echo.unicodeDir && echo.Param != 1 || c.unicodeDir.Load() && !echo.unicodeDir {
		return nil, c.stop(errors.New("UltraVNC 目录编码已改变"))
	}
	var entries []Entry
	for {
		m, err := c.reply(ctx, DirectoryEntry)
		if err != nil {
			return nil, err
		}
		if len(m.Data) == 0 {
			if c.ultra && (m.Param != 0 || m.unicodeDir) {
				return nil, errors.New("远端目录读取不完整")
			}
			break
		}
		if m.unicodeDir != echo.unicodeDir || m.unicodeDir && m.Param != 1 && m.Param != 2 {
			return nil, c.drainDirectory(ctx, errors.New("UltraVNC 目录项编码不一致"))
		}
		e, err := directoryEntry(m.Data, c.ultra, m.unicodeDir)
		if err != nil {
			return nil, c.drainDirectory(ctx, err)
		}
		if e.Name == "" {
			continue
		}
		if len(entries) == maxDirectoryEntries {
			err := fmt.Errorf("目录 %s 超过 %d 项，请直接输入其他目录的路径", dir, maxDirectoryEntries)
			return nil, c.drainDirectory(ctx, err)
		}
		entries = append(entries, e)
	}
	if echo.unicodeDir {
		c.unicodeDir.Store(true)
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return entries, nil
}

// A partial listing cannot be used for collision or emptiness checks.
// Discard the rest up to the terminator, with one timeout for the whole
// drain. Only a complete response lets the next operation reuse the channel.
func (c *Client) drainDirectory(ctx context.Context, cause error) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	for {
		m, err := c.reply(ctx, DirectoryEntry)
		if err != nil {
			return err
		}
		if len(m.Data) == 0 {
			return cause
		}
	}
}
