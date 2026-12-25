package rfb

import (
	"context"
	"sync"
)

const maxClipboardReplies = 32

type clipboardReply struct {
	flags uint32
	text  string // snapshot for Provide only
	count uint64
}

type clipboardQueue struct {
	mu           sync.Mutex
	changed      *sync.Cond
	pending      []clipboardReply
	pendingBytes int
	closed       bool
}

// ClipboardWriter enables asynchronous replies. Call once before Receive and
// run the returned worker for the life of the connection.
func (c *Conn) ClipboardWriter(ctx context.Context, onError func(error)) func() {
	q := &clipboardQueue{}
	q.changed = sync.NewCond(&q.mu)
	c.clip.replies = q
	stop := context.AfterFunc(ctx, q.close)
	return func() {
		defer stop()
		defer q.close()
		for ctx.Err() == nil {
			q.mu.Lock()
			for len(q.pending) == 0 && !q.closed {
				q.changed.Wait()
			}
			if q.closed {
				q.mu.Unlock()
				return
			}
			reply := q.pending[0]
			q.mu.Unlock()

			// Keep the head in the queue while sending. New copies can join
			// this run even during compression or a stalled network write.
			msg, err := reply.encode()
			if err != nil {
				onError(err)
				return
			}
			for ctx.Err() == nil {
				if err := c.send(msg); err != nil {
					onError(err)
					return
				}
				if q.sent() {
					break
				}
			}
		}
	}
}

// sent reports whether the last copy of the head has been written.
func (q *clipboardQueue) sent() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return true
	}
	q.pending[0].count--
	if q.pending[0].count != 0 {
		return false
	}
	q.pendingBytes -= len(q.pending[0].text)
	q.pending[0] = clipboardReply{}
	q.pending = q.pending[1:]
	q.changed.Signal()
	return true
}

func (q *clipboardQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.pending = nil
	q.pendingBytes = 0
	q.changed.Broadcast()
	q.mu.Unlock()
}

func (c *Conn) replyClipboard(flags uint32, text string) error {
	reply := clipboardReply{flags: flags, text: text, count: 1}
	q := c.clip.replies
	if q == nil {
		msg, err := reply.encode()
		if err != nil {
			return err
		}
		return c.send(msg)
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	for !q.closed {
		// Only adjacent, identical replies share a snapshot. Preserve every
		// response and its position relative to Peek and capability changes.
		if n := len(q.pending); n != 0 {
			last := &q.pending[n-1]
			if last.flags == flags && last.text == text {
				last.count++
				return nil
			}
		}
		if len(q.pending) < maxClipboardReplies && q.pendingBytes+len(text) <= 2*maxText {
			q.pending = append(q.pending, reply)
			q.pendingBytes += len(text)
			q.changed.Signal()
			return nil
		}
		// Only distinct replies can exhaust the budget. Wait without holding
		// the clipboard or socket lock, and wake on cancellation or failure.
		q.changed.Wait()
	}
	return context.Canceled
}
