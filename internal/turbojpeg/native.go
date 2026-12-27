//go:build !no_turbojpeg && (amd64 || arm64) && (windows || darwin || linux) && !android && !ios

package turbojpeg

import "github.com/ebitengine/purego"

// Constants and signatures from turbojpeg.h. tj3 uses size_t for the
// compressed size. The legacy API uses unsigned long (32 bits on Windows).
const (
	initDecompress = 1
	pixelBGRX      = 3
	stopOnWarning  = 0
	jpegWidth      = 5
	jpegHeight     = 6
	scanLimit      = 13
)

type symbols func(string) (uintptr, error)

func (lookup symbols) bind(functions map[string]any) bool {
	for name, dst := range functions {
		sym, err := lookup(name)
		if err != nil || sym == 0 {
			return false
		}
		purego.RegisterFunc(dst, sym)
	}
	return true
}

func load() *library {
	return loadNative(func(lookup symbols) *library {
		if lib := bind3(lookup); lib != nil {
			return lib
		}
		return bindLegacy(lookup)
	})
}

func bind3(lookup symbols) *library {
	var init func(int32) uintptr
	var destroy func(uintptr)
	var header func(uintptr, *byte, uintptr) int32
	var get func(uintptr, int32) int32
	var set func(uintptr, int32, int32) int32
	var decompress func(uintptr, *byte, uintptr, *byte, int32, int32) int32
	if !lookup.bind(map[string]any{
		"tj3Init": &init, "tj3Destroy": &destroy, "tj3Set": &set, "tj3Get": &get,
		"tj3DecompressHeader": &header, "tj3Decompress8": &decompress,
	}) {
		return nil
	}
	return &library{
		create: func() uintptr {
			h := init(initDecompress)
			if h != 0 && (set(h, stopOnWarning, 1) != 0 || set(h, scanLimit, 500) != 0) {
				destroy(h)
				return 0
			}
			return h
		},
		destroy: destroy,
		decode: func(h uintptr, src, dst []byte, w, height int32) error {
			size := uintptr(len(src))
			// tj3Decompress8 trusts the buffer size. Check the native parser's
			// dimensions before passing it any destination pointer.
			if header(h, &src[0], size) != 0 || get(h, jpegWidth) != w || get(h, jpegHeight) != height {
				return errDimensions
			}
			if decompress(h, &src[0], size, &dst[0], 4*w, pixelBGRX) != 0 {
				return errDecode
			}
			return nil
		},
	}
}

// Many Linux distributions still ship libturbojpeg 2.x.
func bindLegacy(lookup symbols) *library {
	const flags = 8192 | 32768 // TJFLAG_STOPONWARNING | TJFLAG_LIMITSCANS
	var init func() uintptr
	var destroy func(uintptr) int32
	var header func(uintptr, *byte, ulong, *int32, *int32, *int32, *int32) int32
	var decompress func(uintptr, *byte, ulong, *byte, int32, int32, int32, int32, int32) int32
	if !lookup.bind(map[string]any{
		"tjInitDecompress": &init, "tjDestroy": &destroy,
		"tjDecompressHeader3": &header, "tjDecompress2": &decompress,
	}) {
		return nil
	}
	return &library{
		create:  init,
		destroy: func(h uintptr) { destroy(h) },
		decode: func(h uintptr, src, dst []byte, w, height int32) error {
			size := ulong(len(src))
			var x, y, subsampling, colorspace int32
			if header(h, &src[0], size, &x, &y, &subsampling, &colorspace) != 0 || x != w || y != height {
				return errDimensions
			}
			if decompress(h, &src[0], size, &dst[0], w, 4*w, height, pixelBGRX, flags) != 0 {
				return errDecode
			}
			return nil
		},
	}
}
