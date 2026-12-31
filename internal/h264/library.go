//go:build !no_h264 && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package h264

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/ebitengine/purego"
)

// Only the public prefixes shared by FFmpeg 5–8 on 64-bit targets are
// accessed. FFmpeg allocates and frees both objects at their native sizes.
type packet struct {
	buf      uintptr
	pts, dts int64
	data     *byte
	size     int32
}

type frame struct {
	data                           [8]*byte
	stride                         [8]int32
	extendedData                   uintptr
	width, height, samples, format int32
}

type library struct {
	findDecoder  func(string) uintptr
	allocContext func(uintptr) uintptr
	openCodec    func(uintptr, uintptr, uintptr) int32
	freeContext  func(*uintptr)
	parserInit   func(int32) uintptr
	parse        func(uintptr, uintptr, **byte, *int32, *byte, int32, int64, int64, int64) int32
	parserClose  func(uintptr)
	allocPacket  func() *packet
	newPacket    func(*packet, int32) int32
	unrefPacket  func(*packet)
	freePacket   func(**packet)
	send         func(uintptr, *packet) int32
	receive      func(uintptr, *frame) int32

	setInt      func(uintptr, string, int64, int32) int32
	getInt      func(uintptr, string, int32, *int64) int32
	pixelFormat func(string) int32
	allocFrame  func() *frame
	freeFrame   func(**frame)

	getScale     func(int32, int32, int32, int32, int32, int32, int32, uintptr, uintptr, uintptr) uintptr
	freeScale    func(uintptr)
	coefficients func(int32) uintptr
	setColors    func(uintptr, uintptr, int32, uintptr, int32, int32, int32, int32) int32
	scale        func(uintptr, **byte, *int32, int32, int32, **byte, *int32) int32

	codec, hevc           uintptr
	yuv444, yuvj444       int32
	bgra, yuv420, yuvj420 int32
	nv12, nv24, vuyx      int32
	hw                    *hardwareLibrary
}

// Bind only a complete, matching trio in one installation directory. Keep
// successful handles open for the process lifetime, as for TurboJPEG.
func load() codecs {
	exe, _ := os.Executable()
	for _, dir := range directories(exe) {
		for version := 62; version >= 59; version-- {
			if lib := bind(dir, version); lib != nil {
				c := codecs{avc: lib.newDecoder}
				if lib.hevc != 0 {
					c.hevc = lib.newHEVC
				}
				return c
			}
		}
	}
	return codecs{}
}

func bind(dir string, version int) *library {
	lib := bindVariant(dir, version, "")
	if lib == nil && runtime.GOOS == "linux" && version == 62 {
		// Without libva the dynamic loader rejects the accelerated
		// libraries before we can even probe the device. Try the
		// independent software trio from the same installation.
		lib = bindVariant(dir, version, "-sw")
	}
	return lib
}

func bindVariant(dir string, version int, suffix string) *library {
	var l library
	parts := []struct {
		name      string
		major     int
		functions map[string]any
	}{
		{"avutil", version - 2, map[string]any{
			"av_opt_set_int": &l.setInt, "av_opt_get_int": &l.getInt, "av_get_pix_fmt": &l.pixelFormat,
			"av_frame_alloc": &l.allocFrame, "av_frame_free": &l.freeFrame,
		}},
		{"avcodec", version, map[string]any{
			"avcodec_find_decoder_by_name": &l.findDecoder, "avcodec_alloc_context3": &l.allocContext,
			"avcodec_open2": &l.openCodec, "avcodec_free_context": &l.freeContext,
			"av_parser_init": &l.parserInit, "av_parser_parse2": &l.parse, "av_parser_close": &l.parserClose,
			"av_packet_alloc": &l.allocPacket, "av_new_packet": &l.newPacket, "av_packet_unref": &l.unrefPacket,
			"av_packet_free": &l.freePacket, "avcodec_send_packet": &l.send, "avcodec_receive_frame": &l.receive,
		}},
		{"swscale", version - 53, map[string]any{
			"sws_getContext": &l.getScale, "sws_freeContext": &l.freeScale, "sws_scale": &l.scale,
			"sws_getCoefficients": &l.coefficients, "sws_setColorspaceDetails": &l.setColors,
		}},
	}
	var handles []uintptr
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			unload(handles[i])
		}
	}()
	for _, part := range parts {
		lib, err := openLibrary(filepath.Join(dir, filename(part.name+suffix, part.major)))
		if err != nil {
			return nil
		}
		handles = append(handles, lib)
		var versionOf func() uint32
		part.functions[part.name+"_version"] = &versionOf
		for name, dst := range part.functions {
			ptr, err := symbol(lib, name)
			if err != nil || ptr == 0 {
				return nil
			}
			purego.RegisterFunc(dst, ptr)
		}
		if int(versionOf()>>16) != part.major {
			return nil
		}
	}
	l.codec = l.findDecoder("h264")
	l.bgra, l.yuv420, l.yuvj420 = l.pixelFormat("bgra"), l.pixelFormat("yuv420p"), l.pixelFormat("yuvj420p")
	if l.codec == 0 || l.bgra < 0 || l.yuv420 < 0 || l.yuvj420 < 0 {
		return nil
	}
	// Some reduced FFmpeg builds expose the codec but omit its parser.
	probe, err := l.newDecoder(16, 16, nil)
	if err != nil {
		return nil
	}
	probe.Close()
	l.hevc = l.findDecoder("hevc")
	l.yuv444, l.yuvj444 = l.pixelFormat("yuv444p"), l.pixelFormat("yuvj444p")
	if l.hevc != 0 {
		if h, err := l.newHEVC(64, 64, nil); err == nil {
			h.Close()
		} else {
			l.hevc = 0
		}
	}
	// System libraries need only the software API. The bundled FFmpeg 8
	// also provides a version-matched AVCodecContext setup function.
	if version == 62 && suffix == "" {
		l.nv12, l.nv24, l.vuyx = l.pixelFormat("nv12"), l.pixelFormat("nv24"), l.pixelFormat("vuyx")
		l.hw = bindHardware(handles[0], handles[1])
	}
	handles = nil
	return &l
}
