package rfb

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/apple/control"
	"github.com/LeeEirc/FerryVNC/internal/apple/media"
	"github.com/LeeEirc/FerryVNC/internal/apple/picture"
	"github.com/LeeEirc/FerryVNC/internal/apple/playout"
	"github.com/LeeEirc/FerryVNC/internal/apple/sound"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/video"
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
	control   *control.Client
	media     *media.Receiver
	stop      context.CancelFunc
	workers   sync.WaitGroup
	ready     chan struct{}
	clipboard chan ClipboardEvent
	failed    chan error
	player    *sound.Output
	audio     *playout.Audio
	clock     playout.Clock
	playback  atomic.Pointer[video.Playback]

	// The TCP layout and matching UDP pictures can arrive in either order.
	// These fields and the active screen list share Conn.display.
	pending    image.Rectangle
	layoutSize image.Point
	screens    []Screen
	changed    chan struct{}
}

func (c *Conn) AppleAudioUnavailable() bool {
	return c.apple != nil && (c.apple.player == nil || c.apple.player.Unavailable())
}

func (c *Conn) AppleAudioPackets() uint64 {
	if c.apple == nil || c.apple.player == nil {
		return 0
	}
	return c.apple.player.Played()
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
	client, err := control.OpenDisplays(h.conn, credentials, 0, 0, h.cfg.ViewOnly, h.cfg.AppleDisplays)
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
	audio := sound.Available()
	receiver, err := media.New(h.conn, client.Width, client.Height, audio)
	if err != nil {
		return nil, errAppleUnavailable
	}
	life, stop := context.WithCancel(context.Background())
	a := &appleDesktop{
		control: client, media: receiver, stop: stop,
		clipboard: make(chan ClipboardEvent, 1),
		ready:     make(chan struct{}, 1), failed: make(chan error, 2), changed: make(chan struct{}, 1),
	}
	if audio {
		a.player = sound.NewResilient()
		a.audio = playout.NewAudio(a.player)
	}
	c := &Conn{nc: h.conn, apple: a, traffic: h.cfg.Traffic, negotiated: h.negotiated, name: client.Name}
	c.setPlayback(h.cfg.Playback)
	c.video.stats.Requested = EncodingQuality{Compression: 6, JPEG: -1}
	client.OnLayout = c.appleLayout
	client.OnClipboard = func(text string) {
		// There is only one control reader. Keep the newest snapshot
		// without blocking layout or media negotiation on UI consumption.
		select {
		case <-a.clipboard:
		default:
		}
		a.clipboard <- ClipboardEvent{Text: text}
	}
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

// appleLayout accepts only server-confirmed rectangles. A request for two
// displays does not guarantee two screens, nor equal sizes or positions.
func (c *Conn) appleLayout(w, h int, screens []control.Screen) error {
	var layout []Screen
	if len(screens) > 1 {
		layout = make([]Screen, len(screens))
		for i, screen := range screens {
			layout[i] = Screen(screen)
		}
	}
	c.display.Lock()
	defer c.display.Unlock()
	c.apple.layoutSize, c.apple.screens = image.Pt(w, h), layout
	// A resize announcement may precede its first HEVC frame. Keep the
	// windows on their current canvas until play publishes the new size.
	if c.width == w && c.height == h {
		c.updateAppleLayout()
	}
	return nil
}

// Called with display locked. Publish immutable snapshots, including a
// layout-only change. A single Apple canvas cannot use RFB SetDesktopSize.
func (c *Conn) updateAppleLayout() {
	var next []Screen
	if image.Pt(c.width, c.height) == c.apple.layoutSize {
		next = c.apple.screens
	}
	if !slices.Equal(next, c.layout) {
		c.layout = next
		select {
		case c.apple.changed <- struct{}{}:
		default:
		}
	}
}

func (a *appleDesktop) receive(c *Conn) (Event, error) {
	select {
	case event := <-a.clipboard:
		return event, nil
	case <-a.changed:
		c.display.RLock()
		defer c.display.RUnlock()
		return LayoutEvent{Screens: c.layout}, nil
	case err := <-a.failed:
		return nil, err
	case <-a.ready:
		c.display.Lock()
		rect := a.pending
		a.pending = image.Rectangle{}
		c.display.Unlock()
		return UpdateEvent{Rects: []image.Rectangle{rect}}, nil
	}
}

func (a *appleDesktop) play(ctx context.Context, c *Conn) error {
	var dec *picture.Decoder
	if a.audio != nil {
		audioCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.audio.Run(audioCtx) }()
		defer func() { cancel(); <-done; a.player.Close() }()
	}
	var format media.VideoFormat
	var decoded uint64
	var videoBytes uint64
	var badFrames int
	defer func() {
		if dec != nil {
			dec.Close()
		}
	}()
	// Run serializes callbacks per media type. Audio has its own bounded
	// output queue, and a missing output device must not stop the video.
	return a.media.Run(ctx, func(pkt *rtp.Packet, audio bool) error {
		if c.traffic != nil {
			c.traffic.received.Add(uint64(pkt.MarshalSize()))
		}
		started := time.Now()
		if audio {
			if a.audio != nil && len(pkt.Payload) > 0 && len(pkt.Payload) <= sound.MaxPayload {
				gen := a.media.VideoFormat().Generation
				a.audio.Enqueue(a.schedule(pkt, true, gen, started), gen, pkt.SequenceNumber, pkt.Payload)
			}
			return nil
		}
		videoBytes += uint64(pkt.MarshalSize())
		current := a.media.VideoFormat()
		w, h := current.Width, current.Height
		if dec == nil || current != format {
			if dec != nil {
				dec.Close()
			}
			var err error
			dec, err = picture.NewWithPreference(w, h, current.Tiles, current.SSRC, &c.h264.preference)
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
		if decoded != current.Generation {
			a.media.FrameReady(current.Generation)
			decoded = current.Generation
		}
		badFrames = 0
		elapsed := time.Since(started)
		if a.audio != nil {
			arrival := a.media.VideoArrival()
			if arrival.IsZero() {
				arrival = started
			}
			plan := a.schedule(pkt, false, current.Generation, arrival)
			p := a.playback.Load()
			if wait := time.Until(plan.Due); wait > 0 && !a.player.Unavailable() && !p.Muted && p.Volume() > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				}
			}
		}
		c.display.Lock()
		notify := a.pending.Empty()
		var dirty image.Rectangle
		c.frame, dirty = dec.Publish(c.frame)
		if c.width != w || c.height != h {
			a.pending = image.Rectangle{}
			c.width, c.height = w, h
			c.updateAppleLayout()
		}
		a.pending = a.pending.Union(dirty)
		c.display.Unlock()
		c.video.started.Add(1)
		c.video.mu.Lock()
		s := &c.video.stats
		s.Bytes += videoBytes
		s.Updates++
		s.Decode = elapsed
		s.VideoDecoder = dec.Backend()
		s.latest[hevcIndex] = uint64(dirty.Dx() * dirty.Dy())
		s.total[hevcIndex] += s.latest[hevcIndex]
		c.video.mu.Unlock()
		videoBytes = 0
		if notify {
			a.signal()
		}
		return nil
	})
}

