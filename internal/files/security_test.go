package files

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

// A progressive JPEG of a few hundred kilobytes can take over a gigabyte to decode.
func TestDecodeCostCountsProgressiveJPEG(t *testing.T) {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil)
	base := b.Bytes()
	i := bytes.Index(base, []byte{0xff, 0xc0})
	prog := bytes.Clone(base)
	prog[i+1] = 0xc2
	a, err1 := decodeCost(bytes.NewReader(base), "image/jpeg")
	p, err2 := decodeCost(bytes.NewReader(prog), "image/jpeg")
	if err1 != nil || err2 != nil || a != 64*64*4 || p != 64*64*16 {
		t.Fatal(a, p, err1, err2)
	}
	for _, at := range []int{i + 5, i + 7} { // claim 6200 by 6200 pixels
		prog[at], prog[at+1] = 6200>>8, 6200&0xff
	}
	if _, _, err := render(bytes.NewReader(prog), "image/jpeg", 480, false); err == nil || err.Error() != "the picture needs too much memory to decode" {
		t.Fatal(err)
	}
}
