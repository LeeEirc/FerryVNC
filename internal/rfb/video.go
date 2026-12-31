package rfb

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

type EncodingQuality = video.Quality

const encodingSupportedEncodings = -131070 // LibVNCServer, 0xfffe0002

// PreferredEncoding is a hint only. A Tight interaction capability is
// stronger evidence than a server banner or a desktop name, neither of
// which grants any additional protocol or authentication capabilities.
func (c *Conn) PreferredEncoding(q EncodingQuality) video.Codec {
	if q.Preferred == video.H264 && (c.H264Disabled() || !h264.Available()) {
		q.Preferred = video.Default
	}
	switch {
	case q.Preferred != video.Default:
		return q.Preferred
	case q.JPEG >= 0:
		return video.Tight
	case c.preferred != video.Default:
		return c.preferred
	case c.negotiated.SecurityType == secApple, strings.HasPrefix(c.name, "QEMU ("):
		return video.ZRLE
	default:
		// Includes Type 17, the shared 3.889 banner and x11vnc 3.6.
		return video.Tight
	}
}

// TurboVNC uses 1X, 4X, 2X in that wire order.
func subsampling(chroma video.Chroma) int32 {
	switch chroma {
	case video.Full:
		return -768
	case video.Quarter:
		return -767
	case video.Half:
		return -766
	}
	return 0
}

var pixelCodes = [...]int32{
	video.Tight: 7, video.ZRLE: 16, video.Zlib: 6, video.Hextile: 5, video.Raw: 0, video.RRE: 2,
	video.H264: encodingOpenH264,
}

// SetEncodings replaces the complete preference list, including extensions.
// Keep the same pixel format and all decoder histories across changes.
func (c *Conn) appendEncodings(dst []byte, q EncodingQuality, query bool) []byte {
	extension := int32(-1063131698) // ExtendedClipboard
	if c.negotiated.KasmVNC {
		// Kasm uses MIME clipboard messages. Advertise just one image
		// extension at a time so the server can switch back to lossless.
		extension = encodingQOI
		if q.JPEG >= 0 {
			extension = encodingWebP
		}
	}
	// Tight, ZRLE, Zlib, Hextile, CopyRect, RRE, Raw.
	prefs := []int32{7, 16, 6, 5, 1, 2, 0, -239, -223, -308, extension, -224,
		-312, -313, int32(-256 + q.Compression)}
	// Promote a single codec without removing fallbacks or moving CopyRect
	// ahead of pixel encodings. Do not send a second SetPixelFormat.
	first := pixelCodes[c.PreferredEncoding(q)]
	if first == encodingOpenH264 {
		if c.negotiated.KasmVNC {
			// KasmVNC uses its own packet format and a separate AVC
			// encoder selector. Do not send these to ordinary RFB peers.
			first = encodingKasmVideo
			prefs = append(prefs, kasmStreamingAVCSoftware)
		}
		prefs = append(prefs, first)
		// Keep accepting in-flight video after a preference change.
		c.h264.advertised.Store(true)
	} else if c.negotiated.KasmVNC && c.h264.advertised.Load() {
		prefs = append(prefs, kasmStreamingImages)
	}
	for i, id := range prefs {
		if id == first {
			copy(prefs[1:i+1], prefs[:i])
			prefs[0] = id
			break
		}
	}
	if q.JPEG >= 0 {
		// Coarse first so an encoder supporting both can override it.
		prefs = append(prefs, int32(-32+q.JPEG))
		if q.Fine != 0 {
			prefs = append(prefs, int32(-512+q.Fine))
		}
		if q.Chroma != "" {
			prefs = append(prefs, subsampling(q.Chroma))
		}
	}
	if c.ultraMonitorPeer() {
		prefs = append(prefs, encodingMonitorInfo)
	}
	if query && !c.negotiated.KasmVNC {
		prefs = append(prefs, encodingSupportedEncodings)
		c.video.queried = true
	}
	dst = append(dst, 2, 0, 0, byte(len(prefs)))
	for _, id := range prefs {
		dst = binary.BigEndian.AppendUint32(dst, uint32(id))
	}
	return dst
}

func validQuality(q EncodingQuality) bool {
	return q.Compression >= 0 && q.Compression <= 9 && q.JPEG >= -1 && q.JPEG <= 9 &&
		q.Preferred <= video.H264 && q.Fine >= 0 && q.Fine <= 100 &&
		(q.Chroma == "" || subsampling(q.Chroma) != 0) && (q.JPEG >= 0 || q.Fine == 0 && q.Chroma == "")
}

func (c *Conn) SetEncodingQuality(q EncodingQuality) error {
	if c.apple != nil {
		return nil
	}
	if c.filesOnly || !validQuality(q) {
		return errors.New("rfb: invalid framebuffer encoding settings")
	}
	c.tx.Lock()
	defer c.tx.Unlock()
	if q.Preferred == video.H264 && c.H264Disabled() {
		q.Preferred = video.Default
	}
	if err := c.sendLocked(c.appendEncodings(nil, q, false)); err != nil {
		return err
	}
	c.video.mu.Lock()
	c.video.stats.Requested = q
	c.video.mu.Unlock()
	return nil
}

// Measure only reads made while processing a framebuffer message. Use the
// buffered byte count to exclude read-ahead into other messages or files.
type videoReader struct {
	io.Reader
	measuring bool
	bytes     uint64
	wait      time.Duration
}

