package files

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // decoder
	"image/jpeg"
	"image/png"
	"io"
	"runtime"
	"sync"
)

const (
	maxPixels = 40_000_000
	thumbEdge = 480
	avatarPx  = 256
)

// maxDecode bounds the memory that pictures may take while they are decoded, all of them together, so that small files
// that unpack to gigabytes cannot take the pod down. Everyday pictures share it; a huge one waits until it has the room
// to itself. Half the processors stay free, because a message must not wait for somebody's pictures.
const maxDecode = 200 << 20

var decoding = &budget{free: maxDecode, slots: max(1, runtime.GOMAXPROCS(0)/2)}

// budget hands out memory in the order it was asked for, so a large picture is not passed over for ever by small ones.
type budget struct {
	mu    sync.Mutex
	free  int64
	slots int
	line  []*claim
}

type claim struct {
	n     int64
	ready chan struct{}
}

func (b *budget) take(n int64) {
	c := &claim{n, make(chan struct{})}
	b.mu.Lock()
	b.line = append(b.line, c)
	b.next()
	b.mu.Unlock()
	<-c.ready
}

func (b *budget) give(n int64) {
	b.mu.Lock()
	b.free += n
	b.slots++
	b.next()
	b.mu.Unlock()
}

func (b *budget) next() {
	for len(b.line) > 0 && b.slots > 0 && b.line[0].n <= b.free {
		c := b.line[0]
		b.line = b.line[1:]
		b.free -= c.n
		b.slots--
		close(c.ready)
	}
}

// decodeCost estimates the bytes image.Decode allocates. Progressive JPEGs keep every coefficient as an int32.
func decodeCost(r io.ReadSeeker, mime string) (int64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	cfg, _, err := image.DecodeConfig(r)
	if err != nil {
		return 0, err
	}
	per := int64(4)
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model:
		per = 8
	case color.GrayModel:
		per = 1
	}
	if _, ok := cfg.ColorModel.(color.Palette); ok {
		per = 1
	}
	if mime == "image/jpeg" && progressive(r) {
		per += 12
	}
	return int64(cfg.Width) * int64(cfg.Height) * per, nil
}

// progressive finds the frame header of a JPEG. When there is none it answers true, the costlier case.
func progressive(r io.ReadSeeker) bool {
	at := int64(2)
	for range 1000 {
		var b [4]byte
		if _, err := r.Seek(at, io.SeekStart); err != nil {
			return true
		}
		if _, err := io.ReadFull(r, b[:]); err != nil || b[0] != 0xff {
			return true
		}
		switch b[1] {
		case 0xff: // fill byte
			at++
			continue
		case 0xc0, 0xc1:
			return false
		case 0xc2:
			return true
		}
		at += 2 + int64(binary.BigEndian.Uint16(b[2:]))
	}
	return true
}

// dimensions reads only the header of a picture. ok is false for types we cannot measure.
func dimensions(r io.ReadSeeker, mime string) (w, h int, ok bool) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, 0, false
	}
	switch mime {
	case "image/jpeg", "image/png", "image/gif":
		cfg, _, err := image.DecodeConfig(r)
		if err != nil {
			return 0, 0, false
		}
		w, h = cfg.Width, cfg.Height
		if mime == "image/jpeg" && orientation(r) >= 5 { // rotated a quarter turn
			w, h = h, w
		}
	case "image/webp":
		var b [30]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, 0, false
		}
		switch string(b[12:16]) {
		case "VP8X":
			w, h = 1+int(uint32(b[24])|uint32(b[25])<<8|uint32(b[26])<<16), 1+int(uint32(b[27])|uint32(b[28])<<8|uint32(b[29])<<16)
		case "VP8 ":
			w, h = int(binary.LittleEndian.Uint16(b[26:])&0x3fff), int(binary.LittleEndian.Uint16(b[28:])&0x3fff)
		case "VP8L":
			v := binary.LittleEndian.Uint32(b[21:])
			w, h = 1+int(v&0x3fff), 1+int(v>>14&0x3fff)
		}
	}
	return w, h, w > 0 && h > 0
}

