package rfb

import (
	"image"
	"testing"
)

func TestLossyOverwriteAndCopy(t *testing.T) {
	var d lossyRegion
	d.add(image.Rect(1, 2, 9, 10))
	d.add(image.Rect(9, 2, 17, 10))
	if len(d) != 1 || d.bounds() != image.Rect(1, 2, 17, 10) {
		t.Fatal("adjacent JPEG blocks did not merge", d)
	}
	d.erase(image.Rect(3, 4, 15, 8))
	// A hole in the middle of a JPEG area is already lossless. Copying
	// from within that hole should not extend the repair to the new area.
	d.copyRect(image.Rect(20, 10, 32, 14), image.Pt(3, 4))
	if len(d) != 4 || d.bounds() != image.Rect(1, 2, 17, 10) {
		t.Fatal("copied an already restored area", d)
	}
	d.erase(image.Rect(0, 0, 15, 10))
	d.copyRect(image.Rect(15, 4, 17, 12), image.Pt(15, 2))
	if d.bounds() != image.Rect(15, 2, 17, 12) {
		t.Fatal("overlapping scroll lost the source or destination", d)
	}
	d.copyRect(image.Rect(15, 2, 17, 12), image.Pt(0, 0))
	if !d.bounds().Empty() {
		t.Fatal("copying clean pixels did not clear the region", d)
	}
}

func TestLossyFragmentationAndResize(t *testing.T) {
	var c Conn
	if err := c.resize(1024, 64, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 256 {
		c.lossyImages.add(image.Rect(4*i, 0, 4*i+3, 40))
		c.lossyImages.erase(image.Rect(4*i+1, 10, 4*i+2, 30))
		if len(c.lossyImages) > maxLossyRects || c.lossyImages.bounds() != image.Rect(0, 0, 4*i+3, 40) {
			t.Fatalf("lost JPEG coverage or exceeded the region limit at %d: %v", i, c.lossyImages)
		}
	}
	c.lossyVideo.add(image.Rect(0, 40, 1024, 64))
	if err := c.resize(1024, 80, nil); err != nil {
		t.Fatal(err)
	}
	if !c.lossyImages.bounds().Empty() || !c.lossyVideo.bounds().Empty() {
		t.Fatal("new framebuffer inherited old lossy pixels")
	}
}
