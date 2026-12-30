package rfb

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/apple/control"
	"github.com/LeeEirc/FerryVNC/internal/apple/media"
	"github.com/LeeEirc/FerryVNC/internal/apple/picture"
	"github.com/LeeEirc/FerryVNC/internal/apple/sound"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/pion/rtp"
)

var errAppleUnavailable = errors.New("rfb: Apple media unavailable")

func (n Negotiation) AppleHighPerformance() bool {
	return n.Minor == 889 && n.SecurityType == secAppleSRP
}

// Never send UDP outside a configured tunnel or use the Apple extension
// instead of a required certificate check. Some UltraVNC peers also send 3.889.
func (h *handshake) canUseApple() bool {
	cfg := h.cfg
	return !h.standard && h.host != "" && h.major == 3 && h.minor == 889 && h.retry.method == 0 &&
		!cfg.tlsOnly() && !cfg.KasmVNC && cfg.Dial == nil && cfg.Match == nil &&
		(cfg.Auth == AuthAuto || cfg.Auth == AuthApple) && h264.HEVCAvailable()
}

type appleDesktop struct {
	control *control.Client
	media   *media.Receiver
	stop    context.CancelFunc
	workers sync.WaitGroup
	ready   chan struct{}
	failed  chan error
	packets atomic.Uint64
}

func (c *Conn) AppleAudioPackets() uint64 {
	if c.apple == nil {
		return 0
	}
	return c.apple.packets.Load()
}

func (h *handshake) openApple() (*Conn, error) {
	const timeout = 5 * time.Second
	if err := h.limitHandshake(timeout); err != nil {
		return nil, err
	}
	h.cfg.progress("正在协商 Mac 高性能屏幕共享…")
	h.diag.Stage = "Apple 高性能认证"
	h.negotiated.Minor = 889
	var selected bool
	credentials := func() (string, string, error) {
		h.negotiated.SecurityType = secAppleSRP
		user, err := h.username()
		if err != nil {
			return "", "", err
		}
		h.appleUser = user
		password, err := h.password()
		if err == nil {
			selected = true
			err = h.limitHandshake(timeout)
		}
		return user, password, err
	}
	client, err := control.Open(h.conn, credentials, 0, 0, h.cfg.ViewOnly)
	if err != nil {
		var network net.Error
		switch {
		case h.negotiated.SecurityType != 0 && !selected:
			// User interaction (including a timeout) never requests a fallback.
			return nil, err
		case errors.Is(err, control.ErrAuth):
			return nil, ErrAuth
		case errors.As(err, &network) && network.Timeout() && h.ctx.Err() == nil:
			return nil, errAppleUnavailable
		case errors.Is(err, control.ErrUnsupported), h.negotiated.SecurityType == 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)):
			return nil, errAppleUnavailable
		default:
			return nil, err
		}
	}
	if err := h.limitHandshake(timeout); err != nil {
		return nil, err
	}
	h.diag.Stage = "Apple 音视频协商"
	h.cfg.progress("正在等待 HEVC 首帧…")
	receiver, err := media.New(h.conn, client.Width, client.Height, sound.Available())
	if err != nil {
		return nil, errAppleUnavailable
	}
	life, stop := context.WithCancel(context.Background())
	a := &appleDesktop{control: client, media: receiver, stop: stop, ready: make(chan struct{}, 1), failed: make(chan error, 2)}
	c := &Conn{nc: h.conn, apple: a, traffic: h.cfg.Traffic, negotiated: h.negotiated, name: client.Name}
	c.video.stats.Requested = EncodingQuality{Compression: 6, JPEG: -1}
	client.OnResize = func(w, h int) error {
		offer, err := receiver.Resize(w, h)
		if err != nil || len(offer) == 0 {
			return err
		}
		return c.send(offer)
	}
	a.workers.Go(func() { a.failed <- a.readControl(c) })
	a.workers.Go(func() { a.failed <- a.play(life, c) })
	// Keep the original dial deadline and allow time for a standard redial.
	// A positive answer alone does not establish a working UDP media path.
	fallbackOffer := time.NewTimer(time.Second)
	defer fallbackOffer.Stop()
	first := time.NewTimer(timeout)
	defer first.Stop()
	for err == nil {
		select {
		case <-h.ctx.Done():
			err = context.Cause(h.ctx)
		case <-a.ready:
			a.signal()
			h.diag.Stage = "已连接"
			return c, nil
		case err = <-a.failed:
		case <-first.C:
			err = errAppleUnavailable
		case <-fallbackOffer.C:
			var offer []byte
			offer, err = receiver.Offer()
			if err == nil && len(offer) > 0 {
				err = c.send(offer)
			}
		}
	}
	c.Close()
	if h.ctx.Err() != nil {
		return nil, context.Cause(h.ctx)
	}
	// Close joined both workers. An integrity error racing the startup
	// timeout must take precedence over the availability fallback.
	close(a.failed)
	for other := range a.failed {
		if errors.Is(other, control.ErrAuth) {
			return nil, ErrAuth
		}
	}
	if receiver.AuthFailed() || errors.Is(err, control.ErrAuth) {
		return nil, ErrAuth
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %w", errAppleUnavailable, err)
}

