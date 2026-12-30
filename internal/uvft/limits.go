package uvft

import (
	"context"
	"sync"
	"time"
)

// Limits is shared by the two file channels of one desktop session.
// Only file block payloads count, after compression. The zero value is
// unlimited. Negotiation, directory listings and input never spend credit.
type Limits struct {
	upload, download pace
}

// Set changes the limits in KiB/s, including transfers already in progress.
func (l *Limits) Set(upload, download int) {
	l.upload.set(upload)
	l.download.set(download)
}

type pace struct {
	mu      sync.Mutex
	rate    int
	next    time.Time
	changed chan struct{}
}

func (p *pace) set(rate int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rate == rate {
		return
	}
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
	p.rate, p.next = rate, time.Time{}
	if rate > 0 {
		p.changed = make(chan struct{})
	}
}

// There is one producer per direction. Keep the scheduled time across
// blocks to absorb timer jitter. Do not bank bandwidth over idle periods.
// A rate change wakes the producer even at 1 KiB/s.
func (p *pace) wait(ctx context.Context, c *Client, n int) error {
	for {
		p.mu.Lock()
		rate, next, changed := p.rate, p.next, p.changed
		p.mu.Unlock()
		if rate <= 0 {
			return nil
		}
		cost := time.Duration(n) * time.Second / 1024 / time.Duration(rate)
		now := time.Now()
		if next.IsZero() || now.Sub(next) > 5*time.Millisecond {
			next = now
		}
		next = next.Add(cost)
		if delay := next.Sub(now); delay > 0 {
			select {
			case <-time.After(delay):
			case <-changed:
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-c.life.Done():
				return context.Cause(c.life)
			case <-c.stopped:
				return c.failure
			}
		}

		// Publish only elapsed time. Canceling a separate download must
		// not reserve future bandwidth on the fallback desktop channel.
		p.mu.Lock()
		if p.changed == changed {
			p.next = next
		}
		p.mu.Unlock()
		return nil
	}
}
