//go:build ignore

// Test-only adapter for a separate Swipt checkout. Swipt supplies the wire
// protocol. Dual mode also models virtual displays, which Swipt lacks.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/logger"
	"github.com/swipt-automation/swipt/internal/rfb"
	"github.com/swipt-automation/swipt/internal/rfb/media"
)

type logs struct{ logger.ContextLogger }

func (logs) Warn(v ...any)  { log.Println(v...) }
func (logs) Info(v ...any)  { log.Println(v...) }
func (logs) Debug(v ...any) { log.Println(v...) }

// The first connection always goes to Swipt. For the no-video scenario
// only, emulate a legacy Apple server on the client's second connection.
type fallbackListener struct {
	net.Listener
	first bool
}

func (l *fallbackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil || !l.first {
		l.first = true
		return c, err
	}
	go standard(c)
	return l.Listener.Accept()
}

// Test an actual standard framebuffer after the media timeout. The dummy
// type-30 challenge checks the method and wire length, not the credentials.
func standard(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	send := func(b []byte) {
		if _, err := c.Write(b); err != nil {
			log.Fatal(err)
		}
	}
	read := func(n int) []byte {
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			log.Fatal(err)
		}
		return b
	}
	send([]byte("RFB 003.889\n"))
	if string(read(12)) != "RFB 003.008\n" {
		log.Fatal("expected a 3.8 fallback")
	}
	send([]byte{3, 2, 1, 30})
	if read(1)[0] != 30 {
		log.Fatal("expected Apple login")
	}
	const size = 66
	prime := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 521), big.NewInt(1))
	send([]byte{0, 3, 0, size})
	send(prime.FillBytes(make([]byte, size)))
	send(big.NewInt(27).FillBytes(make([]byte, size)))
	read(128 + size)
	send(make([]byte, 4))
	read(1)
	send(append([]byte{0, 1, 0, 1}, make([]byte, 20)...))
	read(20)
	read(4 * int(binary.BigEndian.Uint16(read(4)[2:])))
	read(10)
	send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 12, 34, 56, 0})
	log.Println("Standard 3.8 type 30 pixel")
	io.Copy(io.Discard, c)
}

type labState struct {
	server                   *rfb.Server
	mode                     string
	resizeRequested, resized atomic.Bool
	received, sharing        atomic.Bool
}

type peer struct {
	lab           *labState
	width, height int
	dual          bool
	pictures      [][][]byte // frame, RTP payload, byte
	sound         []byte
}

func (p peer) Screen(context.Context) (rfb.ServerScreen, error) {
	return rfb.ServerScreen{Width: p.width, Height: p.height, Scale: 1}, nil
}

// DualLayout models a composite desktop using Swipt's single-screen v5
// record and the descriptor format in apple_vnc_rfc.md §7. It is a test
// hypothesis, not a captured multi-display exchange with macOS.
func (p peer) DualLayout(request, single []byte) ([]byte, error) {
	const descriptor = 156 + 28 // one mode per virtual display
	be := binary.BigEndian
	if !p.dual || len(request) != 12+2*descriptor || request[0] != 0x1d || request[1] != 0 ||
		int(be.Uint16(request[2:])) != len(request)-4 || be.Uint16(request[4:]) != 1 || be.Uint16(request[6:]) != 2 {
		return nil, fmt.Errorf("expected a two-display 0x1d as the first protected message, got %d bytes", len(request))
	}
	for i := 0; i < 2; i++ {
		d := request[12+i*descriptor:][:descriptor]
		if be.Uint16(d) != descriptor || be.Uint32(d[126:]) != 4 ||
			be.Uint16(d[146:]) != 0 || be.Uint16(d[148:]) != 0 || be.Uint16(d[154:]) != 1 {
			return nil, fmt.Errorf("invalid virtual display descriptor %d", i+1)
		}
		for _, offset := range []int{138, 156, 164} { // maximum, pixel and logical sizes
			if int(be.Uint32(d[offset:])) != p.width || int(be.Uint32(d[offset+4:])) != p.height {
				return nil, fmt.Errorf("unexpected display %d geometry at offset %d", i+1, offset)
			}
		}
	}
	log.Printf("Validated encrypted 0x1d displays=2 each=%dx%d", p.width, p.height)

	const header, record = 2 + 20, 56
	if len(single) != header+record || be.Uint16(single[2:]) != 5 || be.Uint16(single[20:]) != 1 {
		return nil, fmt.Errorf("unexpected Swipt layout format")
	}
	// Keep the left display from Swipt. Both point and backing coordinates
	// use the same top, left, bottom, right edges at scale 1.
	layout := append(single, single[header:]...)
	be.PutUint16(layout, uint16(len(layout)-2))
	be.PutUint16(layout[4:], uint16(2*p.width))
	be.PutUint16(layout[8:], uint16(2*p.width))
	be.PutUint32(layout[16:], be.Uint32(layout[16:])|1)
	be.PutUint16(layout[20:], 2)
	right := layout[header+record:]
	be.PutUint32(right[16:], 2)
	for _, offset := range []int{20, 28} {
		be.PutUint16(right[offset+2:], uint16(p.width))
		be.PutUint16(right[offset+6:], uint16(2*p.width))
	}
	be.PutUint32(right[36:], 0)
	return layout, nil
}

