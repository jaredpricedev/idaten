package files

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
	"time"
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

// Everyday pictures are drawn side by side, but never past the memory they share, and a huge one gets its turn.
func TestPicturesShareTheMemory(t *testing.T) {
	b := &budget{free: 100, slots: 4}
	b.take(40)
	b.take(40) // both at once
	big, small := make(chan struct{}), make(chan struct{})
	go func() { b.take(100); close(big) }()
	for { // the large one is in line before the small one asks
		b.mu.Lock()
		n := len(b.line)
		b.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	go func() { b.take(10); close(small) }()
	select {
	case <-big:
		t.Fatal("100 of 100 handed out while 80 were in use")
	case <-small:
		t.Fatal("a later picture passed the large one, which could then wait for ever")
	case <-time.After(30 * time.Millisecond):
	}
	b.give(40)
	b.give(40)
	<-big
	b.give(100)
	<-small
	b.give(10)
	if b.free != 100 || b.slots != 4 || len(b.line) != 0 {
		t.Errorf("not all given back: %d free, %d slots, %d waiting", b.free, b.slots, len(b.line))
	}
}
