//go:build ignore

// Test-only adapter for a separate Swipt checkout. The real server supplies
// the wire protocol. This adapter only feeds it local synthetic media.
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

type peer struct {
	width, height int
	pictures      [][][]byte // frame, RTP payload, byte
	sound         []byte
}

func (p peer) Screen(context.Context) (rfb.ServerScreen, error) {
	return rfb.ServerScreen{Width: p.width, Height: p.height, Scale: 1}, nil
}
func (p peer) SessionStarted(*rfb.ServerSession)                       { log.Println("Session started") }
func (p peer) HandleEvent(_ *rfb.ServerSession, event rfb.ViewerEvent) { log.Printf("Input %T", event) }
func (p peer) Clipboard(context.Context) (*rfb.Clipboard, error)       { return nil, nil }
func (p peer) SessionEnded(_ *rfb.ServerSession, err error)            { log.Println("End", err) }
func (p peer) OpenVideo(_ context.Context, req media.ServerVideoRequest) (media.ServerVideoSource, error) {
	log.Printf("Offer mode=%v audio=%v", req.Mode, req.Audio)
	return &video{source: source{ssrc: 1234, pt: 100, pace: time.Second / 30, ticks: 3000, frames: p.pictures}, rx: req.ClientSSRC, width: p.width, height: p.height}, nil
}
func (p peer) OpenAudio() (media.ServerAudioSource, error) {
	if len(p.sound) == 0 {
		return nil, media.ErrAudioUnsupported
	}
	return &audio{source{ssrc: 2345, pt: 101, pace: 10 * time.Millisecond, ticks: 480, frames: [][][]byte{{p.sound}}}}, nil
}

type source struct {
	ssrc, ticks  uint32
	pt           byte
	seq          uint16
	pace         time.Duration
	frames       [][][]byte
	frame, index int
	next         time.Time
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
func (v *video) RequestKeyFrame() error { return nil }
func (a *audio) Info() media.ServerAudioInfo {
	return media.ServerAudioInfo{SSRC: a.ssrc, ReceiverSSRC: 2346}
}
func (s *source) Close() error           { return nil }
func (s *source) WriteRTCP([]byte) error { return nil }
func (s *source) ReadPackets(ctx context.Context, dst []media.ServerPacket) (int, error) {
	// Let the native window settle once the test picture is on screen.
	if s.pt == 100 && (os.Getenv("FERRY_LAB_MODE") == "timeout" ||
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
	frame := s.frames[s.frame%len(s.frames)]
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
func main() {
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	p := peer{width: 128, height: 64}
	prefix := []byte{0, 0, 1}
	nals := bytes.Split(bytes.ReplaceAll(raw, []byte{0, 0, 0, 1}, prefix), prefix)
	if os.Getenv("FERRY_LAB_MODE") == "motion" {
		p.width, p.height = 1920, 1080
		p.pictures = packetize(nals)
	} else {
		// One aggregation packet carrying a solid-colour picture.
		payload := []byte{48 << 1, 1, 0, 0}
		for _, nal := range nals {
			if len(nal) == 0 {
				continue
			}
			payload = binary.BigEndian.AppendUint16(payload, uint16(len(nal)))
			payload = append(payload, nal...)
		}
		p.pictures = [][][]byte{{payload}}
	}
	// One 480-sample silent AAC-ELD-SBR packet encoded locally from zeros.
	if mode := os.Getenv("FERRY_LAB_MODE"); mode == "audio" || mode == "motion" {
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
	defer server.Close()
	if os.Getenv("FERRY_LAB_MODE") == "timeout" {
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
