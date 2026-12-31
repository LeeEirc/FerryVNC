// Package media negotiates Apple's screen-sharing media and receives the
// authenticated audio and video streams. The caller owns the RFB connection.
package media

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"howett.net/plist"
)

const (
	audioPT  = 101 // AAC-ELD
	videoPT  = 100 // HEVC
	keySize  = 32 + 14
	maxTiles = 16
)

var badMessage = errors.New("apple: invalid media configuration")

// MediaStreamOptions uses fixed-width lengths around binary property lists.
// Only the compressed MediaBlob and endpoint information use protobuf.
type options struct {
	Mode     uint64 `plist:"avcMediaStreamNegotiatorMode,omitempty"`
	Call     string `plist:"avcMediaStreamOptionCallID,omitempty"`
	Endpoint []byte `plist:"avcMediaStreamOptionRemoteEndpointInfo,omitempty"`
	Blob     []byte `plist:"avcMediaStreamNegotiatorMediaBlob"`
}

type message []byte

func (m message) number(n protowire.Number, v uint64) message {
	return protowire.AppendVarint(protowire.AppendTag(m, n, protowire.VarintType), v)
}

func (m message) data(n protowire.Number, v []byte) message {
	return protowire.AppendBytes(protowire.AppendTag(m, n, protowire.BytesType), v)
}

func uuid() [16]byte {
	var u [16]byte
	rand.Read(u[:])
	u[6], u[8] = u[6]&15|64, u[8]&63|128
	return u
}

func newSSRC() uint32 {
	var id [4]byte
	for id == [4]byte{} {
		rand.Read(id[:])
	}
	return binary.BigEndian.Uint32(id[:])
}

func audioDescription(ssrc uint32, enable bool) message {
	// The system-audio section is required even for video-only sessions.
	// A bitrate below the lowest AAC tier requests no transmission.
	bitrate := uint64(1000)
	if enable {
		bitrate = 24000
	}
	return message{}.number(1, uint64(ssrc)).number(2, 0).number(3, 0).number(4, bitrate).number(5, 0).number(6, 0)
}

func videoDescription(ssrc uint32, w, h int) message {
	// Advertise only HEVC, in both encode/decode directions for AVConference
	// rule matching. A single picture avoids inter-tile decoder dependencies.
	codec := message{}.number(1, videoPT)
	for _, direction := range []uint64{1, 2} {
		rule := message{}.number(1, 1).number(2, direction).number(3, 0xc3c3).number(4, 0)
		codec = codec.data(2, rule)
	}
	codec = codec.data(3, []byte("FLS;POS:5;EOD:1;HTS:2;RR:3;")).number(4, 14)
	const sdrFormats = 1<<0 | 1<<1 | 1<<3 | 1<<4 // NV12 or 4:4:4, full or video range
	return message{}.number(1, uint64(ssrc)).number(2, 1).data(3, codec).
		number(4, uint64(w)).number(5, uint64(h)).number(6, 1).number(7, 0).
		number(8, sdrFormats).number(9, 1).number(12, 1)
}

func offerOptions(mode uint64, desc message) ([]byte, error) {
	return offerTier(mode, desc, 60_000_000)
}

