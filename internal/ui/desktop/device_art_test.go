package desktop

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestDeviceArt(t *testing.T) {
	const width, height = 312, 100
	for i := range deviceCovers {
		v := deviceArt(i, height).(core.SVGView)
		if v.Style.PointerEvents != core.PointerEventsNone || v.Label != "" || v.OnPress != nil ||
			v.Style.Width != core.Pct(100) || v.Style.Height != core.Pt(height) {
			t.Fatal("device covers should fill the card without intercepting presses")
		}
		if v.SVG != deviceArt(i-len(deviceCovers), height).(core.SVGView).SVG {
			t.Fatalf("cover %d was not reused", i)
		}
		im, err := core.RasterizeSVG(v.SVG, width, height, 0)
		if err != nil || !im.Opaque() {
			t.Fatalf("cover %d did not fill the card: %v", i, err)
		}
		if im.RGBAAt(20, 20) == im.RGBAAt(width-20, height-20) {
			t.Fatalf("cover %d lost its color gradients", i)
		}
	}
}
