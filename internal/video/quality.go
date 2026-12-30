// Package video shares the renderer's encoding preferences and measured
// pixel counts with the protocol layer. It has no UI or transport state.
package video

// Codec identifies the encoding of pixel data. CopyRect has no pixel payload.
type Codec uint8

const (
	Default Codec = iota
	Tight
	ZRLE
	Zlib
	Hextile
	Raw
	RRE
	H264
	HEVC
	codecCount
)

func (c Codec) String() string {
	if c >= codecCount {
		return "?"
	}
	return [...]string{"", "Tight", "ZRLE", "Zlib", "Hextile", "Raw", "RRE", "H.264", "HEVC"}[c]
}

// Areas counts source pixels, including overlapping rectangles, at 32 bpp
// before compression. A Tight JPEG rectangle counts towards Tight.
type Areas [codecCount]uint64

func (a Areas) Summary() (dominant Codec, pixels uint64) {
	for c := Tight; c < codecCount; c++ {
		pixels += a[c]
		if a[c] > a[dominant] {
			dominant = c
		}
	}
	return
}

type Chroma string

const (
	Full    Chroma = "4:4:4"
	Half    Chroma = "4:2:2"
	Quarter Chroma = "4:2:0"
)

// Quality contains preferences only. JPEG -1 omits the lossy image hints.
// An explicit video preference can still select a lossy video stream.
// Fine (1..100) and Chroma are optional overrides for newer encoders.
type Quality struct {
	Compression, JPEG int
	Fine              int
	Chroma            Chroma
	Preferred         Codec
}