func offerTier(mode uint64, desc message, limit uint64) ([]byte, error) {
	const app = "FerryVNC"
	field := protowire.Number(5)
	if mode == 8 {
		field = 3
	}
	// Connection class 7, remote desktop. No microphone or camera offers.
	bandwidth := message{}.number(1, 0).number(2, limit).number(3, 1<<18)
	blob := message{}.number(1, 1).number(2, 1).data(field, desc).data(6, []byte(app)).
		number(8, 0).data(9, bandwidth).number(13, uint64(time.Now().UnixNano())).
		number(14, 2).number(16, 0).number(18, 1)
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	if _, err := z.Write(blob); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	id := uuid()
	return plist.Marshal(options{
		Mode: mode, Blob: compressed.Bytes(),
		Call:     fmt.Sprintf("%X-%X-%X-%X-%X", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		Endpoint: message{}.number(1, 0).number(2, 1).data(3, []byte(app)).data(4, []byte("1.0")).data(5, []byte(runtime.GOOS)),
	}, plist.BinaryFormat)
}

// Make the four independent SRTP master key/salt pairs in their final
// positions. Neither the offer nor any raw key needs to be kept after Write.
func (s *streams) offer(w, h int, sound bool) ([]byte, error) {
	s.video.id, s.audio.id = newSSRC(), newSSRC()
	a, err := offerOptions(8, audioDescription(s.audio.id, sound))
	if err != nil {
		return nil, err
	}
	// Only adjust an already necessary media offer. The peer chooses its
	// actual encoding rate and may ignore the requested upper bound.
	limit, flags := uint64(60_000_000), uint32(1|4)
	if s.constrained {
		limit, flags = 15_000_000, 4 // retain local cursor, withdraw 60 FPS
	}
	v, err := offerTier(7, videoDescription(s.video.id, w, h), limit)
	if err != nil {
		return nil, err
	}
	const prefix = 20 + 16
	size := prefix + 4*keySize + len(a) + len(v)
	if size-4 > 65535 {
		return nil, badMessage
	}
	b := make([]byte, prefix, size)
	b[0] = 0x1c
	binary.BigEndian.PutUint16(b[2:], uint16(size-4))
	binary.BigEndian.PutUint16(b[4:], 3)
	// The flags on the wire follow the same network order as the lengths.
	binary.BigEndian.PutUint32(b[6:], flags)
	binary.BigEndian.PutUint16(b[10:], uint16(len(a)))
	binary.BigEndian.PutUint16(b[12:], uint16(len(v)))
	id := uuid()
	copy(b[20:], id[:])
	for _, part := range []struct {
		flow   *stream
		config []byte
	}{{&s.audio, a}, {&s.video, v}} {
		keys := b[len(b) : len(b)+2*keySize]
		rand.Read(keys)
		if err := part.flow.setup(keys); err != nil {
			return nil, err
		}
		b = append(b[:len(b)+len(keys)], part.config...)
	}
	return b, nil
}

// Only inspect the scalar fields and nested codec descriptor needed by the
// receiver. Unknown AVConference capabilities are length-delimited or fixed
// width and do not require allocating corresponding Go objects.
type fields struct {
	n    [16]uint64
	data [16][]byte
}

func parseFields(b []byte) (fields, error) {
	var f fields
	for len(b) != 0 {
		tag, t, n := protowire.ConsumeTag(b)
		if n < 0 || t == protowire.StartGroupType || t == protowire.EndGroupType {
			return f, badMessage
		}
		b = b[n:]
		switch {
		case tag < 16 && t == protowire.BytesType:
			f.data[tag], n = protowire.ConsumeBytes(b)
		case tag < 16 && t == protowire.VarintType:
			f.n[tag], n = protowire.ConsumeVarint(b)
		default:
			n = protowire.ConsumeFieldValue(tag, t, b)
		}
		if n < 0 {
			return f, badMessage
		}
		b = b[n:]
	}
	return f, nil
}

// The only property-list value needed in an answer is the compressed blob.
// Bound the object table before the plist decoder allocates it. Treat parser
// panics on malformed object references just like any other invalid answer.
func readBlob(b []byte) (blob []byte) {
	if len(b) < 40 || !bytes.HasPrefix(b, []byte("bplist00")) ||
		binary.BigEndian.Uint64(b[len(b)-24:]) > 1024 {
		return nil
	}
	defer func() {
		if recover() != nil {
			blob = nil
		}
	}()
	var config options
	if _, err := plist.Unmarshal(b, &config); err != nil {
		return nil
	}
	return config.Blob
}

func unpack(b []byte) (fields, error) {
	z, err := zlib.NewReader(bytes.NewReader(readBlob(b)))
	if err != nil {
		return fields{}, badMessage
	}
	defer z.Close()
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(z, limit+1))
	if err != nil || len(raw) > limit {
		return fields{}, badMessage
	}
	return parseFields(raw)
}

func description(b []byte, field int) (fields, error) {
	f, err := unpack(b)
	if err != nil || len(f.data[field]) == 0 {
		return fields{}, badMessage
	}
	return parseFields(f.data[field])
}

type configuration struct {
	width, height, tiles int
	videoID, audioID     uint32
}

// answer receives the body of a type-2 media rectangle. A missing audio
// section is valid. An explicit non-HEVC format is not a usable video answer.
func answer(b []byte, w, h int) (configuration, error) {
	var cfg configuration
	if len(b) < 18 {
		return cfg, badMessage
	}
	a := int(binary.BigEndian.Uint16(b[8:]))
	v := int(binary.BigEndian.Uint16(b[10:]))
	if v == 0 || 18+a+v != len(b) {
		return cfg, badMessage
	}
	video, err := description(b[18+a:], 5)
	if err != nil {
		return cfg, err
	}
	if len(video.data[3]) > 0 {
		codec, err := parseFields(video.data[3])
		if err != nil || codec.n[1] != videoPT {
			return cfg, errors.New("apple: media answer did not select HEVC")
		}
	}
	if video.n[1] > 1<<32-1 || video.n[4] > 65535 || video.n[5] > 65535 || video.n[6] > maxTiles {
		return cfg, badMessage
	}
	if video.n[4] != 0 || video.n[5] != 0 {
		w, h = int(video.n[4]), int(video.n[5])
	}
	if !validSize(w, h) {
		return cfg, badMessage
	}
	cfg = configuration{width: w, height: h, tiles: max(1, int(video.n[6])), videoID: uint32(video.n[1])}
	if a > 0 {
		audio, err := description(b[18:18+a], 3)
		if err != nil || audio.n[1] > 1<<32-1 {
			return configuration{}, badMessage
		}
		cfg.audioID = uint32(audio.n[1])
	}
	return cfg, nil
}

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 65535 && h <= 65535 && w <= (64<<20)/h
}