func (p peer) SessionStarted(*rfb.ServerSession) { log.Println("Session started") }
func (p peer) HandleEvent(_ *rfb.ServerSession, event rfb.ViewerEvent) {
	log.Printf("Input %T", event)
	l := p.lab
	switch e := event.(type) {
	case rfb.ViewerPointer:
		if strings.HasPrefix(l.mode, "resize") && l.resizeRequested.CompareAndSwap(false, true) {
			l.server.ScreenChanged(rfb.ServerScreen{Width: 96, Height: 64, Scale: 1})
		}
	case rfb.ViewerClipboard:
		text, ok := e.Clipboard.Text()
		l.received.Store(ok && text == "本地🌊")
	case rfb.ViewerClipboardSharing:
		l.sharing.Store(e.Enabled)
		if e.Enabled && l.mode == "clipboard" {
			l.server.ClipboardChanged()
		}
	}
	if e, ok := event.(rfb.ViewerPointer); ok && p.dual {
		if os.Getenv("FERRY_LAB_UI") == "1" {
			if e.Buttons&1 != 0 && e.X >= p.width && e.X < 2*p.width && e.Y >= 0 && e.Y < p.height {
				log.Printf("Right display click x=%d y=%d", e.X, e.Y)
			}
		} else if e.X == p.width+p.width/2 && e.Y == p.height/2 {
			log.Printf("Right display pointer x=%d y=%d", e.X, e.Y)
		}
	}
}
func (p peer) Clipboard(context.Context) (*rfb.Clipboard, error) {
	if p.lab.mode == "clipboard" && p.lab.received.Load() {
		if p.lab.sharing.Load() {
			return rfb.NewTextClipboard("自动更新🌊"), nil
		}
		return rfb.NewTextClipboard("远端回复🌊"), nil
	}
	return nil, nil
}
func (p peer) SessionEnded(_ *rfb.ServerSession, err error) { log.Println("End", err) }
func (p peer) OpenVideo(ctx context.Context, req media.ServerVideoRequest) (media.ServerVideoSource, error) {
	log.Printf("Offer mode=%v audio=%v", req.Mode, req.Audio)
	if p.dual {
		p.width *= 2
	}
	var paused, freeze bool
	if p.lab.resizeRequested.Load() && p.lab.resized.CompareAndSwap(false, true) {
		log.Println("Reconfiguring media")
		switch p.lab.mode {
		case "resize-timeout":
			<-ctx.Done()
			return nil, ctx.Err()
		case "resize-no-frame":
			paused = true
		case "resize":
			freeze = true
			p.pictures = staticPicture(readNALs(os.Getenv("FERRY_LAB_RESIZED")))
		}
		p.width = 96
	}
	v := &video{source: source{paused: paused, freeze: freeze, impaired: p.lab.mode == "impaired", ssrc: 1234, pt: 100, pace: time.Second / 30, ticks: media.VideoClockRate / 30, frames: p.pictures}, rx: req.ClientSSRC, width: p.width, height: p.height}
	if p.lab.mode == "loss" {
		v.keyframeRequests = new(atomic.Int32)
	}
	return v, nil
}
func (p peer) OpenAudio() (media.ServerAudioSource, error) {
	if len(p.sound) == 0 || p.lab.mode == "resize" && p.lab.resized.Load() {
		return nil, media.ErrAudioUnsupported
	}
	return &audio{source{ssrc: 2345, pt: 101, pace: 10 * time.Millisecond, ticks: 480, frames: [][][]byte{{p.sound}}}}, nil
}