type MediaStatus struct {
	Network         media.NetworkStats
	Sync            playout.Stats
	AudioNegotiated bool // current stream, unlike the lifetime packet count
	AudioDropped    uint64
	Playback        video.Playback
}

func (c *Conn) MediaStatus() MediaStatus {
	a := c.apple
	if a == nil {
		return MediaStatus{}
	}
	s := MediaStatus{Network: a.media.NetworkStats(), Sync: a.clock.Stats(time.Now()), Playback: *a.playback.Load()}
	if a.audio != nil {
		_, _, _, s.AudioNegotiated = a.media.Info()
		s.AudioDropped = a.audio.Dropped()
	}
	return s
}

func (a *appleDesktop) schedule(p *rtp.Packet, audio bool, gen uint64, now time.Time) playout.Plan {
	net := a.media.NetworkStats()
	if !audio && (net.AudioRetrying || net.AudioStopped) {
		return playout.Plan{}
	}
	sender, _ := a.media.SenderTime(audio, p.SSRC, p.Timestamp)
	return a.clock.Schedule(playout.Sample{Seq: p.SequenceNumber, Audio: audio, Stamp: p.Timestamp, SSRC: p.SSRC, Generation: gen, Arrival: now, Sender: sender,
		VideoRate: net.VideoClockRate, Jitter: net.VideoJitter, Degraded: net.Degraded})
}

func (c *Conn) setPlayback(p video.Playback) bool {
	if a := c.apple; a != nil {
		a.playback.Store(&p)
		if a.player != nil {
			a.player.SetVolume(p.Volume(), p.Muted)
		}
	}
	return c.SetSoftwareVideo(p.SoftwareOnly)
}

// SetPlayback can switch a running decoder only on an independent picture.
// For Apple, request one through the existing rate-limited feedback path.
func (c *Conn) SetPlayback(p video.Playback) {
	if c.setPlayback(p) && c.apple != nil {
		_ = c.apple.media.RequestKeyframe()
	}
}
