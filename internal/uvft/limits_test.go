package uvft

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestTransferLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx := t.Context()
		limits := new(Limits)
		limits.Set(8, 4)
		up := NewClient(ctx, nil, limits, func() error { return nil })
		down := NewClient(ctx, nil, limits, nil)
		up.send = func(Message) error { return nil }
		block := Message{Kind: Block, Data: make([]byte, BlockSize)}
		if err := up.write(ctx, Message{Kind: Offer, Data: []byte("path")}); err != nil || time.Since(start) != 0 {
			t.Fatal("metadata throttled", err)
		}
		if err := up.write(ctx, block); err != nil || time.Since(start) != time.Second {
			t.Fatal("upload", err, time.Since(start))
		}
		// The same limits apply to both the separate and desktop readers.
		for _, c := range []*Client{down, up} {
			before := time.Now()
			c.send = func(m Message) error {
				switch m.Kind {
				case Request:
					c.Deliver(Message{Kind: Header, Size: 2 * BlockSize, Data: []byte("test")})
				case Header:
					go func() {
						c.Deliver(block)
						c.Deliver(block)
						c.Deliver(Message{Kind: End})
					}()
				}
				return nil
			}
			var dst bytes.Buffer
			if err := c.receive(ctx, "test", &dst, nil, nil); err != nil || dst.Len() != 2*BlockSize || time.Since(before) != 4*time.Second {
				t.Fatal(err, dst.Len(), time.Since(before))
			}
			// No lingering wait for an unexpected message outside a transfer.
			c.Deliver(block)
			if time.Since(before) != 4*time.Second || c.Disabled() {
				t.Fatal("stale download limiter")
			}
		}
	})
}

func TestLiveTransferLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent int
		c := mockClient(t, func(Message) error { sent++; return nil })
		block := Message{Kind: Block, Data: make([]byte, BlockSize)}
		c.limits.Set(1, 0)
		result := make(chan error, 1)
		start := time.Now()
		go func() { result <- c.write(t.Context(), block) }()
		synctest.Wait()
		time.Sleep(100 * time.Millisecond)
		c.limits.Set(1, 16) // changing the other direction must not send the block
		synctest.Wait()
		if sent != 0 {
			t.Fatal("premature send")
		}
		c.limits.Set(0, 16)
		if err := <-result; err != nil || sent != 1 || time.Since(start) != 100*time.Millisecond {
			t.Fatal("removing a limit must wake a pending write", err)
		}
		c.limits.Set(1, 16)
		ctx, cancel := context.WithCancel(t.Context())
		go func() { result <- c.write(ctx, block) }()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) || sent != 1 || time.Since(start) != 100*time.Millisecond {
			t.Fatal("canceled write", err)
		}
	})
}

func TestLimitCountsCompressedPayload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var encoder blockEncoder
		block := encoder.encode(make([]byte, BlockSize))
		if block.Size != compressedFlag {
			t.Fatal("test data was not compressed")
		}
		c := mockClient(t, func(Message) error { return nil })
		c.limits.Set(1, 1)
		ctx := t.Context()
		c.receiving.Store(&ctx)
		start := time.Now()
		if err := c.write(ctx, block); err != nil {
			t.Fatal(err)
		}
		c.Deliver(block)
		cost := time.Duration(len(block.Data)) * time.Second / 1024
		if d := time.Since(start); d != cost*2 {
			t.Fatalf("charged %s for two %d-byte blocks", d, len(block.Data))
		}
	})
}

func TestLimitedReaderWakes(t *testing.T) {
	for _, stop := range []string{"cancel", "disconnect", "channel", "unlimit"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				life, closeConn := context.WithCancel(t.Context())
				defer closeConn()
				c := NewClient(life, nil, new(Limits), func() error { return nil })
				c.limits.Set(0, 1)
				c.receiving.Store(&ctx)
				before := time.Now()
				go c.Deliver(Message{Kind: Block, Data: make([]byte, BlockSize)})
				synctest.Wait()
				if len(c.inbox) != 0 {
					t.Fatal("read too early")
				}
				switch stop {
				case "cancel":
					cancel()
				case "disconnect":
					closeConn()
				case "channel":
					c.stop(ErrDisabled)
				case "unlimit":
					c.limits.Set(0, 0)
				}
				synctest.Wait()
				if time.Since(before) != 0 || (stop == "unlimit") != (len(c.inbox) == 1) || (stop == "unlimit") == c.Disabled() {
					t.Fatal("reader did not wake immediately")
				}
			})
		})
	}
}

func TestCanceledLimitDoesNotDelayFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := new(Limits)
		limits.Set(0, 1)
		aux := NewClient(t.Context(), nil, limits, nil)
		desktop := NewClient(t.Context(), nil, limits, func() error { return nil })
		ctx, cancel := context.WithCancel(t.Context())
		aux.receiving.Store(&ctx)
		go aux.Deliver(Message{Kind: Block, Data: make([]byte, BlockSize)})
		synctest.Wait()
		time.Sleep(100 * time.Millisecond)
		cancel()
		synctest.Wait()
		start := time.Now()
		live := t.Context()
		desktop.receiving.Store(&live)
		desktop.Deliver(Message{Kind: Block, Data: make([]byte, 1024)})
		if d := time.Since(start); d != time.Second {
			t.Fatalf("desktop inherited a canceled wait: got %v, want 1s", d)
		}
	})
}
