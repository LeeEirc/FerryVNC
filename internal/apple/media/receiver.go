package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
)

// Receiver owns UDP sockets bound to the control connection's interface.
// It never reads, writes, or closes the caller's encrypted control connection.
type Receiver struct {
	local, peer *net.TCPAddr
	sound       bool

	mu sync.Mutex
	// Latest requested layout and peer ports. The outstanding offer in
	// current keeps the snapshot used to negotiate its own sockets.
	width, height        int
	audioPort, videoPort int

	current    *streams
	playing    *streams
	generation uint64
	ready      chan struct{}
	done       chan struct{}
	recovery   *time.Timer
	failure    error // immutable once done closes
	running    bool
	authFailed atomic.Bool
	network    network
}

type streams struct {
	audio, video         stream
	cfg                  configuration
	audioPort, videoPort int
	offerW, offerH       int
	generation           uint64
	constrained          bool
	arrival              time.Time
	stopped              chan struct{}
	closeOnce            sync.Once
}

// VideoFormat identifies a decoder configuration. A new generation needs a
// fresh reference history even if the server kept the same SSRC and size.
type VideoFormat struct {
	Width, Height, Tiles int
	SSRC                 uint32
	Generation           uint64
}

func New(conn net.Conn, width, height int, audio bool) (*Receiver, error) {
	local, lok := conn.LocalAddr().(*net.TCPAddr)
	peer, pok := conn.RemoteAddr().(*net.TCPAddr)
	if !lok || !pok || local == nil || peer == nil || peer.IP.IsUnspecified() || peer.IP.IsMulticast() {
		return nil, errors.New("apple: media requires a direct TCP connection")
	}
	if !validSize(width, height) {
		return nil, badMessage
	}
	return &Receiver{local: local, peer: peer, width: width, height: height, sound: audio, ready: make(chan struct{}, 1), done: make(chan struct{})}, nil
}

// Handle consumes a 1010 rectangle payload, without its u16 length. The
// returned offer, when non-nil, must be sent over the protected control layer.
func (r *Receiver) Handle(b []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(b) < 4 || len(b) > 65535 {
		return nil, badMessage
	}
	switch binary.BigEndian.Uint16(b) {
	case 1: // UDP ports, each followed by a 32-bit stream indicator
		if len(b) < 20 {
			return nil, badMessage
		}
		return r.start(int(binary.BigEndian.Uint16(b[8:])), int(binary.BigEndian.Uint16(b[14:])))
	case 2:
		s := r.current
		if s == nil || s.cfg.width != 0 {
			return nil, badMessage
		}
		cfg, err := answer(b, s.offerW, s.offerH)
		if err != nil {
			return nil, err
		}
		if !r.sound || s.audio.conn == nil {
			cfg.audioID = 0
		}
		s.cfg = cfg
		// There is no transaction ID on the answer. Finish one exchange
		// before using the latest layout and ports together. The answer
		// can already reflect the new size, but cannot retarget our sockets.
		// A video-only receiver has no audio socket to retarget.
		portsChanged := s.videoPort != r.videoPort || (r.sound && s.audioPort != r.audioPort)
		sizeChanged := (s.offerW != r.width || s.offerH != r.height) && (cfg.width != r.width || cfg.height != r.height)
		if portsChanged || sizeChanged {
			return r.start(r.audioPort, r.videoPort)
		}
		s.video.source = cfg.videoID
		s.audio.source = cfg.audioID
		select {
		case r.ready <- struct{}{}:
		default:
		}
		return nil, nil
	case 3:
		if len(b) < 16 {
			return nil, badMessage
		}
		return nil, fmt.Errorf("apple: server declined media (%d/%d)", binary.BigEndian.Uint32(b[8:]), binary.BigEndian.Uint32(b[12:]))
	default:
		return nil, badMessage
	}
}

// Resize takes the backing dimensions from AppleDisplayLayout. It can be
// called before the ports arrive, during negotiation or while streaming.
// A non-nil return is a complete new offer for the protected control stream.
func (r *Receiver) Resize(w, h int) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return nil, net.ErrClosed
	default:
	}
	if !validSize(w, h) {
		return nil, badMessage
	}
	if r.width == w && r.height == h {
		return nil, nil
	}
	r.width, r.height = w, h
	s := r.current
	if s == nil || s.cfg.width == 0 || s.cfg.width == w && s.cfg.height == h {
		return nil, nil
	}
	return r.start(r.audioPort, r.videoPort)
}

// Offer initiates negotiation on the default ports if the peer omits the
// ports rectangle. If a negotiation is already in progress this is a no-op.
func (r *Receiver) Offer() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil {
		return nil, nil
	}
	return r.start(r.peer.Port, r.peer.Port+1)
}