type source struct {
	paused, freeze   bool
	impaired         bool
	keyframeRequests *atomic.Int32
	resumeAt         int
	held             media.ServerPacket
	releaseAt        uint16
	ssrc, ticks      uint32
	pt               byte
	seq              uint16
	pace             time.Duration
	frames           [][][]byte
	frame, index     int
	next             time.Time
}
type video struct {
	source
	rx            uint32
	width, height int
}
type audio struct{ source }

func (v *video) Info() media.ServerVideoInfo {
	return media.ServerVideoInfo{SSRC: v.ssrc, ReceiverSSRC: v.rx, Width: v.width, Height: v.height, FrameRate: 30, TilesPerFrame: 1, PixelFormat: media.PixelFormat444VideoRange}
}
func (v *video) RequestKeyFrame() error {
	if v.keyframeRequests != nil {
		log.Printf("Keyframe request %d", v.keyframeRequests.Add(1))
	}
	return nil
}
func (a *audio) Info() media.ServerAudioInfo {
	return media.ServerAudioInfo{SSRC: a.ssrc, ReceiverSSRC: 2346}
}
func (s *source) Close() error           { return nil }
func (s *source) WriteRTCP([]byte) error { return nil }
func (s *source) ReadPackets(ctx context.Context, dst []media.ServerPacket) (int, error) {
	if !s.impaired {
		return s.read(ctx, dst)
	}
	// Each picture is one IDR datagram. Vary the wire sequence before
	// encryption, then return to a clean path without restarting the server.
	for {
		n, err := s.read(ctx, dst)
		if err != nil {
			if s.held.Buffer != nil {
				s.held.Buffer.Release()
				s.held = media.ServerPacket{}
			}
			return n, err
		}
		if s.seq <= 120 {
			switch s.seq % 30 {
			case 9, 17, 24:
				dst[0].Buffer.Release()
				continue
			}
		}
		switch s.seq {
		case 5, 61:
			s.held = dst[0]
			s.releaseAt = s.seq + 1
			if s.seq == 61 {
				s.releaseAt += 5
			}
			continue
		}
		if s.held.Buffer != nil && s.seq >= s.releaseAt {
			if len(dst) < 2 {
				return 0, fmt.Errorf("expected a video packet batch")
			}
			dst[1], s.held = s.held, media.ServerPacket{}
			return 2, nil
		}
		return n, nil
	}
}
func (s *source) read(ctx context.Context, dst []media.ServerPacket) (int, error) {
	// Let the native window settle once the test picture is on screen.
	if s.pt == 100 && (s.paused || s.freeze && s.seq >= 10 || os.Getenv("FERRY_LAB_MODE") == "timeout" ||
		os.Getenv("FERRY_LAB_UI") == "1" && s.seq >= 45) {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	if s.index == 0 {
		s.next = s.next.Add(s.pace)
		if s.next.Before(time.Now()) {
			s.next = time.Now()
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Until(s.next)):
		}
	}
	i := s.frame % len(s.frames)
	if s.keyframeRequests != nil && s.frame > 0 {
		// Drop the first single-packet P picture. Withhold the next IDR
		// until a retry, as if the first feedback datagram was lost too.
		if s.frame == 1 {
			s.seq++
			s.frame++
		}
		i = min(s.frame, len(s.frames)-1)
		// Count startup separately even if its request was delivered late.
		if s.keyframeRequests.Load() >= 3 {
			if s.resumeAt == 0 {
				s.resumeAt = s.frame
			}
			i = (s.frame - s.resumeAt) % len(s.frames)
		}
	}
	frame := s.frames[i]
	payload := frame[s.index]
	s.seq++
	b := buf.NewSize(12 + len(payload) + media.ServerRearHeadroom)
	header := b.Extend(12)
	header[0], header[1] = 0x80, s.pt
	binary.BigEndian.PutUint16(header[2:], s.seq)
	binary.BigEndian.PutUint32(header[4:], uint32(s.frame+1)*s.ticks)
	binary.BigEndian.PutUint32(header[8:], s.ssrc)
	_, _ = b.Write(payload)
	if s.pt == 100 {
		off := 12 + 2
		if payload[0]>>1&63 == 49 {
			off++
		}
		binary.BigEndian.PutUint16(b.Bytes()[off:], uint16(s.frame+1))
	}
	s.index++
	if s.index == len(frame) {
		header[1] |= 0x80
		s.frame++
		s.index = 0
	}
	dst[0] = media.ServerPacket{Buffer: b, Arrival: time.Now()}
	return 1, nil
}
func readNALs(path string) [][]byte {
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	prefix := []byte{0, 0, 1}
	return bytes.Split(bytes.ReplaceAll(raw, []byte{0, 0, 0, 1}, prefix), prefix)
}