// orientation returns the EXIF orientation of a JPEG, 1 when there is none.
func orientation(r io.ReadSeeker) int {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 1
	}
	head := make([]byte, 128<<10)
	n, _ := io.ReadFull(r, head)
	b := head[:n]
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xff; {
		marker, size := b[i+1], int(binary.BigEndian.Uint16(b[i+2:]))
		if marker == 0xda || size < 2 || i+2+size > len(b) {
			break
		}
		if seg := b[i+4 : i+2+size]; marker == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder = binary.BigEndian
	if string(t[:2]) == "II" {
		bo = binary.LittleEndian
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	for i, e := 0, off+2; i < int(bo.Uint16(t[off:])) && e+12 <= len(t); i, e = i+1, e+12 {
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}

// render decodes a picture, turns it upright, scales it and encodes it afresh, which drops all metadata (including
// EXIF location). With square it crops the centre to edge×edge; otherwise it fits within edge×edge without enlarging.
// The caller has already checked the dimensions against maxPixels.
func render(r io.ReadSeeker, mime string, edge int, square bool) ([]byte, string, error) {
	cost, err := decodeCost(r, mime)
	if err != nil {
		return nil, "", err
	}
	if cost > maxDecode {
		return nil, "", errors.New("the picture needs too much memory to decode")
	}
	decoding.take(cost)
	defer decoding.give(cost)
	turn := 1
	if mime == "image/jpeg" {
		turn = orientation(r)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	src, _, err := image.Decode(r)
	if err != nil {
		return nil, "", err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	x0, y0, cw, ch := b.Min.X, b.Min.Y, sw, sh
	var dw, dh int
	if square {
		s := min(sw, sh)
		x0, y0, cw, ch = x0+(sw-s)/2, y0+(sh-s)/2, s, s
		dw, dh = edge, edge
	} else {
		dw, dh = sw, sh
		if m := max(sw, sh); m > edge {
			dw, dh = max(1, sw*edge/m), max(1, sh*edge/m)
		}
	}
	// Scale in the stored orientation by averaging up to 4×4 samples per output pixel, then turn.
	at := func(x, y int) color.RGBA64 {
		r, g, b, a := src.At(x, y).RGBA()
		return color.RGBA64{uint16(r), uint16(g), uint16(b), uint16(a)}
	}
	if fast, ok := src.(image.RGBA64Image); ok {
		at = fast.RGBA64At
	}
	ow, oh := dw, dh
	if turn >= 5 {
		ow, oh = dh, dw
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	opaque := true
	for y := range dh {
		top, bot := y0+y*ch/dh, y0+max((y+1)*ch/dh, y*ch/dh+1)
		ny := min(4, bot-top)
		for x := range dw {
			left, right := x0+x*cw/dw, x0+max((x+1)*cw/dw, x*cw/dw+1)
			nx := min(4, right-left)
			var r, g, bl, a uint32
			for j := range ny {
				for i := range nx {
					c := at(left+(2*i+1)*(right-left)/(2*nx), top+(2*j+1)*(bot-top)/(2*ny))
					r, g, bl, a = r+uint32(c.R), g+uint32(c.G), bl+uint32(c.B), a+uint32(c.A)
				}
			}
			n := uint32(nx*ny) << 8
			c := color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), uint8(a / n)}
			opaque = opaque && c.A == 255
			tx, ty := x, y
			switch turn {
			case 2:
				tx = dw - 1 - x
			case 3:
				tx, ty = dw-1-x, dh-1-y
			case 4:
				ty = dh - 1 - y
			case 5:
				tx, ty = y, x
			case 6:
				tx, ty = dh-1-y, x
			case 7:
				tx, ty = dh-1-y, dw-1-x
			case 8:
				tx, ty = y, dw-1-x
			}
			out.SetRGBA(tx, ty, c)
		}
	}
	var buf bytes.Buffer
	if opaque {
		err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: 85})
		return buf.Bytes(), "image/jpeg", err
	}
	err = png.Encode(&buf, out)
	return buf.Bytes(), "image/png", err
}