func (r *videoReader) Read(p []byte) (int, error) {
	if !r.measuring {
		return r.Reader.Read(p)
	}
	start := time.Now()
	n, err := r.Reader.Read(p)
	r.wait += time.Since(start)
	r.bytes += uint64(n)
	return n, err
}

var encodingNames = [...]string{"Raw", "CopyRect", "RRE", "Hextile", "Zlib", "Tight", "Tight JPEG", "ZRLE", "Tight WebP", "Tight QOI", "H.264", "HEVC"}

const h264Index = 10
const hevcIndex = 11

type pixelCounts [len(encodingNames)]uint64

func (a *pixelCounts) add(code int32, mode byte, pixels int) {
	var index int
	switch code {
	case 0, 1, 2:
		index = int(code)
	case 5:
		index = 3
	case 6:
		index = 4
	case 7:
		switch mode {
		case tightJPEG:
			index = 6
		case tightWebP:
			index = 8
		case tightQOI:
			index = 9
		default:
			index = 5
		}
	case 16:
		index = 7
	case encodingOpenH264, encodingKasmVideo:
		index = h264Index
	default:
		return
	}
	a[index] += uint64(pixels)
}

type FrameStats struct {
	Requested       EncodingQuality
	Bytes           uint64        // cumulative, pixel updates only
	Updates         uint64        // fully decoded pixel updates
	Receive, Decode time.Duration // last pixel update, excluding idle time
	VideoDecoder    string        // actual backend of the last decoded H.264 or HEVC frame
	JPEGDecoder     string        // actual backend for the last update containing JPEG
	JPEGWorkers     int           // peak occupied JPEG slots, including ordered paint waits
	latest, total   pixelCounts
}

// AddAreas accumulates the actual transmitted area of the last update.
// CopyRect moves cached pixels locally and would inflate compression gains.
func (s FrameStats) AddAreas(a *video.Areas) {
	a[video.Raw] += s.latest[0]
	a[video.RRE] += s.latest[2]
	a[video.Hextile] += s.latest[3]
	a[video.Zlib] += s.latest[4]
	a[video.Tight] += s.latest[5] + s.latest[6] + s.latest[8] + s.latest[9]
	a[video.ZRLE] += s.latest[7]
	a[video.H264] += s.latest[h264Index]
	a[video.HEVC] += s.latest[hevcIndex]
}

// Encodings returns the largest encoding by area in the last pixel update,
// and all other pixel encodings observed during this desktop connection.
func (s FrameStats) Encodings() (primary string, others []string) {
	var most uint64
	for i, n := range s.latest {
		if n > most {
			primary, most = encodingNames[i], n
		}
	}
	for i, n := range s.total {
		if n != 0 && encodingNames[i] != primary {
			others = append(others, encodingNames[i])
		}
	}
	return
}

type videoStats struct {
	started atomic.Uint64
	queried bool // Set once during the handshake.

	mu         sync.Mutex
	stats      FrameStats
	listSeen   bool
	listedH264 bool
}

// H264Support reports the server's capabilities, independent of the local
// decoder. A decoded Open H.264 or Kasm AVC frame overrides a missing entry.
func (c *Conn) H264Support() (supported, known bool) {
	c.video.mu.Lock()
	defer c.video.mu.Unlock()
	supported = c.video.listedH264 || c.video.stats.total[h264Index] != 0
	return supported, supported || c.video.listSeen
}

// LibVNCServer puts the byte length in w and the number of 32-bit IDs in h.
// Publish only complete lists, even when the first ID already indicates AVC.
func (c *Conn) readSupportedEncodings(x, y, w, h int) error {
	if !c.video.queried || x != 0 || y != 0 || h == 0 || w != 4*h {
		return invalid("unexpected SupportedEncodings rectangle (%d,%d) %dx%d", x, y, w, h)
	}
	var id [4]byte
	hasH264 := false
	for range h {
		if _, err := io.ReadFull(c.r, id[:]); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(id[:]) == encodingOpenH264 {
			hasH264 = true
		}
	}
	c.video.mu.Lock()
	c.video.listSeen, c.video.listedH264 = true, hasH264
	c.video.mu.Unlock()
	return nil
}

// UpdatesStarted counts the first pixel header, before reading its data.
// Cursor-only and layout-only messages do not affect the rate.
func (c *Conn) UpdatesStarted() uint64 { return c.video.started.Load() }

func (c *Conn) FrameStats() FrameStats {
	c.video.mu.Lock()
	defer c.video.mu.Unlock()
	return c.video.stats
}

func (c *Conn) recordFrame(elapsed time.Duration, pixels pixelCounts) {
	c.video.mu.Lock()
	defer c.video.mu.Unlock()
	stats := &c.video.stats
	stats.Updates++
	if pixels[h264Index] != 0 {
		stats.VideoDecoder = c.h264.backend
	}
	if c.batch.backend != "" {
		stats.JPEGDecoder, stats.JPEGWorkers = c.batch.backend, max(1, c.batch.peak)
	}
	stats.Bytes += c.input.bytes - uint64(c.r.Buffered())
	stats.Receive, stats.Decode = c.input.wait, elapsed-c.input.wait
	stats.latest = pixels
	for i, n := range pixels {
		stats.total[i] += n
	}
}