func staticPicture(nals [][]byte) [][][]byte {
	// One aggregation packet carrying the static test pattern.
	payload := []byte{48 << 1, 1, 0, 0}
	for _, nal := range nals {
		if len(nal) == 0 {
			continue
		}
		payload = binary.BigEndian.AppendUint16(payload, uint16(len(nal)))
		payload = append(payload, nal...)
	}
	return [][][]byte{{payload}}
}

func main() {
	mode := os.Getenv("FERRY_LAB_MODE")
	p := peer{width: 128, height: 64, dual: mode == "dual", lab: &labState{mode: mode}}
	nals := readNALs(os.Args[1])
	if mode == "loss" {
		p.pictures = packetize(nals)
		for _, frame := range p.pictures[1:] {
			if len(frame) != 1 || frame[0][0]>>1&63 >= 16 {
				log.Fatal("expected single-packet delta pictures")
			}
		}
	} else if mode == "motion" {
		p.width, p.height = 1920, 1080
		p.pictures = packetize(nals)
	} else {
		p.pictures = staticPicture(nals)
	}
	// One 480-sample silent AAC-ELD-SBR packet encoded locally from zeros.
	if mode == "audio" || mode == "impaired" || mode == "motion" || mode == "resize" || p.dual {
		p.sound = []byte{0, 0x68, 0x34, 0x39, 0x70, 8, 0xc0, 0, 0, 0xe, 0x18, 0, 0x18, 0}
	}
	listen, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	server, err := rfb.NewServer(rfb.ServerOptions{Name: "Apple media test", Username: "viewer", Password: os.Getenv("FERRY_LAB_PASSWORD"), Logger: logs{logger.NOP()}, Handler: p, Media: media.ServerStreamConfig{
		AllowLoopbackTarget: true,
		ListenUDP: func(port uint16) (*net.UDPConn, error) {
			return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
		},
	}})
	if err != nil {
		log.Fatal(err)
	}
	p.lab.server = server
	defer server.Close()
	if mode == "timeout" {
		listen = &fallbackListener{Listener: listen}
	}
	fmt.Println(listen.Addr())
	log.Fatal(server.Serve(listen))
}

// Use the AUDs emitted by the test encoder to group a mix of single NAL
// and fragmented payloads. ReadPackets supplies the DONL and RTP headers.
func packetize(nals [][]byte) [][][]byte {
	var frames [][][]byte
	for _, nal := range nals {
		if len(nal) < 3 {
			continue
		}
		kind := nal[0] >> 1 & 63
		if kind == 35 {
			frames = append(frames, nil)
			continue
		}
		if len(frames) == 0 {
			log.Fatal("missing access unit delimiter")
		}
		i := len(frames) - 1
		if len(nal) <= 1100 {
			payload := append([]byte{nal[0], nal[1], 0, 0}, nal[2:]...)
			frames[i] = append(frames[i], payload)
			continue
		}
		remaining := nal[2:]
		flags := kind | 128
		for len(remaining) > 0 {
			n := min(len(remaining), 1100)
			if n == len(remaining) {
				flags |= 64
			}
			payload := append([]byte{49 << 1, nal[1], flags, 0, 0}, remaining[:n]...)
			frames[i] = append(frames[i], payload)
			flags = kind
			remaining = remaining[n:]
		}
	}
	if len(frames) != 60 {
		log.Fatal("expected a 60-frame test pattern")
	}
	return frames
}