func (a *appleDesktop) close() {
	a.stop()
	a.media.Close()
	a.workers.Wait()
}

func (a *appleDesktop) readControl(c *Conn) error {
	for {
		msg, err := a.control.ReadMedia()
		if err != nil {
			return err
		}
		reply, err := a.media.Handle(msg)
		if err != nil {
			return err
		}
		if len(reply) > 0 {
			if err := c.send(reply); err != nil {
				return err
			}
		}
	}
}

func (a *appleDesktop) signal() {
	select {
	case a.ready <- struct{}{}:
	default:
	}
}

func (a *appleDesktop) receive(c *Conn) (Event, error) {
	select {
	case err := <-a.failed:
		return nil, err
	case <-a.ready:
		w, h := c.Size()
		return UpdateEvent{Rects: []image.Rectangle{image.Rect(0, 0, w, h)}}, nil
	}
}

func (a *appleDesktop) play(ctx context.Context, c *Conn) error {
	var dec *picture.Decoder
	var player *sound.Player
	var format media.VideoFormat
	var videoBytes uint64
	var badFrames int
	defer func() {
		if dec != nil {
			dec.Close()
		}
		player.Close()
	}()
	// Run serializes callbacks per media type. Audio has its own bounded
	// output queue, and a missing output device must not stop the video.
	return a.media.Run(ctx, func(pkt *rtp.Packet, audio bool) error {
		if c.traffic != nil {
			c.traffic.received.Add(uint64(pkt.MarshalSize()))
		}
		if audio {
			if player == nil {
				var err error
				player, err = sound.New()
				if err != nil {
					return err
				}
			}
			if err := player.Push(pkt.Payload); err != nil {
				return err
			}
			a.packets.Add(1)
			return nil
		}
		started := time.Now()
		videoBytes += uint64(pkt.MarshalSize())
		current := a.media.VideoFormat()
		w, h := current.Width, current.Height
		if dec == nil || current != format {
			if dec != nil {
				dec.Close()
			}
			var err error
			dec, err = picture.New(w, h, current.Tiles, current.SSRC)
			if err != nil {
				return err
			}
			format, badFrames = current, 0
		}
		frame, err := dec.Push(pkt)
		if err != nil {
			_ = a.media.RequestKeyframe()
			badFrames++
			if badFrames >= 30 {
				return err
			}
			return nil
		}
		if frame == nil {
			return nil
		}
		badFrames = 0
		c.display.Lock()
		if c.width != w || c.height != h {
			c.frame = make([]byte, len(frame))
			c.width, c.height = w, h
		}
		copy(c.frame, frame)
		c.display.Unlock()
		c.video.started.Add(1)
		c.video.mu.Lock()
		s := &c.video.stats
		s.Bytes += videoBytes
		s.Updates++
		s.Decode = time.Since(started)
		s.latest[hevcIndex] = uint64(w * h)
		s.total[hevcIndex] += uint64(w * h)
		c.video.mu.Unlock()
		videoBytes = 0
		a.signal()
		return nil
	})
}