func (r *Receiver) dial(port, localPort int) (net.Conn, error) {
	local := &net.UDPAddr{IP: r.local.IP, Zone: r.local.Zone, Port: localPort}
	peer := &net.UDPAddr{IP: r.peer.IP, Zone: r.peer.Zone, Port: port}
	conn, err := net.DialUDP("udp", local, peer)
	if err != nil {
		// A concurrent session can own the same port. An authenticated
		// receiver report lets the sender learn our ephemeral return port.
		local.Port = 0
		conn, err = net.DialUDP("udp", local, peer)
	}
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(4 << 20)
	return conn, nil
}

func (r *Receiver) start(audio, video int) ([]byte, error) {
	select {
	case <-r.done:
		return nil, net.ErrClosed
	default:
	}
	if video <= 0 || video > 65535 || video == audio {
		return nil, badMessage
	}
	// A late ports rectangle can supersede the default ports or those used
	// for a resize. Record even a switch back to the original pair.
	r.audioPort, r.videoPort = audio, video
	if r.current != nil && r.current.cfg.width == 0 {
		return nil, nil
	}
	s := &streams{
		offerW: r.width, offerH: r.height, audioPort: audio, videoPort: video,
		stopped: make(chan struct{}),
	}
	s.video.authFailed, s.audio.authFailed = &r.authFailed, &r.authFailed
	s.video.network = &r.network
	s.constrained = r.NetworkStats().Degraded
	offer, err := s.offer(r.width, r.height, r.sound)
	if err != nil {
		return nil, err
	}
	localAudio, localVideo := audio, video
	if old := r.current; old != nil {
		// End the old read loops before rebinding the same port pair.
		// This also preserves ephemeral ports used for concurrent sessions.
		if old.videoPort == video {
			localVideo = old.video.conn.LocalAddr().(*net.UDPAddr).Port
		}
		if old.audioPort == audio && old.audio.conn != nil {
			localAudio = old.audio.conn.LocalAddr().(*net.UDPAddr).Port
		}
		old.close()
		r.current = nil
	}
	s.video.conn, err = r.dial(video, localVideo)
	if err != nil {
		return nil, err
	}
	if r.sound && audio > 0 {
		s.audio.conn, _ = r.dial(audio, localAudio) // missing audio must not disable video
	}
	r.generation++
	s.generation = r.generation
	r.current = s
	if s.generation > 1 {
		r.awaitPictureLocked(s)
	}
	// Prime both paths before the first keyframe. Some senders accept this
	// early report only after processing the offer, so repeat on the answer.
	s.video.report()
	if s.audio.conn != nil {
		s.audio.report()
	}
	return offer, nil
}

func (s *streams) close() {
	s.closeOnce.Do(func() {
		close(s.stopped)
		_ = s.video.conn.Close()
		if s.audio.conn != nil {
			_ = s.audio.conn.Close()
		}
	})
}

func (r *Receiver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked()
}

const reconfigureTimeout = 5 * time.Second

type reconfigureError struct{}

func (reconfigureError) Error() string {
	return "Apple 屏幕共享重新协商超时，未收到新画面"
}
func (reconfigureError) Unwrap() error { return context.DeadlineExceeded }

// The initial handshake has its own deadline. After it succeeds, bound the
// whole exchange, including coalesced resizes, until a new picture decodes.
// The protocol has no offer IDs, so retrying an unanswered offer in place
// could apply a late answer to the wrong sockets.
func (r *Receiver) awaitPictureLocked(s *streams) {
	s.video.awaitingPicture.Store(true)
	if r.recovery != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(reconfigureTimeout, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.recovery == timer {
			r.failure = reconfigureError{}
			r.closeLocked()
		}
	})
	r.recovery = timer
}

// FrameLost also covers decoder errors without a transport gap. The reader
// can be ahead of the decoder, so a queued pre-gap frame may have already
// cleared the reader's request. Never start a resize deadline for packet loss.
func (r *Receiver) FrameLost(generation uint64) {
	r.mu.Lock()
	s := r.current
	active := s != nil && s.generation == generation && s.cfg.width != 0
	r.mu.Unlock()
	if active {
		s.video.pictureLost()
	}
}

// FrameReady ends keyframe retries on a decoded picture. A late callback
// from the previous decoder must not clear a new stream's deadline.
func (r *Receiver) FrameReady(generation uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.current
	if s == nil || s.generation != generation || s.cfg.width == 0 {
		return
	}
	s.video.awaitingPicture.Store(false)
	if r.recovery != nil {
		r.recovery.Stop()
		r.recovery = nil
	}
}

