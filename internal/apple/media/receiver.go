package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/pion/rtp"
)

// Receiver owns UDP sockets bound to the control connection's interface.
// It never reads, writes, or closes the caller's encrypted control connection.
type Receiver struct {
	local, peer   *net.TCPAddr
	width, height int
	sound         bool

	mu         sync.Mutex
	current    *streams
	playing    *streams
	generation uint64
	ready      chan struct{}
	done       chan struct{}
	running    bool
	authFailed atomic.Bool
}

type streams struct {
	audio, video         stream
	cfg                  configuration
	audioPort, videoPort int
	offerW, offerH       int
	generation           uint64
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
		// before sending the most recent layout requested in the meantime.
		// A server may have already picked that geometry, or capped an
		// otherwise unchanged request to its own maximum.
		if (s.offerW != r.width || s.offerH != r.height) && (cfg.width != r.width || cfg.height != r.height) {
			return r.start(s.audioPort, s.videoPort)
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
	return r.start(s.audioPort, s.videoPort)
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

func (r *Receiver) dial(port, localPort int) (*net.UDPConn, error) {
	local := &net.UDPAddr{IP: r.local.IP, Zone: r.local.Zone, Port: localPort}
	peer := &net.UDPAddr{IP: r.peer.IP, Zone: r.peer.Zone, Port: port}
	conn, err := net.DialUDP("udp", local, peer)
	if err != nil {
		// A concurrent session can own the same port. An authenticated
		// receiver report lets the sender learn our ephemeral return port.
		local.Port = 0
		conn, err = net.DialUDP("udp", local, peer)
	}
	if err == nil {
		_ = conn.SetReadBuffer(4 << 20)
	}
	return conn, err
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
	if r.current != nil && r.current.cfg.width == 0 {
		return nil, nil // duplicate announcement while waiting for an answer
	}
	s := &streams{offerW: r.width, offerH: r.height, audioPort: audio, videoPort: video}
	s.video.authFailed, s.audio.authFailed = &r.authFailed, &r.authFailed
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
	// Prime both paths before the first keyframe. Some senders accept this
	// early report only after processing the offer, so repeat on the answer.
	s.video.report()
	if s.audio.conn != nil {
		s.audio.report()
	}
	return offer, nil
}

func (s *streams) close() {
	_ = s.video.conn.Close()
	if s.audio.conn != nil {
		_ = s.audio.conn.Close()
	}
}

func (r *Receiver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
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
		var wg sync.WaitGroup
		if s.cfg.audioID != 0 {
			wg.Go(func() { _ = s.audio.receive(true, deliver) })
		}
		err := s.video.receive(false, deliver)
		s.close()
		wg.Wait()
		r.mu.Lock()
		r.playing = nil
		same := s == r.current
		r.mu.Unlock()
		if same {
			return err
		}
	}
}