func (r *Receiver) closeLocked() {
	if r.recovery != nil {
		r.recovery.Stop()
		r.recovery = nil
	}
	select {
	case <-r.done:
		return
	default:
		close(r.done)
	}
	if r.current != nil {
		r.current.close()
		r.current = nil
	}
}

// Info reports negotiated backing pixels and tile count, or the original
// framebuffer size and one tile before the first answer.
func (r *Receiver) Info() (width, height, tiles int, audio bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.current; s != nil && s.cfg.width != 0 {
		c := s.cfg
		return c.width, c.height, c.tiles, c.audioID != 0
	}
	return r.width, r.height, 1, false
}

// AuthFailed is sticky, including after Close. If no usable frames arrive
// and a tag failed, the caller must not retry via a weaker transport.
func (r *Receiver) AuthFailed() bool { return r.authFailed.Load() }

func (r *Receiver) VideoSSRC() uint32 {
	return r.VideoFormat().SSRC
}

// VideoFormat is stable for the whole delivery callback, even when the
// next offer and answer arrive from the control connection concurrently.
func (r *Receiver) VideoFormat() VideoFormat {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.playing
	if s == nil {
		s = r.current
	}
	if s == nil || s.cfg.width == 0 {
		return VideoFormat{Width: r.width, Height: r.height, Tiles: 1}
	}
	c := s.cfg
	return VideoFormat{Width: c.width, Height: c.height, Tiles: c.tiles, SSRC: c.videoID, Generation: s.generation}
}

// VideoArrival is the UDP read time of the packet being delivered to the
// video callback, before authentication, gap repair or decoder queueing.
func (r *Receiver) VideoArrival() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.playing != nil {
		return r.playing.arrival
	}
	return time.Time{}
}

func (r *Receiver) RequestKeyframe() error {
	r.mu.Lock()
	s := r.current
	active := s != nil && s.cfg.width != 0
	r.mu.Unlock()
	if !active {
		return nil
	}
	return s.video.requestKeyframe()
}

// Run may start before Handle. Calls to deliver are serial within each
// stream. The packet and its payload belong to the caller. Cancellation or
// Close unblocks both readers; Run waits for outstanding deliveries.
func (r *Receiver) Run(ctx context.Context, deliver func(*rtp.Packet, bool) error) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("apple: media receiver already running")
	}
	r.running = true
	r.mu.Unlock()
	stop := context.AfterFunc(ctx, r.Close)
	defer stop()
	defer r.Close()
	for {
		select {
		case <-r.done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if r.failure != nil {
				return r.failure
			}
			return net.ErrClosed
		case <-r.ready:
		}
		r.mu.Lock()
		s := r.current
		active := s != nil && s.cfg.width != 0
		if active {
			r.playing = s
		}
		r.mu.Unlock()
		if !active {
			continue
		}
		err := r.play(ctx, s, deliver)
		r.mu.Lock()
		r.playing = nil
		same := s == r.current
		r.mu.Unlock()
		if same {
			return err
		}
	}
}

const maxQueuedPackets = 128 // at most 8 MiB of UDP payloads

// Read, authenticate and reorder the next burst while a picture is decoding.
// A second limit for small updates allows two pictures' worth of markers
// across all tiles. A full queue blocks the producer until the decoder catches
// up or the generation ends, keeping fragments and reference frames in order.
func (r *Receiver) play(ctx context.Context, s *streams, deliver func(*rtp.Packet, bool) error) (err error) {
	video := make(chan arrival, maxQueuedPackets)
	markers := make(chan struct{}, 2*s.cfg.tiles)
	enqueue := func(p arrival) error {
		if p.Marker {
			select {
			case markers <- struct{}{}:
			case <-s.stopped:
				return net.ErrClosed
			}
		}
		select {
		case video <- p:
			return nil
		case <-s.stopped:
			return net.ErrClosed
		}
	}

	var wg sync.WaitGroup
	if s.cfg.audioID != 0 {
		defer r.network.setAudioState(false, false) // after both readers have exited
		wg.Go(func() { r.receiveAudio(s, deliver) })
	}
	var readErr error
	wg.Go(func() {
		readErr = s.video.receive(false, enqueue)
		s.close()
	})
	defer func() {
		s.close()
		wg.Wait()
		if err == nil {
			err = readErr
		}
	}()
	for {
		select {
		case <-s.stopped:
			return nil
		case p := <-video:
			// A resize or shutdown may have happened during the last
			// callback. Discard the backlog even if both cases were ready.
			select {
			case <-s.stopped:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			if p.Marker {
				<-markers
			}
			r.mu.Lock()
			s.arrival = p.at
			r.mu.Unlock()
			if err := deliver(p.Packet, false); err != nil {
				return err
			}
		}
	}
}
